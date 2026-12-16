package engine

import (
	"errors"
	"fmt"
	"testing"

	"github.com/MisbahAN/once/internal/ledger"
	"github.com/MisbahAN/once/internal/playbook"
)

const testPlaybook = `
name: p
steps:
  - id: discover
    adapter: fake
    operation: find
  - id: update
    adapter: fake
    operation: update
    dependsOn: [discover]
    fanOut: { from: campaign.trigger.repos, as: repo }
    inputs: { repo: "${repo}", ref: "${discover.result.ref}" }
  - id: none
    adapter: fake
    operation: update
    dependsOn: [discover]
    fanOut: { from: campaign.trigger.empty, as: repo }
  - id: finish
    adapter: fake
    operation: close
    dependsOn: [update, none]
`

func newRun(t *testing.T, trigger ledger.Doc) *harness {
	t.Helper()
	h := newHarness()
	pb, err := playbook.Parse([]byte(testPlaybook))
	if err != nil {
		t.Fatal(err)
	}
	h.e.Playbooks = map[string]*playbook.Playbook{"p": pb}
	_ = h.store.CreateCampaign(ctx, ledger.Campaign{ID: "run", Playbook: "p", Trigger: trigger})
	return h
}

func TestAdvanceRunsDAGWithFanOut(t *testing.T) {
	h := newRun(t, ledger.Doc{"repos": []any{"api", "web", map[string]any{"name": "ops"}}, "empty": []any{}})
	p, err := h.e.Advance(ctx, "w1", "run", 100)
	if err != nil || p.Status != ledger.Done {
		t.Fatalf("progress %+v err %v", p, err)
	}
	acts, _ := h.store.Actions(ctx, "run")
	stepToCount := map[string]int{}
	for _, a := range acts {
		stepToCount[a.StepID]++
		if a.State != ledger.Verified {
			t.Errorf("%s/%s is %s", a.StepID, a.ItemKey, a.State)
		}
		if a.StepID == "update" && a.Inputs["ref"] != "r-"+ledger.ActionID("run", "discover", "") {
			t.Errorf("ref not resolved from discover's result: %v", a.Inputs)
		}
	}
	if fmt.Sprint(stepToCount) != "map[discover:1 finish:1 update:3]" {
		t.Fatalf("actions per step = %v", stepToCount)
	}
	if p, _ := h.e.Advance(ctx, "w2", "run", 100); p.Status != ledger.Done || p.Driven != 0 {
		t.Fatalf("advance after done: %+v", p)
	}
}

func TestAdvanceRespectsBudgetAndDependencies(t *testing.T) {
	h := newRun(t, ledger.Doc{"repos": []any{"api"}, "empty": []any{}})
	p, _ := h.e.Advance(ctx, "w1", "run", 1)
	acts, _ := h.store.Actions(ctx, "run")
	if p.Driven != 1 || p.Status != ledger.Running || len(acts) != 2 || acts[1].State != ledger.Intended {
		t.Fatalf("progress %+v, actions %+v; the budget must stop driving", p, acts)
	}
}

func TestAdvanceHaltsOnFailure(t *testing.T) {
	h := newRun(t, ledger.Doc{"repos": "not-a-list", "empty": []any{}})
	p, err := h.e.Advance(ctx, "w1", "run", 100)
	if err != nil || p.Status != ledger.Halted {
		t.Fatalf("progress %+v err %v", p, err)
	}
	c, _ := h.store.Campaign(ctx, "run")
	if c.Status != ledger.Halted {
		t.Fatalf("campaign %s", c.Status)
	}
	if _, err := h.e.Advance(ctx, "w1", "missing", 1); !errors.Is(err, ledger.ErrNotFound) {
		t.Fatalf("got %v", err)
	}
}
