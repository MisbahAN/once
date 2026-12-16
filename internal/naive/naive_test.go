package naive

import (
	"context"
	"testing"
	"time"

	"github.com/MisbahAN/once/internal/world"
)

func env(t *testing.T) world.Env {
	t.Helper()
	now := time.Date(2026, 3, 1, 9, 0, 0, 0, time.UTC)
	w := world.Seed(now)
	store := world.NewMemory()
	if err := store.Put(context.Background(), "sb", w, now.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	return world.Env{Store: store, Sandbox: "sb", Now: func() time.Time { return now }}
}

func TestNaive(t *testing.T) {
	for name, c := range map[string]struct {
		chaos     Chaos
		problems  int
		wantError bool
	}{
		"clean run works":            {},
		"killed after the new key":   {chaos: Chaos{KillAfterWrites: 1}, problems: 1, wantError: true}, // the restart hits the two-key limit
		"killed after the mail":      {chaos: Chaos{KillAfterWrites: 6}, problems: 1},                  // a second key is orphaned, then a second mail
		"late repo keeps leaked key": {chaos: Chaos{LateRepo: true}, problems: 1},
	} {
		t.Run(name, func(t *testing.T) {
			res, err := Rotate(context.Background(), env(t), world.RotateTrigger(), c.chaos)
			if err != nil {
				t.Fatal(err)
			}
			if len(res.Problems) != c.problems || (res.Error != "") != c.wantError {
				t.Fatalf("result %+v", res)
			}
		})
	}
}
