package sim

import (
	"context"
	"flag"
	"fmt"
	"testing"
	"time"

	"github.com/MisbahAN/once/internal/engine"
)

var (
	seedFlag   = flag.Int64("seed", -1, "replay one seed")
	seedsFlag  = flag.Int("seeds", 300, "number of seeds to run")
	budgetFlag = flag.Duration("budget", 0, "stop starting new seeds after this long (0 = no limit)")
	firstFlag  = flag.Uint64("first", 1, "first seed of the range")
)

func TestSim(t *testing.T) {
	if *seedFlag >= 0 {
		res := Run(uint64(*seedFlag))
		report(t, res)
		t.Logf("seed %d: %d steps, %d crashes, %d writes, trace %x\n%s", res.Seed, res.Steps, res.Crashes, res.Writes, res.TraceHash, res.Trace)
		return
	}
	began := time.Now()
	var ran, crashes, done, halted, recovered int
	for seed := *firstFlag; seed < *firstFlag+uint64(*seedsFlag); seed++ {
		if *budgetFlag > 0 && time.Since(began) > *budgetFlag {
			break
		}
		res := Run(seed)
		ran++
		crashes += res.Crashes
		done += res.Done
		halted += res.Halted
		recovered += res.Recovered
		if !report(t, res) {
			return
		}
	}
	t.Logf("%d seeds, %d injected crashes, %d recoveries by lookup, %d campaigns verified, %d failed cleanly, 0 violations", ran, crashes, recovered, done, halted)
}

func report(t *testing.T, res Result) bool {
	t.Helper()
	if len(res.Violations) == 0 {
		return true
	}
	t.Errorf("seed %d broke an invariant (replay: go test ./internal/sim -run Sim -seed=%d)\nconfig %+v\n%v\ntrace tail:\n%s",
		res.Seed, res.Seed, res.Config, res.Violations, res.Trace)
	return false
}

func TestSimIsDeterministic(t *testing.T) {
	for seed := uint64(1); seed <= 20; seed++ {
		a, b := Run(seed), Run(seed)
		if a.TraceHash != b.TraceHash || a.Steps != b.Steps {
			t.Fatalf("seed %d diverged: %x/%d vs %x/%d", seed, a.TraceHash, a.Steps, b.TraceHash, b.Steps)
		}
	}
}

// blindLookup forgets every write: the engine then re-executes after a crash, as a naive retry would.
type blindLookup struct{ engine.Adapter }

func (blindLookup) Lookup(context.Context, string) (engine.Found, error) { return engine.Found{}, nil }

func TestCheckerCatchesDuplicates(t *testing.T) {
	for seed := uint64(1); seed <= 200; seed++ {
		tr := &trace{start: start}
		s := newScheduler(seed, start, tr)
		cfg := configFor(s)
		cfg.Faults.CrashAtPoint = 0.5
		res := run(seed, s, tr, cfg, func(a engine.Adapter) engine.Adapter { return blindLookup{a} })
		for _, v := range res.Violations {
			if len(v) > 9 && v[:9] == "duplicate" {
				return
			}
		}
	}
	t.Fatal("200 seeds with a blind Lookup and no duplicate caught: the checker is vacuous")
}

func ExampleRun() {
	res := Run(7)
	fmt.Println(len(res.Violations))
	// Output: 0
}
