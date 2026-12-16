// Package sim is a deterministic simulator: a seeded scheduler runs the real
// engine against simulated storage and external systems on virtual time,
// injecting crashes, lease expiries, duplicate deliveries, slow and failing
// calls, and concurrent workers, and checks invariants after every step.
package sim

import (
	"fmt"
	"math/rand/v2"
	"time"
)

// errCrash is the panic a scheduler uses to kill a worker at a yield point.
type errCrash struct{}

// worker is one simulated process. Only the scheduler or the worker holding
// the turn runs at any moment, so the whole run is a pure function of the seed.
type worker struct {
	id      string
	resume  chan bool // true: keep going; false: die here
	parked  bool      // waiting for the scheduler
	idle    bool      // parked with nothing to do
	exited  bool
	crashed bool
}

type scheduler struct {
	rng     *rand.Rand
	now     time.Time
	current *worker
	back    chan struct{} // a worker hands the turn back
	trace   *trace
}

func newScheduler(seed uint64, start time.Time, tr *trace) *scheduler {
	return &scheduler{rng: rand.New(rand.NewPCG(seed, seed^0x9e3779b97f4a7c15)), now: start, back: make(chan struct{}), trace: tr}
}

// Now is the virtual clock.
func (s *scheduler) Now() time.Time { return s.now }

func (s *scheduler) advance(d time.Duration) { s.now = s.now.Add(d) }

// spawn starts fn as a new worker parked at its first instruction.
func (s *scheduler) spawn(id string, fn func(w *worker)) *worker {
	w := &worker{id: id, resume: make(chan bool), parked: true}
	go func() {
		defer func() {
			if r := recover(); r != nil {
				if _, ok := r.(errCrash); !ok && !isEngineCrash(r) {
					panic(r)
				}
				w.crashed = true
				s.trace.add(s.now, w.id, "exited 137 (%v)", crashText(r))
			}
			w.exited = true
			s.back <- struct{}{}
		}()
		if !<-w.resume {
			panic(errCrash{})
		}
		fn(w)
	}()
	return w
}

// yield parks the running worker and hands the turn back. The scheduler may kill it here.
func (s *scheduler) yield() { s.park(false) }

// sleep parks the running worker as idle: it has nothing to do until time moves on.
func (s *scheduler) sleep() { s.park(true) }

func (s *scheduler) park(idle bool) {
	w := s.current
	w.parked, w.idle = true, idle
	s.back <- struct{}{}
	if !<-w.resume {
		panic(errCrash{})
	}
}

// step gives the turn to w until it parks or exits.
func (s *scheduler) step(w *worker, kill bool) {
	s.current, w.parked, w.idle = w, false, false
	w.resume <- !kill
	<-s.back
	s.current = nil
}

// maybe returns true with probability p.
func (s *scheduler) maybe(p float64) bool { return p > 0 && s.rng.Float64() < p }

// jitter returns a random duration in [0, max).
func (s *scheduler) jitter(maxDur time.Duration) time.Duration {
	if maxDur <= 0 {
		return 0
	}
	return time.Duration(s.rng.Int64N(int64(maxDur)))
}

func crashText(r any) string {
	if c, ok := r.(fmt.Stringer); ok {
		return c.String()
	}
	return "killed at a yield"
}
