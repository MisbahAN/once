package sim

import (
	"context"
	"fmt"
	"slices"

	"github.com/MisbahAN/once/internal/engine"
	"github.com/MisbahAN/once/internal/ledger"
	"github.com/MisbahAN/once/internal/playbook"
	"github.com/MisbahAN/once/internal/world"
	"github.com/MisbahAN/once/playbooks"
)

// workload is what a run drives: adapters, playbooks, campaigns, chaos, and
// end-state checks that look at the outside world rather than the ledger.
type workload struct {
	name      string
	adapters  map[string]engine.Adapter
	playbooks map[string]*playbook.Playbook
	campaigns []ledger.Campaign
	isWrite   func(adapter, op string) bool
	// chaos may change the outside world mid-run (only while faults are on).
	chaos func(s *scheduler, mem *ledger.Memory)
	// checkDone checks the world once a campaign reports done.
	checkDone func(c ledger.Campaign) []string
	chaosRuns int
}

func kvWorkload(cfg Config) *workload {
	w := &workload{
		name:      "kv",
		adapters:  map[string]engine.Adapter{"kv": &kv{idToKey: map[string]string{}}},
		playbooks: map[string]*playbook.Playbook{"kv": mustPlaybook(kvPlaybook)},
		isWrite:   func(ad, op string) bool { return ad == "kv" && op == "write" },
		chaos:     func(*scheduler, *ledger.Memory) {},
		checkDone: func(ledger.Campaign) []string { return nil },
	}
	for i := range cfg.Campaigns {
		items := make([]any, cfg.Items)
		for j := range items {
			items[j] = fmt.Sprintf("repo%d", j)
		}
		w.campaigns = append(w.campaigns, ledger.Campaign{ID: fmt.Sprintf("c%d", i), Sandbox: "sim", Playbook: "kv", Trigger: ledger.Doc{"items": items}})
	}
	return w
}

// rotateWorkload runs the real rotate playbook against the simulated world, and
// may add a repo using the leaked key at any moment before rediscovery.
func rotateWorkload(s *scheduler) *workload {
	ctx := context.Background()
	worlds := world.NewMemory()
	if err := worlds.Put(ctx, "sim", world.Seed(s.Now()), s.Now()); err != nil {
		panic(err)
	}
	pbs, err := playbooks.Load()
	if err != nil {
		panic(err)
	}
	camp := ledger.Campaign{ID: "c0", Sandbox: "sim", Playbook: "rotate", Trigger: world.RotateTrigger()}
	var wl *workload
	wl = &workload{
		name:      "rotate",
		adapters:  world.Env{Store: worlds, Sandbox: "sim", Now: s.Now}.Adapters(),
		playbooks: pbs,
		campaigns: []ledger.Campaign{camp},
		isWrite:   world.IsWrite,
		chaos: func(s *scheduler, mem *ledger.Memory) {
			if !s.maybe(0.01) {
				return
			}
			if _, err := mem.Action(ctx, ledger.ActionID(camp.ID, "rediscover", "")); err == nil {
				return // too late: past rediscovery a new consumer is out of scope
			}
			wl.chaosRuns++
			_ = worlds.Update(ctx, "sim", func(w *world.World) error {
				s.trace.add(s.Now(), "chaos", "late consumer %s appears", w.AddLateConsumer(s.Now()))
				return nil
			})
		},
		checkDone: func(ledger.Campaign) []string {
			w, err := worlds.Load(ctx, "sim")
			if err != nil {
				return []string{err.Error()}
			}
			return rotatedProblems(w)
		},
	}
	return wl
}

// rotatedProblems checks a finished rotation in the world itself.
func rotatedProblems(w *world.World) []string {
	var v []string
	var active []*world.Key
	for _, u := range w.Users {
		if u.Name == world.LeakedUser {
			active = u.ActiveKeys()
		}
	}
	if len(active) != 1 || active[0].ID == world.LeakedKeyID {
		return []string{fmt.Sprintf("rotation done but %d active keys", len(active))}
	}
	if left := w.Consumers(world.SecretName, world.LeakedKeyID); len(left) > 0 {
		v = append(v, fmt.Sprintf("rotation done but %v still use the leaked key", left))
	}
	moved := w.Consumers(world.SecretName, active[0].ID)
	for _, r := range w.Repos {
		if slices.Contains(moved, r.Name) {
			continue
		}
		for _, sec := range r.Secrets {
			if sec.Name == world.SecretName {
				v = append(v, fmt.Sprintf("rotation done but %s holds neither key", r.Name))
			}
		}
	}
	if len(w.Mailbox) != 1 {
		v = append(v, fmt.Sprintf("rotation done but %d mails sent", len(w.Mailbox)))
	}
	return v
}
