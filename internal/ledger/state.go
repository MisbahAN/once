// Package ledger records every step of a recovery campaign as an action moving
// through a fenced state machine. It is the only place that writes action state.
package ledger

import "fmt"

// State is where an action is in its life.
type State string

// The action states. Verified and Failed are terminal.
const (
	Intended State = "intended" // planned, nothing sent
	Sent     State = "sent"     // a worker holds the lease and may have written to the outside world
	Receipt  State = "receipt"  // the outside world acknowledged the write
	Unknown  State = "unknown"  // the effect could not be confirmed either way
	Verified State = "verified" // an independent check proved the effect is real
	Failed   State = "failed"   // the effect did not happen and will not be retried
)

var stateToNext = map[State][]State{
	Intended: {Sent, Failed},
	Sent:     {Receipt, Failed},
	Receipt:  {Verified, Unknown, Failed},
	Unknown:  {Verified, Failed},
}

// CanMove reports whether from -> to is an edge of the state machine.
func CanMove(from, to State) bool {
	for _, s := range stateToNext[from] {
		if s == to {
			return true
		}
	}
	return false
}

// Terminal reports whether no transition leaves s.
func (s State) Terminal() bool { return s == Verified || s == Failed }

// InFlight reports whether a worker may have been interrupted holding s.
func (s State) InFlight() bool { return s == Sent || s == Receipt || s == Unknown }

func (s State) valid() error {
	switch s {
	case Intended, Sent, Receipt, Unknown, Verified, Failed:
		return nil
	}
	return fmt.Errorf("invalid state %q", s)
}
