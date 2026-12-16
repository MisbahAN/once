package engine

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/MisbahAN/once/internal/ledger"
)

var ctx = context.Background()

// fakeWorld is an external system that records every write stamped with an action ID.
type fakeWorld struct {
	mu          sync.Mutex
	effects     map[string]int // actionID -> writes landed
	execFails   int            // next N executes fail without landing
	ambiguous   int            // next N executes land, then return an error
	refuse      bool           // executes are refused permanently
	verdicts    []Outcome      // verify outcomes to return in order; then Verified
	needField   string         // verify is unknown unless the payload names this field
	promoteErr  error
	promoted    []string
	prepareFail bool
	lookupErrs  int
	verifyErr   error
	deadline    time.Time
}

func newWorld() *fakeWorld { return &fakeWorld{effects: map[string]int{}} }

func (w *fakeWorld) Name() string { return "fake" }

func (w *fakeWorld) Prepare(_ context.Context, a ledger.Action) (Payload, error) {
	if w.prepareFail {
		return nil, errors.New("bad inputs")
	}
	return Payload{"inputs": a.Inputs}, nil
}

func (w *fakeWorld) Execute(ctx context.Context, id string, _ Payload) (Receipt, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.deadline, _ = Deadline(ctx)
	switch {
	case w.refuse:
		return nil, Permanent(errors.New("LimitExceeded"))
	case w.execFails > 0:
		w.execFails--
		return nil, errors.New("timeout before landing")
	}
	w.effects[id]++
	if w.ambiguous > 0 {
		w.ambiguous--
		return nil, errors.New("timeout after landing")
	}
	return Receipt{"ref": "r-" + id}, nil
}

func (w *fakeWorld) Lookup(_ context.Context, id string) (Found, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.lookupErrs > 0 {
		w.lookupErrs--
		return Found{}, errors.New("lookup timed out")
	}
	if w.effects[id] > 0 {
		return Found{Landed: true, Receipt: Receipt{"ref": "r-" + id}}, nil
	}
	return Found{}, nil
}

func (w *fakeWorld) Verify(_ context.Context, id string, p Payload) (Verdict, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.verifyErr != nil {
		return Verdict{}, w.verifyErr
	}
	if len(w.verdicts) > 0 {
		v := w.verdicts[0]
		w.verdicts = w.verdicts[1:]
		return Verdict{Outcome: v, Observed: ledger.Doc{"conclusion": "success"}}, nil
	}
	if w.needField != "" && p["field"] != w.needField {
		return Verdict{Outcome: Unknown, Observed: ledger.Doc{"conclusion": "success"}}, nil
	}
	if w.effects[id] == 0 {
		return Verdict{Outcome: Failed}, nil
	}
	return Verdict{Outcome: Verified, Observed: ledger.Doc{"landed": w.effects[id]}}, nil
}

func (w *fakeWorld) OnVerified(_ context.Context, a ledger.Action, _ Payload) error {
	if w.promoteErr != nil {
		return w.promoteErr
	}
	w.promoted = append(w.promoted, a.ID)
	return nil
}

type fixedResolver struct {
	proposal ledger.Doc
	err      error
}

func (r fixedResolver) Propose(context.Context, ledger.Action, ledger.Doc) (ledger.Doc, error) {
	return r.proposal, r.err
}

type clock struct{ t time.Time }

func (c *clock) Now() time.Time          { return c.t }
func (c *clock) Advance(d time.Duration) { c.t = c.t.Add(d) }

type harness struct {
	e     *Engine
	world *fakeWorld
	clock *clock
	store *ledger.Memory
}

func newHarness() *harness {
	c := &clock{t: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)}
	s := ledger.NewMemory(c.Now)
	w := newWorld()
	e := &Engine{Store: s, Adapters: map[string]Adapter{"fake": w}, Resolvers: map[string]Resolver{}, Now: c.Now, Lease: time.Second}
	_ = s.CreateCampaign(ctx, ledger.Campaign{ID: "c1", Playbook: "p"})
	return &harness{e: e, world: w, clock: c, store: s}
}

func (h *harness) action(onUnknown string) string {
	a := ledger.Action{ID: ledger.ActionID("c1", "s", ""), CampaignID: "c1", StepID: "s", Adapter: "fake", Operation: "write", OnUnknown: onUnknown}
	if err := h.store.EnsureAction(ctx, a); err != nil {
		panic(err)
	}
	return a.ID
}

// drive runs one worker, reporting whether it crashed.
func (h *harness) drive(t *testing.T, worker, id string) (state ledger.State, crashed bool) {
	t.Helper()
	defer func() {
		if r := recover(); r != nil {
			if _, ok := r.(Crash); !ok {
				panic(r)
			}
			crashed = true
		}
	}()
	state, err := h.e.Drive(ctx, worker, id)
	if err != nil {
		t.Fatalf("%s: %v", worker, err)
	}
	return state, false
}

func (h *harness) get(id string) ledger.Action {
	a, _ := h.store.Action(ctx, id)
	return a
}

func TestDriveHappyPath(t *testing.T) {
	h := newHarness()
	id := h.action("")
	if state, _ := h.drive(t, "w1", id); state != ledger.Verified {
		t.Fatalf("state = %s", state)
	}
	a := h.get(id)
	var path []ledger.State
	for _, m := range a.History {
		path = append(path, m.To)
	}
	if fmt.Sprint(path) != "[sent receipt verified]" || h.world.effects[id] != 1 || len(h.world.promoted) != 1 {
		t.Fatalf("path %v, effects %d, promoted %v", path, h.world.effects[id], h.world.promoted)
	}
	if state, _ := h.drive(t, "w2", id); state != ledger.Verified || h.world.effects[id] != 1 {
		t.Fatal("driving a verified action did something")
	}
}

func TestCrashAtEveryPointRecoversOnce(t *testing.T) {
	for _, point := range Points {
		t.Run(string(point), func(t *testing.T) {
			h := newHarness()
			id := h.action("")
			plan := &CrashPlan{Point: point, N: 1}
			h.e.Crash = func(p Point, ad, op string) {
				if plan.Hit(p, ad, op) {
					panic(Crash{p, ad, op})
				}
			}
			if _, crashed := h.drive(t, "worker-1", id); !crashed {
				t.Fatal("no crash")
			}
			if state, _ := h.drive(t, "worker-2", id); state.Terminal() {
				t.Fatal("worker-2 recovered under a live lease")
			}
			h.clock.Advance(2 * time.Second)
			if state, _ := h.drive(t, "worker-2", id); state != ledger.Verified {
				t.Fatalf("after recovery: %s (%+v)", state, h.get(id).History)
			}
			if n := h.world.effects[id]; n != 1 {
				t.Fatalf("write landed %d times, want 1", n)
			}
		})
	}
}

func TestAmbiguousErrorIsLookedUpNotRepeated(t *testing.T) {
	h := newHarness()
	id := h.action("")
	h.world.ambiguous = 1
	if state, _ := h.drive(t, "w1", id); state != ledger.Sent {
		t.Fatalf("state = %s, want sent", state)
	}
	h.clock.Advance(2 * time.Second)
	if n, err := h.e.Reconcile(ctx, "w2", 10); err != nil || n != 1 {
		t.Fatalf("reconcile: %d %v", n, err)
	}
	if a := h.get(id); a.State != ledger.Verified || h.world.effects[id] != 1 || a.Attempts != 1 {
		t.Fatalf("state %s effects %d attempts %d", a.State, h.world.effects[id], a.Attempts)
	}
}

func TestFailedExecutesAreBounded(t *testing.T) {
	h := newHarness()
	id := h.action("")
	h.world.execFails = 10
	h.drive(t, "w1", id)
	for i := range 5 {
		h.clock.Advance(2 * time.Second)
		h.drive(t, fmt.Sprintf("w%d", i+2), id)
	}
	if a := h.get(id); a.State != ledger.Failed || a.Attempts != DefaultMaxAttempts || h.world.effects[id] != 0 {
		t.Fatalf("state %s attempts %d effects %d", a.State, a.Attempts, h.world.effects[id])
	}
}

func TestRetryAfterFailedExecuteLandsOnce(t *testing.T) {
	h := newHarness()
	id := h.action("")
	h.world.execFails = 1
	h.drive(t, "w1", id)
	h.clock.Advance(2 * time.Second)
	if state, _ := h.drive(t, "w2", id); state != ledger.Verified || h.world.effects[id] != 1 || h.get(id).Attempts != 2 {
		t.Fatalf("state %s effects %d", state, h.world.effects[id])
	}
}

func TestTerminalOutcomes(t *testing.T) {
	tests := []struct {
		name  string
		setup func(*harness)
		want  ledger.State
	}{
		{"refused", func(h *harness) { h.world.refuse = true }, ledger.Failed},
		{"prepare fails", func(h *harness) { h.world.prepareFail = true }, ledger.Failed},
		{"verify negative", func(h *harness) { h.world.verdicts = []Outcome{Failed} }, ledger.Failed},
		{"bogus outcome is unknown", func(h *harness) { h.world.verdicts = []Outcome{"yes"} }, ledger.Unknown},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := newHarness()
			id := h.action("")
			tt.setup(h)
			if state, _ := h.drive(t, "w1", id); state != tt.want {
				t.Fatalf("state = %s, want %s", state, tt.want)
			}
		})
	}
}

func TestAdaptation(t *testing.T) {
	tests := []struct {
		name     string
		resolver Resolver
		want     ledger.State
	}{
		{"right mapping verifies", fixedResolver{proposal: ledger.Doc{"field": "conclusion"}}, ledger.Verified},
		{"wrong mapping fails", fixedResolver{proposal: ledger.Doc{"field": "state"}}, ledger.Failed},
		{"no proposal fails", fixedResolver{err: errors.New("model declined")}, ledger.Failed},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := newHarness()
			h.e.Resolvers["mapping"] = tt.resolver
			h.world.needField = "conclusion"
			id := h.action("mapping")
			if state, _ := h.drive(t, "w1", id); state != tt.want {
				t.Fatalf("state = %s, want %s (%+v)", state, tt.want, h.get(id).History)
			}
		})
	}
}

func TestUnknownWithoutResolverIsRecheckedThenGivenUp(t *testing.T) {
	h := newHarness()
	id := h.action("")
	h.world.verdicts = []Outcome{Unknown, Unknown}
	h.drive(t, "w1", id)
	h.clock.Advance(2 * time.Second)
	if state, _ := h.drive(t, "w2", id); state != ledger.Unknown {
		t.Fatalf("state = %s, want still unknown", state)
	}
	h.clock.Advance(2 * time.Second)
	if state, _ := h.drive(t, "w3", id); state != ledger.Verified {
		t.Fatalf("state = %s, want verified once the effect shows", state)
	}

	h = newHarness()
	id = h.action("")
	h.world.needField = "never"
	for i := range DefaultMaxVerifies + 1 {
		h.drive(t, fmt.Sprintf("w%d", i), id)
		h.clock.Advance(2 * time.Second)
	}
	if a := h.get(id); a.State != ledger.Failed {
		t.Fatalf("state = %s, want failed after %d checks", a.State, DefaultMaxVerifies)
	}
}

func TestPromotionIsAtomicWithVerified(t *testing.T) {
	h := newHarness()
	id := h.action("")
	h.world.promoteErr = errors.New("insert failed")
	if _, err := h.e.Drive(ctx, "w1", id); err == nil {
		t.Fatal("promotion error swallowed")
	}
	if a := h.get(id); a.State != ledger.Receipt {
		t.Fatalf("state = %s, want receipt (verified rolled back)", a.State)
	}
	h.world.promoteErr = nil
	h.clock.Advance(2 * time.Second)
	if state, _ := h.drive(t, "w2", id); state != ledger.Verified || len(h.world.promoted) != 1 {
		t.Fatalf("state %s promoted %v", state, h.world.promoted)
	}
}

func TestConcurrentWorkersWriteOnce(t *testing.T) {
	h := newHarness()
	id := h.action("")
	var wg sync.WaitGroup
	for i := range 16 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := h.e.Drive(ctx, fmt.Sprintf("w%d", i), id); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if h.world.effects[id] != 1 || h.get(id).State != ledger.Verified {
		t.Fatalf("effects %d state %s", h.world.effects[id], h.get(id).State)
	}
}

func TestDriveUnknownAdapterOrAction(t *testing.T) {
	h := newHarness()
	if _, err := h.e.Drive(ctx, "w1", "act_none"); !errors.Is(err, ledger.ErrNotFound) {
		t.Fatalf("got %v", err)
	}
	_ = h.store.EnsureAction(ctx, ledger.Action{ID: "act_x", CampaignID: "c1", StepID: "x", Adapter: "ghost"})
	if _, err := h.e.Drive(ctx, "w1", "act_x"); err == nil {
		t.Fatal("unknown adapter accepted")
	}
}

func TestParseCrashPlan(t *testing.T) {
	p, err := ParseCrashPlan("sent_before_receipt:github:update_secret:2")
	if err != nil {
		t.Fatal(err)
	}
	hits := []bool{
		p.Hit(SentBeforeReceipt, "iam", "update_secret"),
		p.Hit(SentBeforeExecute, "github", "update_secret"),
		p.Hit(SentBeforeReceipt, "github", "update_secret"),
		p.Hit(SentBeforeReceipt, "github", "update_secret"),
		p.Hit(SentBeforeReceipt, "github", "update_secret"),
	}
	if fmt.Sprint(hits) != "[false false false true false]" || !p.Fired() {
		t.Fatalf("hits = %v", hits)
	}
	bare, _ := ParseCrashPlan("receipt_before_verify")
	if !bare.Hit(ReceiptBeforeVerify, "mail", "send") {
		t.Fatal("bare point should match any adapter")
	}
	for _, bad := range []string{"", "nowhere", "sent_before_receipt:a:b:0", "sent_before_receipt:a:b:x", "sent_before_receipt:a:b:1:extra"} {
		if _, err := ParseCrashPlan(bad); err == nil {
			t.Errorf("ParseCrashPlan(%q) accepted", bad)
		}
	}
	var nilPlan *CrashPlan
	if nilPlan.Hit(SentBeforeExecute, "", "") || nilPlan.Fired() {
		t.Fatal("nil plan fired")
	}
}

func TestRecoveryEdgeCases(t *testing.T) {
	h := newHarness()
	id := h.action("")
	h.world.ambiguous, h.world.lookupErrs = 1, 1
	h.drive(t, "w1", id)
	h.clock.Advance(2 * time.Second)
	if state, _ := h.drive(t, "w2", id); state != ledger.Sent {
		t.Fatalf("state after failed lookup = %s, want sent", state)
	}
	h.clock.Advance(2 * time.Second)
	if state, _ := h.drive(t, "w3", id); state != ledger.Verified || h.world.effects[id] != 1 {
		t.Fatalf("state %s effects %d", state, h.world.effects[id])
	}

	h = newHarness()
	id = h.action("")
	h.world.ambiguous = 1
	h.drive(t, "w1", id)
	h.world.prepareFail = true
	h.clock.Advance(2 * time.Second)
	if state, _ := h.drive(t, "w2", id); state != ledger.Failed {
		t.Fatalf("state = %s, want failed when inputs no longer build", state)
	}
}

func TestReconcileReceiptAndUnknown(t *testing.T) {
	h := newHarness()
	id := h.action("")
	h.e.Crash = func(p Point, ad, op string) {
		if p == ReceiptBeforeVerify {
			panic(Crash{p, ad, op})
		}
	}
	h.drive(t, "w1", id)
	h.e.Crash = nil
	if n, _ := h.e.Reconcile(ctx, "w2", 10); n != 0 {
		t.Fatal("reconciled under a live lease")
	}
	h.clock.Advance(2 * time.Second)
	if n, err := h.e.Reconcile(ctx, "w2", 10); n != 1 || err != nil || h.get(id).State != ledger.Verified {
		t.Fatalf("n=%d err=%v state=%s", n, err, h.get(id).State)
	}
}

func TestContractDetails(t *testing.T) {
	h := newHarness()
	id := h.action("")
	h.world.verifyErr = errors.New("api down")
	if state, _ := h.drive(t, "w1", id); state != ledger.Unknown {
		t.Fatalf("verify error gave %s, want unknown", state)
	}
	if a := h.get(id); !h.world.deadline.Equal(a.DeadlineAt) || a.Observed["error"] != "api down" {
		t.Fatalf("deadline %v vs %v, observed %v", h.world.deadline, a.DeadlineAt, a.Observed)
	}
	base := errors.New("LimitExceeded")
	if err := Permanent(base); !errors.Is(err, base) || !IsPermanent(fmt.Errorf("wrapped: %w", err)) || IsPermanent(base) {
		t.Fatal("Permanent does not wrap")
	}
	if got := (Crash{SentBeforeReceipt, "iam", "create_key"}).String(); got != "crash at sent_before_receipt on iam.create_key" {
		t.Fatal(got)
	}
}
