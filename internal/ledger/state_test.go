package ledger

import "testing"

func TestCanMove(t *testing.T) {
	tests := []struct {
		from, to State
		want     bool
	}{
		{Intended, Sent, true},
		{Intended, Failed, true},
		{Intended, Receipt, false},
		{Intended, Verified, false},
		{Sent, Receipt, true},
		{Sent, Failed, true},
		{Sent, Verified, false},
		{Receipt, Verified, true},
		{Receipt, Unknown, true},
		{Unknown, Verified, true},
		{Unknown, Failed, true},
		{Unknown, Receipt, false},
		{Verified, Failed, false},
		{Failed, Sent, false},
	}
	for _, tt := range tests {
		if got := CanMove(tt.from, tt.to); got != tt.want {
			t.Errorf("CanMove(%s, %s) = %v, want %v", tt.from, tt.to, got, tt.want)
		}
	}
}

func TestTerminalStatesHaveNoEdges(t *testing.T) {
	for _, s := range []State{Intended, Sent, Receipt, Unknown, Verified, Failed} {
		if s.Terminal() != (len(stateToNext[s]) == 0) {
			t.Errorf("%s: Terminal() disagrees with the edge table", s)
		}
		if err := s.valid(); err != nil {
			t.Error(err)
		}
	}
	if State("done").valid() == nil {
		t.Error("unknown state accepted")
	}
}
