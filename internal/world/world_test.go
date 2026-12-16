package world

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/MisbahAN/once/internal/engine"
	"github.com/MisbahAN/once/internal/ledger"
	"github.com/MisbahAN/once/internal/mongotest"
	"github.com/MisbahAN/once/playbooks"
)

var ctx = context.Background()

type clock struct{ t time.Time }

func (c *clock) Now() time.Time { return c.t }

type run struct {
	t      *testing.T
	e      *engine.Engine
	worlds Store
	clock  *clock
	plan   *engine.CrashPlan
	gen    int
	budget int
}

func newRun(t *testing.T, worlds Store, setup func(w *World)) *run {
	t.Helper()
	c := &clock{t: time.Date(2026, 3, 1, 9, 0, 0, 0, time.UTC)}
	w := Seed(c.t)
	if setup != nil {
		setup(w)
	}
	if err := worlds.Put(ctx, "sb", w, c.t.Add(24*time.Hour)); err != nil {
		t.Fatal(err)
	}
	pbs, err := playbooks.Load()
	if err != nil {
		t.Fatal(err)
	}
	r := &run{t: t, worlds: worlds, clock: c, budget: 10}
	r.e = &engine.Engine{
		Store:     ledger.NewMemory(c.Now),
		Adapters:  Env{Store: worlds, Sandbox: "sb", Now: c.Now}.Adapters(),
		Playbooks: pbs,
		Now:       c.Now,
		Lease:     time.Second,
		Crash: func(p engine.Point, ad, op string) {
			if r.plan.Hit(p, ad, op) {
				panic(engine.Crash{Point: p, Adapter: ad, Operation: op})
			}
		},
	}
	return r
}

// tick is one disposable worker: reconcile, advance, maybe die.
func (r *run) tick(campaignID string) (status ledger.CampaignStatus, crashed bool) {
	r.gen++
	worker := fmt.Sprintf("worker-%d", r.gen)
	defer func() {
		if rec := recover(); rec != nil {
			if _, ok := rec.(engine.Crash); !ok {
				panic(rec)
			}
			crashed = true
		}
	}()
	if _, err := r.e.Reconcile(ctx, worker, 10); err != nil {
		r.t.Fatal(err)
	}
	p, err := r.e.Advance(ctx, worker, campaignID, r.budget)
	if err != nil {
		r.t.Fatal(err)
	}
	return p.Status, false
}

// runToEnd ticks, a virtual second apart, until the campaign settles.
func (r *run) runToEnd(campaignID string, between func(i int)) (ledger.CampaignStatus, int) {
	crashes := 0
	for i := range 60 {
		if between != nil {
			between(i)
		}
		status, crashed := r.tick(campaignID)
		if crashed {
			crashes++
		}
		if status != "" && status != ledger.Running {
			return status, crashes
		}
		r.clock.t = r.clock.t.Add(time.Second)
	}
	r.t.Fatalf("campaign %s never settled", campaignID)
	return "", crashes
}

func (r *run) start(id, pb string, trigger ledger.Doc) {
	if err := r.e.Store.CreateCampaign(ctx, ledger.Campaign{ID: id, Sandbox: "sb", Playbook: pb, Trigger: trigger}); err != nil {
		r.t.Fatal(err)
	}
}

func (r *run) world() *World {
	w, err := r.worlds.Load(ctx, "sb")
	if err != nil {
		r.t.Fatal(err)
	}
	return w
}

// assertRotated checks the end state independently of the ledger.
func assertRotated(t *testing.T, w *World, now time.Time, wantRepos int) {
	t.Helper()
	u := w.user(LeakedUser)
	active := u.ActiveKeys()
	if len(active) != 1 || active[0].ID == LeakedKeyID {
		t.Fatalf("active keys = %+v, want exactly one new key", active)
	}
	if w.Authenticate(LeakedKeyID, now) {
		t.Fatal("leaked key still authenticates")
	}
	if got := w.Consumers(SecretName, active[0].ID); len(got) != wantRepos {
		t.Fatalf("repos on the new key = %v, want %d", got, wantRepos)
	}
	if left := w.Consumers(SecretName, LeakedKeyID); len(left) != 0 {
		t.Fatalf("repos still on the leaked key: %v", left)
	}
	if len(w.Mailbox) != 1 || w.Mailbox[0].To != Owner {
		t.Fatalf("mailbox = %+v, want one mail to the owner", w.Mailbox)
	}
	idToWrites := map[string]int{}
	for _, e := range w.Effects {
		if idToWrites[e.ActionID]++; idToWrites[e.ActionID] > 1 {
			t.Fatalf("action %s wrote twice: %+v", e.ActionID, w.Effects)
		}
	}
}

func TestRotateHappyPath(t *testing.T) {
	r := newRun(t, NewMemory(), nil)
	r.start("c1", "rotate", RotateTrigger())
	status, _ := r.runToEnd("c1", nil)
	if status != ledger.Done {
		t.Fatalf("status = %s", status)
	}
	assertRotated(t, r.world(), r.clock.t, 3)
	// 1 key + 3 secrets + 1 revoke + 1 mail
	if n := len(r.world().Effects); n != 6 {
		t.Fatalf("%d writes, want 6", n)
	}
}

func TestRotateCrashAtEveryWrite(t *testing.T) {
	for _, op := range []string{"iam:create_key", "github:update_secret", "iam:revoke_key", "mail:send"} {
		for _, point := range engine.Points {
			t.Run(string(point)+"/"+op, func(t *testing.T) {
				r := newRun(t, NewMemory(), nil)
				plan, err := engine.ParseCrashPlan(string(point) + ":" + op + ":1")
				if err != nil {
					t.Fatal(err)
				}
				r.plan = plan
				r.start("c1", "rotate", RotateTrigger())
				status, crashes := r.runToEnd("c1", nil)
				if status != ledger.Done || crashes != 1 {
					t.Fatalf("status %s, crashes %d", status, crashes)
				}
				assertRotated(t, r.world(), r.clock.t, 3)
			})
		}
	}
}

func TestRotateLateConsumer(t *testing.T) {
	r := newRun(t, NewMemory(), nil)
	r.budget = 1
	r.start("c1", "rotate", RotateTrigger())
	status, _ := r.runToEnd("c1", func(i int) {
		if i == 1 { // discovery ran in the first tick; rediscovery hasn't
			_ = r.worlds.Update(ctx, "sb", func(w *World) error { w.AddLateConsumer(r.clock.t); return nil })
		}
	})
	if status != ledger.Done {
		t.Fatalf("status = %s", status)
	}
	assertRotated(t, r.world(), r.clock.t, 4)
}

func TestRotateRespectsKeyLimit(t *testing.T) {
	r := newRun(t, NewMemory(), func(w *World) {
		u := w.user(LeakedUser)
		u.Keys = append(u.Keys, &Key{ID: "AKIASECONDKEY0000000"})
	})
	r.start("c1", "rotate", RotateTrigger())
	if status, _ := r.runToEnd("c1", nil); status != ledger.Halted {
		t.Fatalf("status = %s, want failed", status)
	}
	w := r.world()
	if n := len(w.user(LeakedUser).Keys); n != 2 {
		t.Fatalf("user has %d keys, want 2 (no third key leaked)", n)
	}
	if left := w.Consumers(SecretName, LeakedKeyID); len(left) != 3 {
		t.Fatalf("secrets changed despite the failure: %v", left)
	}
}

func TestRevokeWaitsForPropagation(t *testing.T) {
	r := newRun(t, NewMemory(), nil)
	r.start("c1", "rotate", RotateTrigger())
	r.runToEnd("c1", nil)
	acts, _ := r.e.Store.Actions(ctx, "c1")
	for _, a := range acts {
		if a.StepID != "revoke_key" {
			continue
		}
		sawUnknown := false
		for _, m := range a.History {
			sawUnknown = sawUnknown || m.To == ledger.Unknown
		}
		if !sawUnknown || a.State != ledger.Verified || a.Observed["authenticates"] != false {
			t.Fatalf("revoke history %+v observed %v", a.History, a.Observed)
		}
	}
}

func TestNotifyPlaybook(t *testing.T) {
	r := newRun(t, NewMemory(), nil)
	r.start("n1", "notify", ledger.Doc{"to": Owner, "subject": "hi", "body": "done"})
	if status, _ := r.runToEnd("n1", nil); status != ledger.Done {
		t.Fatalf("status = %s", status)
	}
	if w := r.world(); len(w.Mailbox) != 1 || w.Mailbox[0].Headers["X-Action-Id"] == "" {
		t.Fatalf("mailbox %+v", w.Mailbox)
	}
}

func TestAdaptersRefuseLateWrites(t *testing.T) {
	r := newRun(t, NewMemory(), nil)
	ad := r.e.Adapters["mail"]
	late := engine.WithDeadline(ctx, r.clock.t)
	if _, err := ad.Execute(late, "act_1", engine.Payload{"op": "send", "to": Owner, "subject": "s", "body": "b"}); !errors.Is(err, errLate) {
		t.Fatalf("got %v, want errLate", err)
	}
	if len(r.world().Mailbox) != 0 {
		t.Fatal("late write landed")
	}
}

func TestPrepareValidatesInputs(t *testing.T) {
	r := newRun(t, NewMemory(), nil)
	for _, a := range []ledger.Action{
		{Adapter: "iam", Operation: "create_key"},
		{Adapter: "iam", Operation: "destroy_everything", Inputs: ledger.Doc{"user": "x"}},
		{Adapter: "github", Operation: "update_secret", Inputs: ledger.Doc{"repo": "api", "secret": "S", "value": 7}},
		{Adapter: "mail", Operation: "send", Inputs: ledger.Doc{"to": "", "subject": "s", "body": "b"}},
	} {
		if _, err := r.e.Adapters[a.Adapter].Prepare(ctx, a); err == nil {
			t.Errorf("%s.%s %v accepted", a.Adapter, a.Operation, a.Inputs)
		}
	}
	if !IsWrite("iam", "create_key") || IsWrite("github", "find_consumers") {
		t.Fatal("IsWrite wrong")
	}
}

func TestMongoStore(t *testing.T) {
	db := mongotest.DB(t)
	s := NewMongo(db)
	if err := s.EnsureIndexes(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Load(ctx, "none"); !errors.Is(err, ErrNoWorld) {
		t.Fatalf("got %v", err)
	}
	r := newRun(t, s, nil)
	r.start("c1", "rotate", RotateTrigger())
	if status, _ := r.runToEnd("c1", nil); status != ledger.Done {
		t.Fatalf("status = %s", status)
	}
	assertRotated(t, r.world(), r.clock.t, 3)

	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := s.Update(ctx, "sb", func(w *World) error { w.Seq++; return nil }); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	before := r.world().Seq
	if err := s.Update(ctx, "sb", func(w *World) error { w.Seq = -1; return errors.New("abort") }); err == nil {
		t.Fatal("aborted update returned nil")
	}
	if r.world().Seq != before {
		t.Fatal("aborted update was committed")
	}
}

func TestPullRequestFlow(t *testing.T) {
	r := newRun(t, NewMemory(), nil)
	gh := r.e.Adapters["github"]
	open := engine.Payload{"op": "open_pr", "repo": BrokenRepo, "title": "fix", "body": "why", "patch": FixPatch}
	rec, err := gh.Execute(ctx, "act_pr", open)
	if err != nil {
		t.Fatal(err)
	}
	if found, _ := gh.Lookup(ctx, "act_pr"); !found.Landed || found.Receipt["branch"] != "recovery/act_pr" {
		t.Fatalf("lookup by branch: %+v", found)
	}
	if v, _ := gh.Verify(ctx, "act_pr", open); v.Outcome != engine.Verified {
		t.Fatalf("open_pr verify: %+v", v)
	}
	pr := engine.Payload{"repo": BrokenRepo, "pr": rec["number"]}
	with := func(op string, extra ...string) engine.Payload {
		p := engine.Payload{"op": op}
		for k, v := range pr {
			p[k] = v
		}
		for i := 0; i+1 < len(extra); i += 2 {
			p[extra[i]] = extra[i+1]
		}
		return p
	}
	if v, _ := gh.Verify(ctx, "act_wait", with("wait_ci")); v.Outcome != engine.Unknown {
		t.Fatalf("CI should still be running: %+v", v)
	}
	r.clock.t = r.clock.t.Add(CIDuration)
	if v, _ := gh.Verify(ctx, "act_wait", with("wait_ci")); v.Outcome != engine.Verified {
		t.Fatalf("CI should be done: %+v", v)
	}
	if v, _ := gh.Verify(ctx, "act_check", with("check_ci")); v.Outcome != engine.Verified {
		t.Fatalf("check_ci: %+v", v)
	}
	_ = r.worlds.Update(ctx, "sb", func(w *World) error { w.RenameCIField("conclusion"); return nil })
	if v, _ := gh.Verify(ctx, "act_check", with("check_ci")); v.Outcome != engine.Unknown || v.Observed["missingField"] != "status" {
		t.Fatalf("renamed field should be unknown: %+v", v)
	}
	if v, _ := gh.Verify(ctx, "act_check", with("check_ci", "statusField", "conclusion")); v.Outcome != engine.Verified {
		t.Fatalf("mapped field should verify: %+v", v)
	}
	if v, _ := gh.Verify(ctx, "act_check", with("check_ci", "statusField", "completed")); v.Outcome != engine.Failed {
		t.Fatalf("wrong mapping must fail: %+v", v)
	}
	if _, err := gh.Execute(ctx, "act_merge", with("merge_pr")); err != nil {
		t.Fatal(err)
	}
	if again, _ := gh.Execute(ctx, "act_merge2", with("merge_pr")); again["alreadyMerged"] != true {
		t.Fatalf("second merge: %v", again)
	}
	if found, _ := gh.Lookup(ctx, "act_merge"); !found.Landed {
		t.Fatal("merge not found by action")
	}
	if v, _ := gh.Verify(ctx, "act_merge", with("merge_pr")); v.Outcome != engine.Verified || r.world().repo(BrokenRepo).NeedsFix != "" {
		t.Fatalf("merge verify: %+v", v)
	}
	if _, err := gh.Execute(ctx, "act_x", engine.Payload{"op": "merge_pr", "repo": "ghost"}); !engine.IsPermanent(err) {
		t.Fatalf("unknown repo: %v", err)
	}
}
