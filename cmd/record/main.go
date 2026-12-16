// Command record runs the demo scenarios against a signed-in `claude` CLI and
// saves every model answer, so the site replays them without spending anything.
package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"os"
	"time"

	"github.com/MisbahAN/once/internal/engine"
	"github.com/MisbahAN/once/internal/ledger"
	"github.com/MisbahAN/once/internal/model"
	"github.com/MisbahAN/once/internal/recall"
	"github.com/MisbahAN/once/internal/world"
	"github.com/MisbahAN/once/playbooks"
)

func main() {
	out := flag.String("out", "internal/model/recordings.json", "recordings file to update")
	flag.Parse()
	ctx := context.Background()
	replay, err := model.Shipped()
	if err != nil {
		log.Fatal(err)
	}
	rec := model.Recorder{Client: model.CLI{}, Replay: replay, Now: func() time.Time { return time.Now().UTC() }}
	if err := fixWithRenamedField(ctx, rec); err != nil {
		log.Fatal(err)
	}
	data, err := replay.MarshalJSON()
	if err != nil {
		log.Fatal(err)
	}
	if err := os.WriteFile(*out, append(data, '\n'), 0o644); err != nil {
		log.Fatal(err)
	}
	fmt.Println("wrote", *out)
}

// fixWithRenamedField is the demo's "Rename field" chaos: CI reports conclusion, not status.
func fixWithRenamedField(ctx context.Context, client model.Client) error {
	now := time.Date(2026, 3, 1, 9, 0, 0, 0, time.UTC)
	clock := func() time.Time { return now }
	w := world.Seed(now)
	w.RenameCIField("conclusion")
	worlds := world.NewMemory()
	if err := worlds.Put(ctx, "sb", w, now.Add(time.Hour)); err != nil {
		return err
	}
	idx := recall.NewMemory()
	if err := recall.Seed(ctx, idx, recall.Hashed{}, now); err != nil {
		return err
	}
	pbs, err := playbooks.Load()
	if err != nil {
		return err
	}
	adapters := world.Env{Store: worlds, Sandbox: "sb", Now: clock}.Adapters()
	adapters["recall"] = recall.Adapter{Index: idx, Embedder: recall.Hashed{}, Now: clock}
	e := &engine.Engine{
		Store: ledger.NewMemory(clock), Adapters: adapters, Playbooks: pbs, Now: clock, Lease: time.Second,
		Resolvers: map[string]engine.Resolver{"model_mapping": model.Mapping{Client: client}},
	}
	if err := e.Store.CreateCampaign(ctx, ledger.Campaign{ID: "c1", Sandbox: "sb", Playbook: "fix", Trigger: world.FixTrigger()}); err != nil {
		return err
	}
	for i := range 30 {
		if _, err := e.Reconcile(ctx, "recorder", 10); err != nil {
			return err
		}
		p, err := e.Advance(ctx, "recorder", "c1", 10)
		if err != nil {
			return err
		}
		if p.Status == ledger.Done {
			fmt.Println("fix campaign done after", i+1, "ticks")
			return nil
		}
		if p.Status != ledger.Running {
			return fmt.Errorf("fix campaign ended %s", p.Status)
		}
		now = now.Add(time.Second)
	}
	return fmt.Errorf("fix campaign did not finish")
}
