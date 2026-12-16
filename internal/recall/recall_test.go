package recall_test

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/MisbahAN/once/internal/engine"
	"github.com/MisbahAN/once/internal/ledger"
	"github.com/MisbahAN/once/internal/mongotest"
	"github.com/MisbahAN/once/internal/recall"
	"github.com/MisbahAN/once/internal/world"
	"github.com/MisbahAN/once/playbooks"
)

var (
	ctx = context.Background()
	t0  = time.Date(2026, 3, 1, 9, 0, 0, 0, time.UTC)
	emb = recall.Hashed{}
)

func embed(t *testing.T, text string) []float64 {
	t.Helper()
	v, err := emb.Embed(ctx, text)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func seeded(t *testing.T, idx recall.Index) {
	t.Helper()
	if err := recall.Seed(ctx, idx, emb, t0); err != nil {
		t.Fatal(err)
	}
}

func TestHashedIsUnitAndDeterministic(t *testing.T) {
	a, b := embed(t, world.BrokenCI), embed(t, world.BrokenCI)
	var norm float64
	for i := range a {
		if a[i] != b[i] {
			t.Fatal("same text, different vectors")
		}
		norm += a[i] * a[i]
	}
	if norm < 0.999 || norm > 1.001 {
		t.Fatalf("norm² %f", norm)
	}
	if v := embed(t, "  !! "); len(v) != recall.Dims {
		t.Fatalf("empty text gave %d dims", len(v))
	}
}

func testIndex(t *testing.T, idx recall.Index, eventually func(func() bool)) {
	seeded(t, idx)
	var hits []recall.Hit
	eventually(func() bool {
		var err error
		hits, err = idx.Search(ctx, "sb", embed(t, world.BrokenCI), 3)
		if err != nil {
			t.Fatal(err)
		}
		return len(hits) == 3
	})
	if hits[0].Patch != world.FixPatch || hits[0].Score < recall.MinScore {
		t.Fatalf("best hit %+v", hits[0])
	}
	for _, h := range hits {
		if !h.Verified {
			t.Fatalf("recalled unverified experience %s", h.ID)
		}
		if h.Score > hits[0].Score {
			t.Fatal("hits not sorted by score")
		}
	}
	if _, err := idx.BySource(ctx, "act_nope"); !errors.Is(err, recall.ErrNotFound) {
		t.Fatalf("missing source: %v", err)
	}
	e := recall.Experience{ID: "exp_x", Problem: "p", Patch: "one", Source: "act_x", Verified: true, Embedding: embed(t, "p")}
	if err := idx.Put(ctx, e); err != nil {
		t.Fatal(err)
	}
	e.Patch = "two"
	if err := idx.Put(ctx, e); err != nil {
		t.Fatal(err)
	}
	got, err := idx.BySource(ctx, "act_x")
	if err != nil || got.Patch != "two" {
		t.Fatalf("put did not replace: %+v %v", got, err)
	}
}

func TestMemoryIndex(t *testing.T) {
	testIndex(t, recall.NewMemory(), func(ok func() bool) {
		if !ok() {
			t.Fatal("memory search incomplete")
		}
	})
}

func TestMongoIndex(t *testing.T) {
	idx := recall.NewMongo(mongotest.DB(t))
	c, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	if err := idx.EnsureIndexes(c); err != nil {
		t.Fatal(err)
	}
	if err := idx.EnsureIndexes(c); err != nil {
		t.Fatalf("second ensure: %v", err)
	}
	testIndex(t, idx, func(ok func() bool) { waitFor(t, ok) })
}

// waitFor polls ok, since new documents reach the vector index asynchronously.
func waitFor(t *testing.T, ok func() bool) {
	t.Helper()
	for range 120 {
		if ok() {
			return
		}
		time.Sleep(250 * time.Millisecond)
	}
	t.Fatal("vector search never caught up")
}

func TestUnverifiedClosestMatchIsSkipped(t *testing.T) {
	all := recall.NewMemory()
	seeded(t, all)
	// The unverified seed is the nearer text; the verified fix must still win.
	unverified := embed(t, "ImportError: cannot import name 'json' from 'requests.compat'")
	verified := embed(t, "CI failed after requests 2.32: ImportError cannot import name json from requests.compat")
	q := embed(t, world.BrokenCI)
	if dot(q, unverified) <= dot(q, verified) {
		t.Fatal("seed no longer tempting: unverified match should be closer")
	}
	hits, err := all.Search(ctx, "sb", q, 1)
	if err != nil || hits[0].ID != "exp_seed01" {
		t.Fatalf("hits %+v %v", hits, err)
	}
}

func dot(a, b []float64) float64 {
	var s float64
	for i := range a {
		s += a[i] * b[i]
	}
	return s
}

func seededMemory(t *testing.T) recall.Index {
	idx := recall.NewMemory()
	seeded(t, idx)
	return idx
}

func memStore(now func() time.Time) ledger.Store { return ledger.NewMemory(now) }

// fixRun drives the fix playbook against a simulated world with disposable workers.
type fixRun struct {
	t      *testing.T
	e      *engine.Engine
	idx    recall.Index
	worlds world.Store
	now    time.Time
	plan   *engine.CrashPlan
}

func newFixRun(t *testing.T, newStore func(now func() time.Time) ledger.Store, idx recall.Index) *fixRun {
	t.Helper()
	worlds := world.NewMemory()
	if err := worlds.Put(ctx, "sb", world.Seed(t0), t0.Add(24*time.Hour)); err != nil {
		t.Fatal(err)
	}
	pbs, err := playbooks.Load()
	if err != nil {
		t.Fatal(err)
	}
	r := &fixRun{t: t, idx: idx, worlds: worlds, now: t0}
	now := func() time.Time { return r.now }
	store := newStore(now)
	adapters := world.Env{Store: worlds, Sandbox: "sb", Now: now}.Adapters()
	adapters["recall"] = recall.Adapter{Index: idx, Embedder: emb, Now: now, Sandbox: "sb", TTL: time.Hour}
	r.e = &engine.Engine{
		Store: store, Adapters: adapters, Playbooks: pbs, Now: now, Lease: time.Second,
		Crash: func(p engine.Point, ad, op string) {
			if r.plan.Hit(p, ad, op) {
				panic(engine.Crash{Point: p, Adapter: ad, Operation: op})
			}
		},
	}
	if err := store.CreateCampaign(ctx, ledger.Campaign{ID: "c1", Sandbox: "sb", Playbook: "fix", Trigger: world.FixTrigger()}); err != nil {
		t.Fatal(err)
	}
	return r
}

func (r *fixRun) runToEnd() (ledger.CampaignStatus, int) {
	crashes := 0
	for gen := range 60 {
		status, crashed := r.tick(fmt.Sprintf("worker-%d", gen))
		if crashed {
			crashes++
		}
		if status != "" && status != ledger.Running {
			return status, crashes
		}
		r.now = r.now.Add(time.Second)
	}
	r.t.Fatal("fix campaign never settled")
	return "", crashes
}

func (r *fixRun) tick(worker string) (status ledger.CampaignStatus, crashed bool) {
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
	p, err := r.e.Advance(ctx, worker, "c1", 10)
	if err != nil {
		r.t.Fatal(err)
	}
	return p.Status, false
}

// assertFixed checks the world and the index, not the ledger.
func (r *fixRun) assertFixed() {
	t := r.t
	w, err := r.worlds.Load(ctx, "sb")
	if err != nil {
		t.Fatal(err)
	}
	merged := 0
	for _, pr := range w.PRs {
		if pr.Repo != world.BrokenRepo {
			t.Fatalf("PR on %s", pr.Repo)
		}
		if pr.Merged {
			merged++
		}
		if pr.Patch != world.FixPatch {
			t.Fatalf("PR applied %q, the unverified fix leaked", pr.Patch)
		}
	}
	if len(w.PRs) != 1 || merged != 1 {
		t.Fatalf("%d PRs, %d merged; want exactly one", len(w.PRs), merged)
	}
	acts, err := r.e.Store.Actions(ctx, "c1")
	if err != nil {
		t.Fatal(err)
	}
	var promote string
	for _, a := range acts {
		if a.StepID == "promote" {
			promote = a.ID
		}
	}
	e, err := r.idx.BySource(ctx, promote)
	if err != nil || !e.Verified || e.Patch != world.FixPatch || e.Problem != world.BrokenCI {
		t.Fatalf("promoted experience %+v %v", e, err)
	}
}

func TestFixPlaybook(t *testing.T) {
	r := newFixRun(t, memStore, seededMemory(t))
	if status, _ := r.runToEnd(); status != ledger.Done {
		t.Fatalf("status %s", status)
	}
	r.assertFixed()
	hits, err := r.idx.Search(ctx, "sb", embed(t, world.BrokenCI), 1)
	if err != nil || hits[0].Source == "seed:1" {
		t.Fatalf("new experience should now be the best match: %+v %v", hits, err)
	}
}

func TestFixPlaybookCrashAtEveryWrite(t *testing.T) {
	for _, op := range []string{"github:open_pr", "github:merge_pr", "recall:promote"} {
		for _, point := range engine.Points {
			t.Run(string(point)+"/"+op, func(t *testing.T) {
				r := newFixRun(t, memStore, seededMemory(t))
				plan, err := engine.ParseCrashPlan(string(point) + ":" + op + ":1")
				if err != nil {
					t.Fatal(err)
				}
				r.plan = plan
				status, crashes := r.runToEnd()
				if status != ledger.Done || crashes != 1 {
					t.Fatalf("status %s, crashes %d", status, crashes)
				}
				r.assertFixed()
			})
		}
	}
}

func TestFixWithoutVerifiedMatchFails(t *testing.T) {
	r := newFixRun(t, memStore, seededMemory(t))
	if err := r.e.Store.CreateCampaign(ctx, ledger.Campaign{ID: "c2", Sandbox: "sb", Playbook: "fix",
		Trigger: ledger.Doc{"repo": world.BrokenRepo, "failure": "segfault in libxml2 during XSLT transform"}}); err != nil {
		t.Fatal(err)
	}
	p, err := r.e.Advance(ctx, "worker-1", "c2", 10)
	if err != nil {
		t.Fatal(err)
	}
	if p.Status != ledger.Halted {
		t.Fatalf("status %s; a fix with no verified match must fail, not guess", p.Status)
	}
}

func TestPromoteCommitsInLedgerTransaction(t *testing.T) {
	db := mongotest.DB(t)
	idx := recall.NewMongo(db)
	c, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	if err := idx.EnsureIndexes(c); err != nil {
		t.Fatal(err)
	}
	seeded(t, idx)
	waitFor(t, func() bool {
		hits, err := idx.Search(ctx, "sb", embed(t, world.BrokenCI), 3)
		return err == nil && len(hits) == 3
	})
	r := newFixRun(t, func(now func() time.Time) ledger.Store {
		store := ledger.NewMongo(db, now)
		if err := store.EnsureIndexes(ctx); err != nil {
			t.Fatal(err)
		}
		return store
	}, idx)
	if status, _ := r.runToEnd(); status != ledger.Done {
		t.Fatalf("status %s", status)
	}
	r.assertFixed()
}

func TestPrepareValidates(t *testing.T) {
	ad := recall.Adapter{}
	for _, a := range []ledger.Action{
		{Adapter: "recall", Operation: "nope"},
		{Adapter: "recall", Operation: "search"},
		{Adapter: "recall", Operation: "draft", Inputs: ledger.Doc{"repo": "x"}},
		{Adapter: "recall", Operation: "promote", Inputs: ledger.Doc{"problem": "p", "patch": "x"}},
	} {
		if _, err := ad.Prepare(ctx, a); err == nil {
			t.Errorf("%s with %v: want error", a.Operation, a.Inputs)
		}
	}
}

func testSandboxes(t *testing.T, idx recall.Index, eventually func(func() bool)) {
	seeded(t, idx)
	mine := recall.Experience{ID: "exp_mine", Problem: world.BrokenCI, Patch: "mine", Source: "act_mine", Sandbox: "a", Verified: true, Embedding: embed(t, world.BrokenCI)}
	if err := idx.Put(ctx, mine); err != nil {
		t.Fatal(err)
	}
	q := embed(t, world.BrokenCI)
	eventually(func() bool {
		hits, err := idx.Search(ctx, "a", q, 1)
		return err == nil && len(hits) == 1 && hits[0].ID == "exp_mine"
	})
	hits, err := idx.Search(ctx, "b", q, 5)
	if err != nil {
		t.Fatal(err)
	}
	for _, h := range hits {
		if h.Sandbox != "" {
			t.Fatalf("sandbox b recalled %s from sandbox %q", h.ID, h.Sandbox)
		}
	}
	if len(hits) != 3 {
		t.Fatalf("sandbox b sees %d shared seeds, want 3", len(hits))
	}
}

func TestMemorySandboxes(t *testing.T) {
	testSandboxes(t, recall.NewMemory(), func(ok func() bool) {
		if !ok() {
			t.Fatal("own experience not recalled")
		}
	})
}

func TestMongoSandboxes(t *testing.T) {
	idx := recall.NewMongo(mongotest.DB(t))
	c, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	if err := idx.EnsureIndexes(c); err != nil {
		t.Fatal(err)
	}
	testSandboxes(t, idx, func(ok func() bool) { waitFor(t, ok) })
}
