package demo

import (
	"testing"

	"github.com/MisbahAN/once/internal/ledger"
	"github.com/MisbahAN/once/internal/model"
)

// Every story must finish on the shipped recordings alone, with every claim checked and supported.
func TestStoriesReplayFromShippedRecordings(t *testing.T) {
	replay, err := model.Shipped()
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range Stories {
		t.Run(s.Name, func(t *testing.T) {
			res, err := Run(t.Context(), replay, s)
			if err != nil {
				t.Fatal(err)
			}
			r := res.Retro
			if r.Status != ledger.Done || r.Source != model.Recorded || len(r.Claims) == 0 {
				t.Fatalf("retro %+v; run `make record` if a prompt changed", r)
			}
			for _, c := range r.Claims {
				if !c.Supported {
					t.Errorf("unsupported claim %q: %s", c.Text, c.Problem)
				}
			}
		})
	}
}
