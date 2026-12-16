package model_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/MisbahAN/once/internal/engine"
	"github.com/MisbahAN/once/internal/ledger"
	"github.com/MisbahAN/once/internal/model"
	"github.com/MisbahAN/once/internal/recall"
	"github.com/MisbahAN/once/internal/world"
	"github.com/MisbahAN/once/playbooks"
)

type canned map[string]any

func (c canned) Complete(context.Context, model.Request) (model.Response, error) {
	return model.Response{Output: ledger.Doc(c), Source: model.Recorded, Model: "m"}, nil
}

var run = ledger.Doc{"id": "run-3", "head": "recovery/act_1", "completed": true, "conclusion": "success"}

func TestMappingChecksTheProposal(t *testing.T) {
	ctx := context.Background()
	observed := ledger.Doc{"missingField": "status", "run": run}
	got, err := model.Mapping{Client: canned{"field": "conclusion"}}.Propose(ctx, ledger.Action{}, observed)
	if err != nil || got["statusField"] != "conclusion" || got["proposedBy"] != "m (recorded)" {
		t.Fatalf("proposal %v %v", got, err)
	}
	for name, c := range map[string]struct {
		client   model.Client
		observed ledger.Doc
	}{
		"invented field":   {canned{"field": "outcome"}, observed},
		"non-result field": {canned{"field": "completed"}, observed},
		"same field":       {canned{"field": "status"}, ledger.Doc{"missingField": "status", "run": ledger.Doc{"status": "x"}}},
		"nothing missing":  {canned{"field": "conclusion"}, ledger.Doc{"run": run}},
	} {
		if _, err := (model.Mapping{Client: c.client}).Propose(ctx, ledger.Action{}, c.observed); err == nil {
			t.Errorf("%s: want error", name)
		}
	}
	empty, _ := model.NewReplay([]byte("[]"))
	if _, err := (model.Mapping{Client: empty}).Propose(ctx, ledger.Action{}, observed); !errors.Is(err, model.ErrNoRecording) {
		t.Errorf("replay miss: %v", err)
	}
}

func TestMappingRequestIsStableAcrossRuns(t *testing.T) {
	other := ledger.Doc{"id": "run-9", "head": "recovery/act_ffff", "completed": true, "conclusion": "success"}
	if model.Key(model.MappingRequest("status", run)) != model.Key(model.MappingRequest("status", other)) {
		t.Fatal("same situation, different key: replays would miss")
	}
}

// The shipped recording must carry the fix playbook through a renamed CI field.
func TestFixSurvivesRenamedFieldOnShippedRecording(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 3, 1, 9, 0, 0, 0, time.UTC)
	clock := func() time.Time { return now }
	w := world.Seed(now)
	w.RenameCIField("conclusion")
	worlds := world.NewMemory()
	if err := worlds.Put(ctx, "sb", w, now.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	idx := recall.NewMemory()
	if err := recall.Seed(ctx, idx, recall.Hashed{}, now); err != nil {
		t.Fatal(err)
	}
	pbs, err := playbooks.Load()
	if err != nil {
		t.Fatal(err)
	}
	replay, err := model.Shipped()
	if err != nil {
		t.Fatal(err)
	}
	adapters := world.Env{Store: worlds, Sandbox: "sb", Now: clock}.Adapters()
	adapters["recall"] = recall.Adapter{Index: idx, Embedder: recall.Hashed{}, Now: clock}
	e := &engine.Engine{
		Store: ledger.NewMemory(clock), Adapters: adapters, Playbooks: pbs, Now: clock, Lease: time.Second,
		Resolvers: map[string]engine.Resolver{"model_mapping": model.Mapping{Client: replay}},
	}
	if err := e.Store.CreateCampaign(ctx, ledger.Campaign{ID: "c7", Sandbox: "sb", Playbook: "fix", Trigger: world.FixTrigger()}); err != nil {
		t.Fatal(err)
	}
	var status ledger.CampaignStatus
	for range 30 {
		if _, err := e.Reconcile(ctx, "w", 10); err != nil {
			t.Fatal(err)
		}
		p, err := e.Advance(ctx, "w", "c7", 10)
		if err != nil {
			t.Fatal(err)
		}
		if status = p.Status; status != ledger.Running {
			break
		}
		now = now.Add(time.Second)
	}
	if status != ledger.Done {
		t.Fatalf("status %s", status)
	}
	acts, _ := e.Store.Actions(ctx, "c7")
	for _, a := range acts {
		if a.StepID == "check_ci" && (a.Adaptation["statusField"] != "conclusion" || !strings.Contains(a.Adaptation["proposedBy"].(string), "recorded")) {
			t.Fatalf("check_ci adaptation %v", a.Adaptation)
		}
	}
	after, _ := worlds.Load(ctx, "sb")
	if len(after.PRs) != 1 || !after.PRs[0].Merged {
		t.Fatal("PR not merged exactly once")
	}
}
