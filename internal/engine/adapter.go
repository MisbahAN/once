// Package engine drives actions through the ledger's state machine. The runner,
// the reconciler and every worker share one code path, so a fresh run and a
// crash recovery cannot diverge.
package engine

import (
	"context"
	"errors"
	"time"

	"github.com/MisbahAN/once/internal/ledger"
)

// Payload is what an action sends: its resolved inputs, rebuilt by Prepare after a crash.
type Payload = ledger.Doc

// Receipt is what the outside world returned for a write.
type Receipt = ledger.Doc

// Found is the answer to "did this action's write already land?".
type Found struct {
	Landed  bool
	Receipt Receipt
}

// Outcome is an independent check's conclusion.
type Outcome string

// Verify outcomes.
const (
	Verified Outcome = "verified"
	Unknown  Outcome = "unknown"
	Failed   Outcome = "failed"
)

// Verdict is Verify's result plus what it saw, for the proof view and for adaptation.
type Verdict struct {
	Outcome  Outcome
	Observed ledger.Doc
}

// Adapter is the contract every external system implements.
type Adapter interface {
	Name() string
	// Prepare builds the payload from the action. It must be pure: it is re-run after a crash.
	Prepare(ctx context.Context, a ledger.Action) (Payload, error)
	// Execute performs the write, stamping actionID on it so Lookup can find it.
	Execute(ctx context.Context, actionID string, p Payload) (Receipt, error)
	// Lookup asks the outside world whether a write stamped with actionID already landed.
	Lookup(ctx context.Context, actionID string) (Found, error)
	// Verify independently checks that the effect is real.
	Verify(ctx context.Context, actionID string, p Payload) (Verdict, error)
}

// Promoter is an optional Adapter hook that commits its own write in the same
// transaction that marks the action verified.
type Promoter interface {
	OnVerified(ctx context.Context, a ledger.Action, p Payload) error
}

// Resolver proposes verify overrides when Verify returns unknown. It never touches
// the ledger: the engine records the proposal and only Verify can confirm it.
type Resolver interface {
	Propose(ctx context.Context, a ledger.Action, observed ledger.Doc) (ledger.Doc, error)
}

// permanent marks an error that proves the write did not land and never will.
type permanent struct{ err error }

func (p permanent) Error() string { return p.err.Error() }
func (p permanent) Unwrap() error { return p.err }

// Permanent wraps err to say the write was refused outright; the action fails
// instead of being looked up and retried.
func Permanent(err error) error { return permanent{err} }

// IsPermanent reports whether err was wrapped by Permanent.
func IsPermanent(err error) bool {
	var p permanent
	return errors.As(err, &p)
}

type deadlineKey struct{}

// Deadline returns the lease deadline of the action being driven. An adapter
// must not let a write land after it: past the deadline another worker may
// already have looked up and retried.
func Deadline(ctx context.Context) (time.Time, bool) {
	t, ok := ctx.Value(deadlineKey{}).(time.Time)
	return t, ok
}

// WithDeadline returns ctx carrying a lease deadline for adapters to honor.
func WithDeadline(ctx context.Context, t time.Time) context.Context {
	return context.WithValue(ctx, deadlineKey{}, t)
}
