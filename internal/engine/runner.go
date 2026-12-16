package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"github.com/MisbahAN/once/internal/ledger"
	"github.com/MisbahAN/once/internal/playbook"
)

// Progress summarizes one Advance call.
type Progress struct {
	Status ledger.CampaignStatus
	Driven int
}

// Advance materializes every step whose dependencies are verified, drives up to
// budget actions, and finishes the campaign once every step is verified or one failed.
func (e *Engine) Advance(ctx context.Context, worker, campaignID string, budget int) (Progress, error) {
	c, err := e.Store.Campaign(ctx, campaignID)
	if err != nil {
		return Progress{}, err
	}
	if c.Status != ledger.Running {
		return Progress{Status: c.Status}, nil
	}
	pb, ok := e.Playbooks[c.Playbook]
	if !ok {
		return Progress{}, fmt.Errorf("campaign %s: no playbook %q", c.ID, c.Playbook)
	}
	actions, err := e.Store.Actions(ctx, c.ID)
	if err != nil {
		return Progress{}, err
	}
	stepToActions := map[string][]ledger.Action{}
	for _, a := range actions {
		stepToActions[a.StepID] = append(stepToActions[a.StepID], a)
	}
	roots := map[string]any{"campaign": map[string]any{"id": c.ID, "trigger": c.Trigger}}
	stepDone := map[string]bool{}
	progress := Progress{Status: ledger.Running}

	for _, id := range pb.Order() {
		step := pb.Step(id)
		if !allDone(step.DependsOn, stepDone) {
			continue
		}
		if err := e.materialize(ctx, c, step, roots, stepToActions); err != nil {
			return progress, err
		}
		acts := stepToActions[id]
		done := true
		for _, a := range acts {
			state := a.State
			if !state.Terminal() && progress.Driven < budget {
				progress.Driven++
				if state, err = e.Drive(ctx, worker, a.ID); err != nil {
					return progress, err
				}
			}
			if state == ledger.Failed {
				return e.finish(ctx, c.ID, ledger.Halted, progress)
			}
			done = done && state == ledger.Verified
		}
		if !done {
			continue
		}
		stepDone[id] = true
		if step.FanOut == nil {
			a, err := e.Store.Action(ctx, acts[0].ID)
			if err != nil {
				return progress, err
			}
			roots[id] = map[string]any{"result": a.Result}
		}
	}
	if len(stepDone) == len(pb.Steps) {
		return e.finish(ctx, c.ID, ledger.Done, progress)
	}
	return progress, nil
}

func (e *Engine) finish(ctx context.Context, campaignID string, status ledger.CampaignStatus, p Progress) (Progress, error) {
	err := e.Store.FinishCampaign(ctx, campaignID, status)
	if errors.Is(err, ledger.ErrFenceLost) {
		c, getErr := e.Store.Campaign(ctx, campaignID)
		p.Status = c.Status
		return p, getErr
	}
	p.Status = status
	return p, err
}

// materialize creates the step's actions the first time it is reached. A fan-out
// reads its list now, from a verified result, so the list is never stale. Action IDs
// are derived from position, so concurrent workers materialize the same actions.
func (e *Engine) materialize(ctx context.Context, c ledger.Campaign, step *playbook.Step, roots map[string]any, stepToActions map[string][]ledger.Action) error {
	type item struct {
		key   string
		value any
	}
	items := []item{{}}
	var planErr error
	if step.FanOut != nil {
		items = nil
		list, err := playbook.Lookup(step.FanOut.From, roots)
		values, isList := list.([]any)
		switch {
		case err != nil:
			planErr = err
		case !isList:
			planErr = fmt.Errorf("fanOut.from %s is a %T, not a list", step.FanOut.From, list)
		}
		for _, v := range values {
			key, err := itemKey(v)
			if err != nil {
				return err
			}
			items = append(items, item{key, v})
		}
		if planErr != nil {
			items = []item{{key: "!"}}
		}
	}
	existing := map[string]bool{}
	for _, a := range stepToActions[step.ID] {
		existing[a.ItemKey] = true
	}
	added := false
	for _, it := range items {
		if existing[it.key] {
			continue
		}
		a := ledger.Action{
			ID: ledger.ActionID(c.ID, step.ID, it.key), CampaignID: c.ID, StepID: step.ID, ItemKey: it.key,
			Adapter: step.Adapter, Operation: step.Operation, ExpiresAt: c.ExpiresAt,
		}
		if step.OnUnknown != nil {
			a.OnUnknown = step.OnUnknown.Strategy
		}
		itemRoots := roots
		if step.FanOut != nil {
			itemRoots = withRoot(roots, step.FanOut.As, it.value)
		}
		inputs, badInputs := playbook.Resolve(step.Inputs, itemRoots)
		if badInputs == nil {
			badInputs = planErr
		}
		if badInputs == nil {
			a.Inputs = inputs.(map[string]any)
		}
		if err := e.Store.EnsureAction(ctx, a); err != nil {
			return err
		}
		if badInputs != nil {
			// A step whose inputs cannot be built fails without touching the outside world.
			if _, terr := e.Store.Transition(ctx, a.ID, ledger.Intended, ledger.Failed, ledger.Patch{Worker: "runner", Reason: "inputs: " + badInputs.Error()}); terr != nil && !errors.Is(terr, ledger.ErrFenceLost) {
				return terr
			}
		}
		added = true
	}
	if !added {
		return nil
	}
	acts, err := e.Store.Actions(ctx, c.ID)
	if err != nil {
		return err
	}
	stepToActions[step.ID] = slices.DeleteFunc(acts, func(a ledger.Action) bool { return a.StepID != step.ID })
	return nil
}

func itemKey(v any) (string, error) {
	if s, ok := v.(string); ok {
		return s, nil
	}
	b, err := json.Marshal(v)
	if err != nil {
		return "", fmt.Errorf("fan-out item key: %w", err)
	}
	return string(b), nil
}

func withRoot(roots map[string]any, name string, v any) map[string]any {
	out := make(map[string]any, len(roots)+1)
	for k, r := range roots {
		out[k] = r
	}
	out[name] = v
	return out
}

func allDone(ids []string, done map[string]bool) bool {
	for _, id := range ids {
		if !done[id] {
			return false
		}
	}
	return true
}
