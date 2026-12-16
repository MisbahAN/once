package sim

import (
	"context"
	"fmt"
	"time"

	"github.com/MisbahAN/once/internal/engine"
	"github.com/MisbahAN/once/internal/ledger"
	"github.com/MisbahAN/once/internal/playbook"
)

// Config shapes one run. Seeded runs derive it from the seed.
type Config struct {
	Workers    int
	Campaigns  int
	Items      int // fan-out width per campaign
	Lease      time.Duration
	FaultSteps int // steps with faults on; after that the system must settle
	MaxSteps   int
	Faults     Faults
}

// Result is what a run did and every invariant it broke.
type Result struct {
	Seed       uint64
	Config     Config
	Steps      int
	Crashes    int
	Writes     int
	Done       int // campaigns that finished fully verified
	Halted     int // campaigns that failed cleanly (e.g. attempts exhausted)
	Recovered  int // actions resumed by lookup after their writer died or erred
	Violations []string
	TraceHash  uint64
	Trace      string
}

// configFor draws a run's shape from its seed, so a seed alone reproduces it.
func configFor(s *scheduler) Config {
	scale := s.rng.Float64()
	return Config{
		Workers:    1 + s.rng.IntN(4),
		Campaigns:  1 + s.rng.IntN(3),
		Items:      s.rng.IntN(4),
		Lease:      time.Second,
		FaultSteps: 200 + s.rng.IntN(600),
		MaxSteps:   20000,
		Faults: Faults{
			CrashAtYield:  0.02 * scale,
			CrashAtPoint:  0.3 * scale,
			ExecFail:      0.1 * scale,
			ExecAmbiguous: 0.15 * scale,
			CallErr:       0.1 * scale,
			Slow:          0.05 * scale,
			Redeliver:     0.2 * scale,
		},
	}
}

var start = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

// Run simulates one seed end to end.
func Run(seed uint64) Result {
	tr := &trace{start: start}
	s := newScheduler(seed, start, tr)
	cfg := configFor(s)
	return run(seed, s, tr, cfg, nil)
}

// lookupOverride lets a test break Lookup to prove the checker catches duplicates.
type lookupOverride func(engine.Adapter) engine.Adapter

func run(seed uint64, s *scheduler, tr *trace, cfg Config, breakLookup lookupOverride) Result {
	ctx := context.Background()
	res := Result{Seed: seed, Config: cfg}
	faults := cfg.Faults
	mem := ledger.NewMemory(s.Now)
	var effects []effect
	var inner engine.Adapter = &kv{idToKey: map[string]string{}}
	if breakLookup != nil {
		inner = breakLookup(inner)
	}
	e := &engine.Engine{
		Store:     store{Store: mem, s: s},
		Adapters:  map[string]engine.Adapter{"kv": adapter{Adapter: inner, s: s, ledger: mem, faults: &faults, lease: cfg.Lease, effects: &effects, isWrite: func(op string) bool { return op == "write" }}},
		Playbooks: map[string]*playbook.Playbook{"kv": mustPlaybook(kvPlaybook)},
		Now:       s.Now,
		Lease:     cfg.Lease,
		Crash: func(p engine.Point, ad, op string) {
			if s.maybe(faults.CrashAtPoint) {
				panic(engine.Crash{Point: p, Adapter: ad, Operation: op})
			}
			s.yield()
		},
	}
	var ids []string
	for i := range cfg.Campaigns {
		items := make([]any, cfg.Items)
		for j := range items {
			items[j] = fmt.Sprintf("repo%d", j)
		}
		id := fmt.Sprintf("c%d", i)
		ids = append(ids, id)
		if err := mem.CreateCampaign(ctx, ledger.Campaign{ID: id, Sandbox: "sim", Playbook: "kv", Trigger: ledger.Doc{"items": items}}); err != nil {
			panic(err)
		}
	}

	settled := func() bool {
		for _, id := range ids {
			if c, _ := mem.Campaign(ctx, id); c.Status == ledger.Running {
				return false
			}
		}
		return true
	}
	gen := 0
	var workers []*worker
	spawn := func() {
		gen++
		id := fmt.Sprintf("w%d", gen)
		workers = append(workers, s.spawn(id, func(w *worker) { workerLoop(ctx, s, e, mem, w, ids, &faults, settled) }))
	}
	for range cfg.Workers {
		spawn()
	}
	defer func() { // release parked goroutines
		for _, w := range workers {
			if !w.exited {
				s.step(w, true)
			}
		}
	}()

	checker := newChecker(mem, cfg.Lease)
	for res.Steps = 0; res.Steps < cfg.MaxSteps; res.Steps++ {
		if res.Steps == cfg.FaultSteps {
			faults = Faults{}
			tr.add(s.Now(), "sim", "faults off; system must settle")
		}
		live := workers[:0]
		for _, w := range workers {
			if !w.exited {
				live = append(live, w)
			}
		}
		workers = live
		if len(workers) == 0 {
			if settled() {
				break
			}
			spawn()
			continue
		}
		w := pick(s, workers)
		if w == nil { // everyone idle: let time pass so leases expire
			s.advance(cfg.Lease / 2)
			for _, w := range workers {
				w.idle = false
			}
			continue
		}
		s.step(w, s.maybe(faults.CrashAtYield))
		if w.crashed {
			res.Crashes++
			if len(workers) < cfg.Workers+1 {
				s.advance(s.jitter(cfg.Lease))
				spawn()
			}
		}
		s.advance(s.jitter(50 * time.Millisecond))
		if v := checker.check(effects); len(v) > 0 {
			res.Violations = v
			break
		}
	}
	if len(res.Violations) == 0 {
		res.Violations = checker.final(ids, effects)
	}
	res.Writes = len(effects)
	for _, id := range ids {
		c, _ := mem.Campaign(ctx, id)
		switch c.Status {
		case ledger.Done:
			res.Done++
		case ledger.Halted:
			res.Halted++
		}
		acts, _ := mem.Actions(ctx, id)
		for _, a := range acts {
			for _, m := range a.History {
				if m.From == ledger.Sent && m.To == ledger.Receipt && m.Reason != "acknowledged" {
					res.Recovered++
				}
			}
		}
	}
	res.TraceHash = tr.hash()
	res.Trace = tr.tail(60)
	return res
}

// pick chooses a runnable worker at random, or nil if all are idle.
func pick(s *scheduler, workers []*worker) *worker {
	var ready []*worker
	for _, w := range workers {
		if !w.idle {
			ready = append(ready, w)
		}
	}
	if len(ready) == 0 {
		return nil
	}
	return ready[s.rng.IntN(len(ready))]
}

// workerLoop is one disposable worker: reconcile due actions, advance campaigns, repeat.
func workerLoop(ctx context.Context, s *scheduler, e *engine.Engine, mem *ledger.Memory, w *worker, ids []string, faults *Faults, settled func() bool) {
	for !settled() {
		did := 0
		n, err := e.Reconcile(ctx, w.id, 5)
		if err != nil {
			panic(fmt.Sprintf("%s reconcile: %v", w.id, err))
		}
		did += n
		for _, id := range ids {
			p, err := e.Advance(ctx, w.id, id, 3)
			if err != nil {
				panic(fmt.Sprintf("%s advance %s: %v", w.id, id, err))
			}
			did += p.Driven
		}
		if s.maybe(faults.Redeliver) {
			acts, _ := mem.Actions(ctx, ids[s.rng.IntN(len(ids))])
			if len(acts) > 0 {
				a := acts[s.rng.IntN(len(acts))]
				s.trace.add(s.Now(), w.id, "redelivered %s", a.ID)
				if _, err := e.Drive(ctx, w.id, a.ID); err != nil {
					panic(fmt.Sprintf("%s redeliver: %v", w.id, err))
				}
			}
		}
		if did == 0 {
			s.sleep()
		}
	}
}
