package engine

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/MisbahAN/once/internal/ledger"
	"github.com/MisbahAN/once/internal/playbook"
)

// Engine drives actions and campaigns. A zero Lease or MaxAttempts takes the default.
type Engine struct {
	Store     ledger.Store
	Adapters  map[string]Adapter
	Resolvers map[string]Resolver
	Playbooks map[string]*playbook.Playbook
	Now       func() time.Time
	// Lease is how long a worker owns an in-flight action before another may claim it.
	Lease time.Duration
	// MaxAttempts bounds executes of one action, counting the first.
	MaxAttempts int
	// MaxVerifies bounds checks of an action stuck in unknown.
	MaxVerifies int
	// Crash, when set, is called at every crash point and may panic with a Crash.
	Crash func(point Point, adapter, operation string)
	Log   *slog.Logger
}

// Defaults for a zero Engine field.
const (
	DefaultLease       = 15 * time.Second
	DefaultMaxAttempts = 3
	DefaultMaxVerifies = 5
)

func (e *Engine) lease() time.Duration {
	if e.Lease > 0 {
		return e.Lease
	}
	return DefaultLease
}

func (e *Engine) maxAttempts() int {
	if e.MaxAttempts > 0 {
		return e.MaxAttempts
	}
	return DefaultMaxAttempts
}

func (e *Engine) maxVerifies() int {
	if e.MaxVerifies > 0 {
		return e.MaxVerifies
	}
	return DefaultMaxVerifies
}

func (e *Engine) crash(point Point, a ledger.Action) {
	if e.Crash != nil {
		e.Crash(point, a.Adapter, a.Operation)
	}
}

func (e *Engine) event(ctx context.Context, a ledger.Action, worker, format string, args ...any) {
	text := fmt.Sprintf(format, args...)
	if err := e.Store.AppendEvent(ctx, a.CampaignID, ledger.Event{At: e.Now(), Worker: worker, Text: text}); err != nil && e.Log != nil {
		e.Log.Warn("append event", "campaign", a.CampaignID, "err", err)
	}
}

// Drive advances one action as far as it can go now and returns its state after.
// It is safe to call concurrently from any number of workers: fences and leases
// make sure at most one of them touches the outside world for this action.
func (e *Engine) Drive(ctx context.Context, worker, actionID string) (ledger.State, error) {
	a, err := e.Store.Action(ctx, actionID)
	if err != nil {
		return "", err
	}
	ad, ok := e.Adapters[a.Adapter]
	if !ok {
		return a.State, fmt.Errorf("action %s: no adapter %q", a.ID, a.Adapter)
	}
	before := a
	switch {
	case a.State.Terminal():
		return a.State, nil
	case a.State == ledger.Intended:
		a, err = e.start(ctx, worker, ad, a)
	default:
		a, err = e.recover(ctx, worker, ad, a)
	}
	if errors.Is(err, ledger.ErrFenceLost) || errors.Is(err, ledger.ErrLeaseHeld) {
		return a.State, nil // another worker owns it; not our error
	}
	if a.State != before.State {
		e.event(ctx, a, worker, "%s %s → %s", label(before), before.State, a.State)
	}
	return a.State, err
}

// pairs prints a doc as sorted key=value pairs.
func pairs(d ledger.Doc) string {
	keys := slices.Sorted(maps.Keys(d))
	out := make([]string, len(keys))
	for i, k := range keys {
		out[i] = fmt.Sprintf("%s=%v", k, d[k])
	}
	return strings.Join(out, " ")
}

// label names an action for people: its step, the fan-out item, and the call.
func label(a ledger.Action) string {
	name := a.StepID
	if a.ItemKey != "" {
		name += "[" + a.ItemKey + "]"
	}
	return fmt.Sprintf("%s %s.%s", name, a.Adapter, a.Operation)
}

// start runs a fresh action: win the fence, then execute and verify.
func (e *Engine) start(ctx context.Context, worker string, ad Adapter, a ledger.Action) (ledger.Action, error) {
	p, err := ad.Prepare(ctx, a)
	if err != nil {
		return e.Store.Transition(ctx, a.ID, ledger.Intended, ledger.Failed, ledger.Patch{Worker: worker, Reason: "prepare: " + err.Error()})
	}
	next, err := e.Store.Transition(ctx, a.ID, ledger.Intended, ledger.Sent, ledger.Patch{Worker: worker, Lease: e.lease(), Reason: "executing"})
	if err != nil {
		return a, err
	}
	a = next
	e.crash(SentBeforeExecute, a)
	return e.execute(ctx, worker, ad, a, p)
}

// recover resumes an in-flight action a worker may have died holding.
func (e *Engine) recover(ctx context.Context, worker string, ad Adapter, a ledger.Action) (ledger.Action, error) {
	prevHolder := a.LeaseHolder
	next, err := e.Store.Claim(ctx, a.ID, a.State, worker, e.lease())
	if err != nil {
		return a, err
	}
	a = next
	if prevHolder != worker {
		e.event(ctx, a, worker, "claimed lease on %s (%s)", a.ID, a.State)
	}
	p, err := ad.Prepare(ctx, a)
	if err != nil {
		return e.Store.Transition(ctx, a.ID, a.State, ledger.Failed, ledger.Patch{Worker: worker, Reason: "prepare: " + err.Error()})
	}
	switch a.State {
	case ledger.Sent:
		return e.recoverSent(ctx, worker, ad, a, p)
	case ledger.Receipt:
		return e.verify(ctx, worker, ad, a, p)
	default:
		return e.reverify(ctx, worker, ad, a, p)
	}
}

// recoverSent never re-executes blindly: it asks the outside world first.
func (e *Engine) recoverSent(ctx context.Context, worker string, ad Adapter, a ledger.Action, p Payload) (ledger.Action, error) {
	found, err := ad.Lookup(WithDeadline(ctx, a.DeadlineAt), a.ID)
	if err != nil {
		e.event(ctx, a, worker, "lookup(%s) failed: %v; will retry", a.ID, err)
		return a, nil
	}
	if found.Landed {
		e.event(ctx, a, worker, "lookup(%s) → landed, skip execute", a.ID)
		next, err := e.Store.Transition(ctx, a.ID, ledger.Sent, ledger.Receipt, ledger.Patch{Worker: worker, Result: found.Receipt, Reason: "lookup: already landed, not re-executing"})
		if err != nil {
			return a, err
		}
		return e.verify(ctx, worker, ad, next, p)
	}
	next, err := e.Store.BeginAttempt(ctx, a.ID, worker, e.maxAttempts(), e.lease())
	if errors.Is(err, ledger.ErrExhausted) {
		return e.Store.Transition(ctx, a.ID, ledger.Sent, ledger.Failed, ledger.Patch{Worker: worker, Reason: fmt.Sprintf("gave up after %d execute attempts", e.maxAttempts())})
	}
	if err != nil {
		return a, err
	}
	a = next
	e.event(ctx, a, worker, "lookup(%s) → not landed, execute attempt %d", a.ID, a.Attempts)
	return e.execute(ctx, worker, ad, a, p)
}

func (e *Engine) execute(ctx context.Context, worker string, ad Adapter, a ledger.Action, p Payload) (ledger.Action, error) {
	r, err := ad.Execute(WithDeadline(ctx, a.DeadlineAt), a.ID, p)
	if err != nil {
		if IsPermanent(err) {
			return e.Store.Transition(ctx, a.ID, ledger.Sent, ledger.Failed, ledger.Patch{Worker: worker, Reason: "refused: " + err.Error()})
		}
		// It may or may not have landed. Stay in sent; the next claim looks it up.
		e.event(ctx, a, worker, "execute %s.%s failed: %v; will look up before retrying", a.Adapter, a.Operation, err)
		return a, nil
	}
	e.crash(SentBeforeReceipt, a)
	next, err := e.Store.Transition(ctx, a.ID, ledger.Sent, ledger.Receipt, ledger.Patch{Worker: worker, Result: r, Reason: "acknowledged"})
	if err != nil {
		return a, err
	}
	a = next
	e.crash(ReceiptBeforeVerify, a)
	return e.verify(ctx, worker, ad, a, p)
}

// verify checks a receipt. Only a verified verdict leads to verified.
func (e *Engine) verify(ctx context.Context, worker string, ad Adapter, a ledger.Action, p Payload) (ledger.Action, error) {
	v := e.check(ctx, ad, a, p)
	switch v.Outcome {
	case Verified:
		return e.markVerified(ctx, worker, ad, a, p, v)
	case Failed:
		return e.Store.Transition(ctx, a.ID, a.State, ledger.Failed, ledger.Patch{Worker: worker, Observed: v.Observed, Reason: "verify: effect not there"})
	}
	next, err := e.Store.Transition(ctx, a.ID, ledger.Receipt, ledger.Unknown, ledger.Patch{Worker: worker, Observed: v.Observed, Reason: "verify could not tell"})
	if err != nil {
		return a, err
	}
	return e.adapt(ctx, worker, ad, next, p, v.Observed)
}

// reverify re-checks an unknown action, giving up after MaxVerifies claims.
func (e *Engine) reverify(ctx context.Context, worker string, ad Adapter, a ledger.Action, p Payload) (ledger.Action, error) {
	v := e.check(ctx, ad, a, p)
	switch v.Outcome {
	case Verified:
		return e.markVerified(ctx, worker, ad, a, p, v)
	case Failed:
		return e.Store.Transition(ctx, a.ID, ledger.Unknown, ledger.Failed, ledger.Patch{Worker: worker, Observed: v.Observed, Reason: "verify: effect not there"})
	}
	if _, ok := e.Resolvers[a.OnUnknown]; ok && a.Adaptation == nil {
		return e.adapt(ctx, worker, ad, a, p, v.Observed)
	}
	if unknownClaims(a) >= e.maxVerifies() {
		return e.Store.Transition(ctx, a.ID, ledger.Unknown, ledger.Failed, ledger.Patch{Worker: worker, Observed: v.Observed, Reason: fmt.Sprintf("still unknown after %d checks", e.maxVerifies())})
	}
	return a, nil
}

// adapt asks the step's resolver for overrides once, then lets Verify decide.
func (e *Engine) adapt(ctx context.Context, worker string, ad Adapter, a ledger.Action, p Payload, observed ledger.Doc) (ledger.Action, error) {
	res, ok := e.Resolvers[a.OnUnknown]
	if !ok {
		return a, nil // nothing to propose; the reconciler re-checks after the lease
	}
	overrides, err := res.Propose(ctx, a, observed)
	if err != nil {
		return e.Store.Transition(ctx, a.ID, ledger.Unknown, ledger.Failed, ledger.Patch{Worker: worker, Reason: "no adaptation: " + err.Error()})
	}
	next, err := e.Store.Adapt(ctx, a.ID, worker, overrides)
	if err != nil {
		return a, err
	}
	a = next
	e.event(ctx, a, worker, "%s proposed %s; re-verifying", a.OnUnknown, pairs(overrides))
	v := e.check(ctx, ad, a, p)
	if v.Outcome == Verified {
		return e.markVerified(ctx, worker, ad, a, p, v)
	}
	return e.Store.Transition(ctx, a.ID, ledger.Unknown, ledger.Failed, ledger.Patch{Worker: worker, Observed: v.Observed, Reason: "adaptation did not verify"})
}

// check runs Verify with any recorded adaptation applied. A Verify error is unknown, never verified.
func (e *Engine) check(ctx context.Context, ad Adapter, a ledger.Action, p Payload) Verdict {
	v, err := ad.Verify(WithDeadline(ctx, a.DeadlineAt), a.ID, withOverrides(p, a.Adaptation))
	if err != nil {
		return Verdict{Outcome: Unknown, Observed: ledger.Doc{"error": err.Error()}}
	}
	if v.Outcome != Verified && v.Outcome != Failed {
		v.Outcome = Unknown
	}
	return v
}

func (e *Engine) markVerified(ctx context.Context, worker string, ad Adapter, a ledger.Action, p Payload, v Verdict) (ledger.Action, error) {
	patch := ledger.Patch{Worker: worker, Observed: v.Observed, Reason: "verified independently"}
	if pr, ok := ad.(Promoter); ok {
		patch.InTx = func(ctx context.Context) error { return pr.OnVerified(ctx, a, withOverrides(p, a.Adaptation)) }
	}
	return e.Store.Transition(ctx, a.ID, a.State, ledger.Verified, patch)
}

func withOverrides(p Payload, overrides ledger.Doc) Payload {
	if len(overrides) == 0 {
		return p
	}
	out := make(Payload, len(p)+len(overrides))
	for k, v := range p {
		out[k] = v
	}
	for k, v := range overrides {
		out[k] = v
	}
	return out
}

func unknownClaims(a ledger.Action) int {
	n := 0
	for _, m := range a.History {
		if m.From == ledger.Unknown && m.To == ledger.Unknown {
			n++
		}
	}
	return n
}
