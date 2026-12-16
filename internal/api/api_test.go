package api

import (
	"bytes"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/MisbahAN/once/internal/ledger"
	"github.com/MisbahAN/once/internal/model"
	"github.com/MisbahAN/once/internal/naive"
	"github.com/MisbahAN/once/internal/recall"
	"github.com/MisbahAN/once/internal/retro"
	"github.com/MisbahAN/once/internal/world"
	"github.com/MisbahAN/once/playbooks"
)

type env struct {
	t      *testing.T
	now    time.Time
	srv    *httptest.Server
	worlds world.Store
}

func newEnv(t *testing.T) *env {
	t.Helper()
	e := &env{t: t, now: time.Date(2026, 3, 1, 9, 0, 0, 0, time.UTC), worlds: world.NewMemory()}
	clock := func() time.Time { return e.now }
	idx := recall.NewMemory()
	if err := recall.Seed(t.Context(), idx, recall.Hashed{}, e.now); err != nil {
		t.Fatal(err)
	}
	pbs, err := playbooks.Load()
	if err != nil {
		t.Fatal(err)
	}
	replay, err := model.Shipped()
	if err != nil {
		t.Fatal(err)
	}
	e.srv = httptest.NewServer(New(Config{
		Ledger: ledger.NewMemory(clock), Worlds: e.worlds, Index: idx, Model: replay,
		Limiter: &MemoryLimiter{Now: clock}, Playbooks: pbs, Now: clock,
		Log: slog.New(slog.DiscardHandler), TTL: 24 * time.Hour, Lease: 3 * time.Second,
	}))
	t.Cleanup(e.srv.Close)
	return e
}

// visitor is a browser with its own cookie jar.
func (e *env) visitor() *http.Client {
	jar, _ := cookiejar.New(nil)
	return &http.Client{Jar: jar}
}

func (e *env) do(c *http.Client, method, path string, body any, out any) int {
	e.t.Helper()
	var r io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		r = bytes.NewReader(b)
	}
	req, _ := http.NewRequestWithContext(e.t.Context(), method, e.srv.URL+path, r)
	resp, err := c.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	if out != nil {
		if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
			e.t.Fatalf("%s %s: %v", method, path, err)
		}
	}
	return resp.StatusCode
}

func (e *env) start(c *http.Client, playbook string) string {
	e.t.Helper()
	var created struct{ ID string }
	if code := e.do(c, "POST", "/api/campaigns", map[string]string{"playbook": playbook}, &created); code != http.StatusCreated {
		e.t.Fatalf("create %s: %d", playbook, code)
	}
	return created.ID
}

// runToEnd ticks once a virtual second until the campaign settles, returning the ticks.
func (e *env) runToEnd(c *http.Client, id string) []tickResult {
	e.t.Helper()
	var ticks []tickResult
	for range 60 {
		var res tickResult
		if code := e.do(c, "POST", "/api/campaigns/"+id+"/tick", nil, &res); code != http.StatusOK {
			e.t.Fatalf("tick: %d", code)
		}
		ticks = append(ticks, res)
		if res.Status != ledger.Running {
			return ticks
		}
		e.now = e.now.Add(time.Second)
	}
	e.t.Fatal("campaign never settled")
	return nil
}

func (e *env) world(c *http.Client) *world.World {
	e.t.Helper()
	var got struct {
		Sandbox string
		World   world.World
	}
	e.do(c, "GET", "/api/sandbox", nil, &got)
	return &got.World
}

func TestRotateWithKilledWorker(t *testing.T) {
	e := newEnv(t)
	v := e.visitor()
	id := e.start(v, "rotate")
	if code := e.do(v, "POST", "/api/campaigns/"+id+"/chaos", map[string]string{"kind": "kill_worker"}, nil); code != http.StatusOK {
		t.Fatalf("arm kill: %d", code)
	}
	ticks := e.runToEnd(v, id)
	if ticks[len(ticks)-1].Status != ledger.Done {
		t.Fatalf("ended %s", ticks[len(ticks)-1].Status)
	}
	killed, driven := 0, 0
	for _, tk := range ticks {
		driven += tk.Driven
		if tk.Exited == 137 {
			killed++
		}
	}
	if killed != 1 || driven == 0 {
		t.Fatalf("%d workers killed, want 1", killed)
	}
	if p := e.world(v).RotationProblems(); len(p) > 0 {
		t.Fatalf("world after rotation: %v", p)
	}
	var got struct {
		Actions []ledger.Action
		Events  []ledger.Event
	}
	e.do(v, "GET", "/api/campaigns/"+id, nil, &got)
	if len(got.Actions) == 0 || len(got.Events) == 0 {
		t.Fatalf("campaign view %+v", got)
	}
	last := got.Events[len(got.Events)-1].At.UnixMilli()
	e.do(v, "GET", "/api/campaigns/"+id+"?since="+jsonNumber(last), nil, &got)
	if len(got.Events) != 0 {
		t.Fatalf("since returned %d old events", len(got.Events))
	}
}

func jsonNumber(n int64) string { b, _ := json.Marshal(n); return string(b) }

func TestFixWithRenamedFieldAndRetro(t *testing.T) {
	e := newEnv(t)
	v := e.visitor()
	id := e.start(v, "fix")
	if code := e.do(v, "GET", "/api/campaigns/"+id+"/retro", nil, nil); code != http.StatusConflict {
		t.Fatalf("retro while running: %d", code)
	}
	e.do(v, "POST", "/api/campaigns/"+id+"/chaos", map[string]string{"kind": "rename_field"}, nil)
	if ticks := e.runToEnd(v, id); ticks[len(ticks)-1].Status != ledger.Done {
		t.Fatalf("fix ended %s", ticks[len(ticks)-1].Status)
	}
	var rt retro.Retro
	if code := e.do(v, "GET", "/api/campaigns/"+id+"/retro", nil, &rt); code != http.StatusOK {
		t.Fatalf("retro: %d", code)
	}
	if len(rt.Facts) == 0 {
		t.Fatal("retro has no facts")
	}
	for _, c := range rt.Claims {
		if !c.Supported {
			t.Errorf("claim %q: %s", c.Text, c.Problem)
		}
	}
}

func TestLateRepoIsRotatedToo(t *testing.T) {
	e := newEnv(t)
	v := e.visitor()
	id := e.start(v, "rotate")
	e.do(v, "POST", "/api/campaigns/"+id+"/tick", nil, nil) // discovery has run
	e.do(v, "POST", "/api/campaigns/"+id+"/chaos", map[string]string{"kind": "late_repo"}, nil)
	e.runToEnd(v, id)
	if p := e.world(v).RotationProblems(); len(p) > 0 {
		t.Fatalf("late repo left behind: %v", p)
	}
}

func TestSandboxesAreIsolated(t *testing.T) {
	e := newEnv(t)
	alice, bob := e.visitor(), e.visitor()
	id := e.start(alice, "rotate")
	for _, path := range []string{"/api/campaigns/" + id, "/api/campaigns/camp_nope", "/api/campaigns/../x"} {
		if code := e.do(bob, "GET", path, nil, nil); code != http.StatusNotFound {
			t.Errorf("bob GET %s: %d", path, code)
		}
	}
	var list struct{ Campaigns []ledger.Campaign }
	e.do(bob, "GET", "/api/campaigns", nil, &list)
	if len(list.Campaigns) != 0 {
		t.Fatal("bob sees alice's campaigns")
	}
}

func TestValidation(t *testing.T) {
	e := newEnv(t)
	v := e.visitor()
	for _, c := range []struct {
		body any
		want int
	}{
		{map[string]string{"playbook": "delete_everything"}, http.StatusBadRequest},
		{map[string]any{"playbook": "rotate", "extra": 1}, http.StatusBadRequest},
		{"not an object", http.StatusBadRequest},
		{map[string]string{"playbook": string(bytes.Repeat([]byte("x"), maxBody))}, http.StatusBadRequest},
	} {
		if code := e.do(v, "POST", "/api/campaigns", c.body, nil); code != c.want {
			t.Errorf("%v: %d, want %d", c.body, code, c.want)
		}
	}
	id := e.start(v, "rotate")
	if code := e.do(v, "POST", "/api/campaigns/"+id+"/chaos", map[string]string{"kind": "rm -rf"}, nil); code != http.StatusBadRequest {
		t.Errorf("bad chaos: %d", code)
	}
	e.start(v, "fix")
	if code := e.do(v, "POST", "/api/campaigns", map[string]string{"playbook": "rotate"}, nil); code != http.StatusConflict {
		t.Errorf("third running campaign: %d", code)
	}
}

func TestCampaignsPerHour(t *testing.T) {
	e := newEnv(t)
	v := e.visitor()
	for range campaignsPerHour {
		e.runToEnd(v, e.start(v, "rotate"))
	}
	if code := e.do(v, "POST", "/api/campaigns", map[string]string{"playbook": "rotate"}, nil); code != http.StatusTooManyRequests {
		t.Fatalf("campaign past the hourly cap: %d", code)
	}
	e.now = e.now.Add(time.Hour)
	e.start(v, "rotate")
}

func TestRateLimit(t *testing.T) {
	e := newEnv(t)
	v := e.visitor()
	limited := false
	for range requestsPerMinute + 1 {
		if e.do(v, "GET", "/api/health", nil, nil) != http.StatusOK {
			t.Fatal("health failed")
		}
		if e.do(v, "GET", "/api/campaigns", nil, nil) == http.StatusTooManyRequests {
			limited = true
		}
	}
	if !limited {
		t.Fatal("never rate limited")
	}
	for range sandboxesPerHour + 1 {
		e.do(e.visitor(), "GET", "/api/sandbox", nil, nil)
	}
	if code := e.do(e.visitor(), "GET", "/api/sandbox", nil, nil); code != http.StatusTooManyRequests {
		t.Fatalf("new sandboxes from one IP: %d", code)
	}
}

func TestNaiveEndpoint(t *testing.T) {
	e := newEnv(t)
	var res naive.Result
	if code := e.do(e.visitor(), "POST", "/api/naive", map[string]bool{"kill": true, "lateRepo": true}, &res); code != http.StatusOK {
		t.Fatalf("naive: %d", code)
	}
	if len(res.Problems) == 0 || res.Restarts != 1 {
		t.Fatalf("naive result %+v", res)
	}
}

func TestPlaybookEndpoint(t *testing.T) {
	e := newEnv(t)
	var pb struct {
		Name  string
		Steps []struct {
			ID        string
			DependsOn []string
			FanOut    bool
		}
	}
	if code := e.do(e.visitor(), "GET", "/api/playbooks/rotate", nil, &pb); code != http.StatusOK || len(pb.Steps) != 7 || pb.Steps[0].ID != "discover" {
		t.Fatalf("playbook %d %+v", code, pb)
	}
	if code := e.do(e.visitor(), "GET", "/api/playbooks/nope", nil, nil); code != http.StatusNotFound {
		t.Fatalf("missing playbook: %d", code)
	}
}
