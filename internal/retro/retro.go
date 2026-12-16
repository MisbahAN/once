// Package retro explains a finished campaign. Facts come from the ledger; the
// model writes claims that must cite action IDs, and code checks every claim
// against those facts before anyone sees it.
package retro

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"sort"

	"github.com/MisbahAN/once/internal/ledger"
	"github.com/MisbahAN/once/internal/model"
)

// Fact is one action as the ledger recorded it.
type Fact struct {
	Action    string       `json:"action"`
	Step      string       `json:"step"`
	Item      string       `json:"item,omitempty"`
	Reached   ledger.State `json:"state"`
	Attempts  int          `json:"attempts"`
	Recovered bool         `json:"recovered"`        // another worker took over an in-flight write after its holder died
	Adapted   bool         `json:"adapted"`          // a resolver's proposal was applied before Verify
	Moves     []string     `json:"moves"`            // why each state change happened, in order
	Change    ledger.Doc   `json:"change,omitempty"` // what a resolver's proposal changed
}

// Claim is one sentence from the model and the verdict code reached on it.
type Claim struct {
	Text      string   `json:"text"`
	Kind      string   `json:"kind"`
	Actions   []string `json:"actions"`
	Supported bool     `json:"supported"`
	Problem   string   `json:"problem,omitempty"`
}

// Retro is the explanation shown in the proof view.
type Retro struct {
	Campaign string                `json:"campaign"`
	Status   ledger.CampaignStatus `json:"status"`
	Facts    []Fact                `json:"facts"`
	Summary  string                `json:"summary,omitempty"`
	Claims   []Claim               `json:"claims"`
	Source   model.Source          `json:"source,omitempty"`
	Note     string                `json:"note,omitempty"`
}

// Facts reads a campaign's actions from the ledger in step order.
func Facts(ctx context.Context, store ledger.Store, campaignID string, steps []string) ([]Fact, error) {
	acts, err := store.Actions(ctx, campaignID)
	if err != nil {
		return nil, err
	}
	// Playbook order, not IDs, so the same run shape gives the same prompt in any campaign.
	stepToIndex := map[string]int{}
	for i, id := range steps {
		stepToIndex[id] = i
	}
	sort.SliceStable(acts, func(i, j int) bool {
		a, b := acts[i], acts[j]
		if a.StepID != b.StepID {
			return stepToIndex[a.StepID] < stepToIndex[b.StepID]
		}
		return a.ItemKey < b.ItemKey
	})
	facts := make([]Fact, 0, len(acts))
	for _, a := range acts {
		f := Fact{Action: a.ID, Step: a.StepID, Item: a.ItemKey, Reached: a.State, Attempts: a.Attempts, Adapted: a.Adaptation != nil, Change: change(a.Adaptation)}
		for _, m := range a.History {
			if m.From == m.To && (m.From == ledger.Sent || m.From == ledger.Receipt) {
				f.Recovered = true // took over an in-flight write; claiming an unknown is a scheduled re-check
			}
			f.Moves = append(f.Moves, m.Reason)
		}
		facts = append(facts, f)
	}
	return facts, nil
}

// change is what an adaptation set, without who proposed it, so live and replayed runs read the same.
func change(adaptation ledger.Doc) ledger.Doc {
	if adaptation == nil {
		return nil
	}
	out := ledger.Doc{}
	for k, v := range adaptation {
		if k != "proposedBy" {
			out[k] = v
		}
	}
	return out
}

var schema = map[string]any{
	"type": "object",
	"properties": map[string]any{
		"summary": map[string]any{"type": "string", "description": "two sentences at most"},
		"claims": map[string]any{
			"type": "array",
			"items": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"text":    map[string]any{"type": "string"},
					"kind":    map[string]any{"type": "string", "enum": kinds, "description": "what the claim asserts about its cited actions; other for anything else, including claims that something did not happen"},
					"actions": map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "IDs of the actions that prove the claim"},
				},
				"required":             []any{"text", "kind", "actions"},
				"additionalProperties": false,
			},
		},
	},
	"required":             []any{"summary", "claims"},
	"additionalProperties": false,
}

const system = "You write short incident retros from ledger facts. Every claim must cite the actions (a1, a2, ...) that prove it. Claim nothing the facts do not show."

// Request is the model request for a campaign's facts. Actions are cited by
// position (a1, a2, ...), so one recorded answer fits every campaign with the same shape.
func Request(status ledger.CampaignStatus, facts []Fact) model.Request {
	aliased := make([]Fact, len(facts))
	for i, f := range facts {
		f.Action = alias(i)
		aliased[i] = f
	}
	data, _ := json.Marshal(aliased)
	return model.Request{
		Task:   "retro",
		System: system,
		Prompt: fmt.Sprintf("The campaign ended %s. Ledger facts, one per action:\n%s\nWrite the retro: what happened, what went wrong, and how it recovered.", status, data),
		Schema: schema,
	}
}

func alias(i int) string { return fmt.Sprintf("a%d", i+1) }

var aliasRef = regexp.MustCompile(`\ba[0-9]+\b`)

// Write builds the retro. Without a model answer it still returns the facts.
func Write(ctx context.Context, store ledger.Store, client model.Client, campaignID string, steps []string) (Retro, error) {
	c, err := store.Campaign(ctx, campaignID)
	if err != nil {
		return Retro{}, err
	}
	facts, err := Facts(ctx, store, campaignID, steps)
	if err != nil {
		return Retro{}, err
	}
	r := Retro{Campaign: campaignID, Status: c.Status, Facts: facts, Claims: []Claim{}}
	resp, err := client.Complete(ctx, Request(c.Status, facts))
	if errors.Is(err, model.ErrNoRecording) {
		r.Note = "No recorded model retro matches this exact run, so here are the ledger's facts without a summary."
		return r, nil
	}
	if errors.Is(err, model.ErrCapReached) {
		r.Note = "Today's model budget is used up, so here are the ledger's facts without a summary."
		return r, nil
	}
	if err != nil {
		return Retro{}, err
	}
	summary, _ := resp.Output["summary"].(string)
	r.Source = resp.Source
	aliasToID := map[string]string{}
	for i, f := range facts {
		aliasToID[alias(i)] = f.Action
	}
	unalias := func(text string) string {
		return aliasRef.ReplaceAllStringFunc(text, func(a string) string {
			if id, ok := aliasToID[a]; ok {
				return id
			}
			return a
		})
	}
	r.Summary = unalias(summary)
	raw, _ := resp.Output["claims"].([]any)
	for _, item := range raw {
		m, _ := item.(map[string]any)
		text, _ := m["text"].(string)
		kind, _ := m["kind"].(string)
		var ids []string
		cited, _ := m["actions"].([]any)
		for _, c := range cited {
			if ref, ok := c.(string); ok {
				if id, ok := aliasToID[ref]; ok {
					ref = id
				}
				ids = append(ids, ref)
			}
		}
		r.Claims = append(r.Claims, Check(Claim{Text: unalias(text), Kind: kind, Actions: ids}, facts))
	}
	return r, nil
}

// kindToTest says what each kind of claim needs at least one cited action to show.
var kindToTest = map[string]func(Fact) bool{
	"verified":  func(f Fact) bool { return f.Reached == ledger.Verified },
	"failed":    func(f Fact) bool { return f.Reached == ledger.Failed },
	"recovered": func(f Fact) bool { return f.Recovered },
	"adapted":   func(f Fact) bool { return f.Adapted },
	"retried":   func(f Fact) bool { return f.Attempts > 1 || f.Recovered },
	"other":     func(Fact) bool { return true },
}

var kinds = []any{"verified", "failed", "recovered", "adapted", "retried", "other"}

// Check marks a claim supported only if it cites real actions and at least one
// of them shows what the claim's kind asserts.
func Check(c Claim, facts []Fact) Claim {
	idToFact := map[string]Fact{}
	for _, f := range facts {
		idToFact[f.Action] = f
	}
	holds, ok := kindToTest[c.Kind]
	if !ok {
		c.Problem = "unknown kind " + c.Kind
		return c
	}
	if len(c.Actions) == 0 {
		c.Problem = "cites no action"
		return c
	}
	shown := false
	for _, id := range c.Actions {
		f, ok := idToFact[id]
		if !ok {
			c.Problem = "cites " + id + ", which is not in this campaign"
			return c
		}
		shown = shown || holds(f)
	}
	if !shown {
		c.Problem = "claims " + c.Kind + ", but no cited action shows it"
		return c
	}
	c.Supported = true
	return c
}
