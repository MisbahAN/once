// Package demo runs the site's scenarios end to end on a virtual clock.
package demo

import (
	"context"
	"fmt"
	"time"

	"github.com/MisbahAN/once/internal/engine"
	"github.com/MisbahAN/once/internal/ledger"
	"github.com/MisbahAN/once/internal/model"
	"github.com/MisbahAN/once/internal/recall"
	"github.com/MisbahAN/once/internal/retro"
	"github.com/MisbahAN/once/internal/world"
	"github.com/MisbahAN/once/playbooks"
)

// Scenario is one demo run whose model answers the site needs.
type Scenario struct {
	Name     string
	Playbook string
	Trigger  ledger.Doc
	Chaos    func(w *world.World)
}

// Scenarios are the runs the site replays model answers for.
var Scenarios = []Scenario{
	{"rotate", "rotate", world.RotateTrigger(), nil},
	{"fix with renamed CI field", "fix", world.FixTrigger(), func(w *world.World) { w.RenameCIField("conclusion") }},
}

// Run plays s to the end with one worker and returns its retro.
func Run(ctx context.Context, client model.Client, s Scenario) (retro.Retro, error) {
	now := time.Date(2026, 3, 1, 9, 0, 0, 0, time.UTC)
	clock := func() time.Time { return now }
	w := world.Seed(now)
	if s.Chaos != nil {
		s.Chaos(w)
	}
	worlds := world.NewMemory()
	if err := worlds.Put(ctx, "sb", w, now.Add(time.Hour)); err != nil {
		return retro.Retro{}, err
	}
	idx := recall.NewMemory()
	if err := recall.Seed(ctx, idx, recall.Hashed{}, now); err != nil {
		return retro.Retro{}, err
	}
	pbs, err := playbooks.Load()
	if err != nil {
		return retro.Retro{}, err
	}
	adapters := world.Env{Store: worlds, Sandbox: "sb", Now: clock}.Adapters()
	adapters["recall"] = recall.Adapter{Index: idx, Embedder: recall.Hashed{}, Now: clock}
	e := &engine.Engine{
		Store: ledger.NewMemory(clock), Adapters: adapters, Playbooks: pbs, Now: clock, Lease: time.Second,
		Resolvers: map[string]engine.Resolver{"model_mapping": model.Mapping{Client: client}},
	}
	const id = "camp_demo"
	if err := e.Store.CreateCampaign(ctx, ledger.Campaign{ID: id, Sandbox: "sb", Playbook: s.Playbook, Trigger: s.Trigger}); err != nil {
		return retro.Retro{}, err
	}
	for range 30 {
		if _, err := e.Reconcile(ctx, "worker-1", 10); err != nil {
			return retro.Retro{}, err
		}
		p, err := e.Advance(ctx, "worker-1", id, 10)
		if err != nil {
			return retro.Retro{}, err
		}
		if p.Status != ledger.Running {
			return retro.Write(ctx, e.Store, client, id)
		}
		now = now.Add(time.Second)
	}
	return retro.Retro{}, fmt.Errorf("%s did not finish", s.Name)
}
