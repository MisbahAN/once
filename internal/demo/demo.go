// Package demo plays the site's stories through the real API, in process and on
// a virtual clock, so recorded model answers and traces match what visitors see.
package demo

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"time"

	"github.com/MisbahAN/once/internal/api"
	"github.com/MisbahAN/once/internal/ledger"
	"github.com/MisbahAN/once/internal/model"
	"github.com/MisbahAN/once/internal/recall"
	"github.com/MisbahAN/once/internal/retro"
	"github.com/MisbahAN/once/internal/world"
	"github.com/MisbahAN/once/playbooks"
)

// Story is one demo run: a playbook, and the chaos a visitor arms right after the first tick.
type Story struct {
	Name     string   `json:"name"`
	Playbook string   `json:"playbook"`
	Chaos    []string `json:"chaos"`
}

// Stories are the runs the site has recorded model answers for.
var Stories = []Story{
	{Name: "rotate", Playbook: "rotate"},
	{Name: "crash", Playbook: "rotate", Chaos: []string{"kill_worker", "late_repo"}},
	{Name: "fix", Playbook: "fix"},
	{Name: "adapt", Playbook: "fix", Chaos: []string{"rename_field"}},
}

// Line is one event, timed from the campaign's start.
type Line struct {
	At     int64  `json:"at"`
	Worker string `json:"worker"`
	Text   string `json:"text"`
}

// Result is what a story produced.
type Result struct {
	Lines []Line
	Retro retro.Retro
}

// Run plays s to the end with one tick per virtual second.
func Run(ctx context.Context, client model.Client, s Story) (Result, error) {
	start := time.Date(2026, 3, 1, 9, 0, 0, 0, time.UTC)
	now := start
	clock := func() time.Time { return now }
	idx := recall.NewMemory()
	if err := recall.Seed(ctx, idx, recall.Hashed{}, now); err != nil {
		return Result{}, err
	}
	pbs, err := playbooks.Load()
	if err != nil {
		return Result{}, err
	}
	srv := httptest.NewServer(api.New(api.Config{
		Ledger: ledger.NewMemory(clock), Worlds: world.NewMemory(), Index: idx, Model: client,
		Limiter: &api.MemoryLimiter{Now: clock}, Playbooks: pbs, Now: clock,
		Log: slog.New(slog.DiscardHandler), TTL: time.Hour, Lease: 3 * time.Second,
	}))
	defer srv.Close()
	c := visitor{ctx: ctx, url: srv.URL, cookies: map[string]*http.Cookie{}}
	var created struct{ ID string }
	if err := c.do("POST", "/api/campaigns", map[string]string{"playbook": s.Playbook}, &created); err != nil {
		return Result{}, err
	}
	base := "/api/campaigns/" + created.ID
	for i := 0; ; i++ {
		if i == 60 {
			return Result{}, fmt.Errorf("%s did not finish", s.Name)
		}
		if i == 1 {
			for _, kind := range s.Chaos {
				if err := c.do("POST", base+"/chaos", map[string]string{"kind": kind}, nil); err != nil {
					return Result{}, err
				}
			}
		}
		var tick struct{ Status ledger.CampaignStatus }
		if err := c.do("POST", base+"/tick", nil, &tick); err != nil {
			return Result{}, err
		}
		if tick.Status != ledger.Running {
			break
		}
		now = now.Add(time.Second)
	}
	var res Result
	var view struct{ Events []ledger.Event }
	if err := c.do("GET", base, nil, &view); err != nil {
		return Result{}, err
	}
	for _, e := range view.Events {
		res.Lines = append(res.Lines, Line{At: e.At.Sub(start).Milliseconds(), Worker: e.Worker, Text: e.Text})
	}
	if err := c.do("GET", base+"/retro", nil, &res.Retro); err != nil {
		return Result{}, err
	}
	return res, nil
}

// visitor keeps the sandbox cookie like a browser.
type visitor struct {
	ctx     context.Context
	url     string
	cookies map[string]*http.Cookie
}

func (v visitor) do(method, path string, body, out any) error {
	var buf bytes.Buffer
	if body != nil {
		if err := json.NewEncoder(&buf).Encode(body); err != nil {
			return err
		}
	}
	req, err := http.NewRequestWithContext(v.ctx, method, v.url+path, &buf)
	if err != nil {
		return err
	}
	for _, ck := range v.cookies {
		req.AddCookie(ck)
	}
	resp, err := http.DefaultTransport.RoundTrip(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	for _, ck := range resp.Cookies() {
		v.cookies[ck.Name] = ck
	}
	if resp.StatusCode >= 300 {
		return fmt.Errorf("%s %s: %s", method, path, resp.Status)
	}
	if out != nil {
		return json.NewDecoder(resp.Body).Decode(out)
	}
	return nil
}
