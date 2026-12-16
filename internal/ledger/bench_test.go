package ledger

import (
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/MisbahAN/once/internal/mongotest"
)

// BenchmarkAction records one action and walks it to verified: an insert and three fenced transitions.
func BenchmarkAction(b *testing.B) {
	for _, bc := range []struct {
		name  string
		store func(b *testing.B, clock *fakeClock) Store
	}{
		{"memory", func(_ *testing.B, clock *fakeClock) Store { return NewMemory(clock.Now) }},
		{"mongo", func(b *testing.B, clock *fakeClock) Store {
			s := NewMongo(mongotest.DB(b), clock.Now)
			if err := s.EnsureIndexes(ctx); err != nil {
				b.Fatal(err)
			}
			return s
		}},
	} {
		b.Run(bc.name, func(b *testing.B) {
			s := bc.store(b, newFakeClock())
			if err := s.CreateCampaign(ctx, Campaign{ID: "c1", Sandbox: "sb", Status: Running}); err != nil {
				b.Fatal(err)
			}
			latencies := make([]time.Duration, 0, b.N)
			i := 0
			for b.Loop() {
				start := time.Now()
				item := strconv.Itoa(i)
				i++
				id := ActionID("c1", "s", item)
				if err := s.EnsureAction(ctx, Action{ID: id, CampaignID: "c1", StepID: "s", ItemKey: item, Adapter: "a", Operation: "o"}); err != nil {
					b.Fatal(err)
				}
				from := Intended
				for _, to := range []State{Sent, Receipt, Verified} {
					if _, err := s.Transition(ctx, id, from, to, Patch{Worker: "w", Lease: time.Minute}); err != nil {
						b.Fatal(err)
					}
					from = to
				}
				latencies = append(latencies, time.Since(start))
			}
			slices.Sort(latencies)
			b.ReportMetric(float64(latencies[len(latencies)/2].Microseconds()), "p50-µs")
			b.ReportMetric(float64(latencies[len(latencies)*99/100].Microseconds()), "p99-µs")
		})
	}
}
