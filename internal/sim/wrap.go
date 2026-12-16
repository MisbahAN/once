package sim

import (
	"context"
	"errors"
	"time"

	"github.com/MisbahAN/once/internal/engine"
	"github.com/MisbahAN/once/internal/ledger"
)

// Faults are per-call probabilities of each injected failure.
type Faults struct {
	CrashAtYield  float64 // die at any store or adapter call
	CrashAtPoint  float64 // die at an engine crash point
	ExecFail      float64 // an execute fails before landing
	ExecAmbiguous float64 // an execute lands, then reports an error
	CallErr       float64 // a lookup or verify errors
	Slow          float64 // a call stalls past the caller's lease
	Redeliver     float64 // a worker is handed an action it may already be driving
}

var errInjected = errors.New("injected failure")

func isEngineCrash(r any) bool {
	_, ok := r.(engine.Crash)
	return ok
}

// store wraps the ledger so every call is a preemption point.
type store struct {
	ledger.Store
	s *scheduler
}

func (st store) around() func() {
	st.s.yield()
	return st.s.yield
}

func (st store) Transition(ctx context.Context, id string, from, to ledger.State, p ledger.Patch) (ledger.Action, error) {
	defer st.around()()
	return st.Store.Transition(ctx, id, from, to, p)
}

func (st store) Claim(ctx context.Context, id string, state ledger.State, w string, lease time.Duration) (ledger.Action, error) {
	defer st.around()()
	return st.Store.Claim(ctx, id, state, w, lease)
}

func (st store) BeginAttempt(ctx context.Context, id, w string, n int, lease time.Duration) (ledger.Action, error) {
	defer st.around()()
	return st.Store.BeginAttempt(ctx, id, w, n, lease)
}

func (st store) Adapt(ctx context.Context, id, w string, d ledger.Doc) (ledger.Action, error) {
	defer st.around()()
	return st.Store.Adapt(ctx, id, w, d)
}

func (st store) EnsureAction(ctx context.Context, a ledger.Action) error {
	defer st.around()()
	return st.Store.EnsureAction(ctx, a)
}

func (st store) Action(ctx context.Context, id string) (ledger.Action, error) {
	st.s.yield()
	return st.Store.Action(ctx, id)
}

func (st store) Actions(ctx context.Context, campaignID string) ([]ledger.Action, error) {
	st.s.yield()
	return st.Store.Actions(ctx, campaignID)
}

func (st store) Due(ctx context.Context, now time.Time, limit int) ([]ledger.Action, error) {
	st.s.yield()
	return st.Store.Due(ctx, now, limit)
}

func (st store) FinishCampaign(ctx context.Context, id string, status ledger.CampaignStatus) error {
	defer st.around()()
	return st.Store.FinishCampaign(ctx, id, status)
}

// effect is one write that landed in the outside world.
type effect struct {
	actionID, worker string
	at               time.Time
	byHolder         bool // the writer held a live lease on the action when it landed
}

// adapter injects faults around a real adapter and records every write that lands.
// The inner adapter's contract: a nil error from Execute means the write landed.
type adapter struct {
	engine.Adapter
	s       *scheduler
	ledger  ledger.Store // unwrapped, so checks don't yield
	faults  *Faults
	lease   time.Duration
	effects *[]effect
	// isWrite says which operations change the world; reads may repeat freely.
	isWrite func(adapter, op string) bool
}

func (ad adapter) Prepare(ctx context.Context, a ledger.Action) (engine.Payload, error) {
	ad.s.yield()
	return ad.Adapter.Prepare(ctx, a)
}

// call stalls, yields, and refuses to act past the caller's lease deadline:
// a write either lands before the deadline or never (the guarantee's assumption).
func (ad adapter) call(ctx context.Context) error {
	if ad.s.maybe(ad.faults.Slow) {
		ad.s.advance(ad.lease + ad.s.jitter(ad.lease))
	}
	ad.s.yield()
	if d, ok := engine.Deadline(ctx); ok && !ad.s.Now().Before(d) {
		return context.DeadlineExceeded
	}
	return nil
}

func (ad adapter) Execute(ctx context.Context, actionID string, p engine.Payload) (engine.Receipt, error) {
	if err := ad.call(ctx); err != nil {
		return nil, err
	}
	if ad.s.maybe(ad.faults.ExecFail) {
		return nil, errInjected
	}
	r, err := ad.Adapter.Execute(ctx, actionID, p)
	if err != nil {
		return r, err
	}
	a, _ := ad.ledger.Action(ctx, actionID)
	if !ad.isWrite(a.Adapter, a.Operation) {
		return r, nil
	}
	w := ad.s.current.id
	*ad.effects = append(*ad.effects, effect{actionID: actionID, worker: w, at: ad.s.Now(), byHolder: a.LeaseHolder == w && ad.s.Now().Before(a.DeadlineAt)})
	ad.s.trace.add(ad.s.Now(), w, "write landed %s.%s %s", a.Adapter, a.Operation, actionID)
	if ad.s.maybe(ad.faults.ExecAmbiguous) {
		return nil, errInjected
	}
	return r, nil
}

func (ad adapter) Lookup(ctx context.Context, actionID string) (engine.Found, error) {
	if err := ad.call(ctx); err != nil {
		return engine.Found{}, err
	}
	if ad.s.maybe(ad.faults.CallErr) {
		return engine.Found{}, errInjected
	}
	return ad.Adapter.Lookup(ctx, actionID)
}

func (ad adapter) Verify(ctx context.Context, actionID string, p engine.Payload) (engine.Verdict, error) {
	if err := ad.call(ctx); err != nil {
		return engine.Verdict{}, err
	}
	if ad.s.maybe(ad.faults.CallErr) {
		return engine.Verdict{}, errInjected
	}
	return ad.Adapter.Verify(ctx, actionID, p)
}

// OnVerified forwards the optional promotion hook so wrapping keeps the contract.
func (ad adapter) OnVerified(ctx context.Context, a ledger.Action, p engine.Payload) error {
	if pr, ok := ad.Adapter.(engine.Promoter); ok {
		return pr.OnVerified(ctx, a, p)
	}
	return nil
}
