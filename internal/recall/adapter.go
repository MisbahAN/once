package recall

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/MisbahAN/once/internal/engine"
	"github.com/MisbahAN/once/internal/ledger"
)

// MinScore is the lowest similarity a recalled fix may have.
const MinScore = 0.8

// Adapter exposes recall to playbooks: search and draft read, promote remembers.
// Promoted fixes belong to Sandbox and expire with it.
type Adapter struct {
	Index    Index
	Embedder Embedder
	Now      func() time.Time
	Sandbox  string
	TTL      time.Duration // zero keeps promoted fixes forever
}

var required = map[string][]string{
	"search":  {"query"},
	"draft":   {"repo"},
	"promote": {"problem", "patch", "repo"},
}

// Name implements engine.Adapter.
func (Adapter) Name() string { return "recall" }

// Prepare implements engine.Adapter.
func (Adapter) Prepare(_ context.Context, a ledger.Action) (engine.Payload, error) {
	keys, ok := required[a.Operation]
	if !ok {
		return nil, fmt.Errorf("unknown operation recall.%s", a.Operation)
	}
	p := engine.Payload{"op": a.Operation}
	for k, v := range a.Inputs {
		p[k] = v
	}
	for _, k := range keys {
		if s, ok := p[k].(string); !ok || s == "" {
			return nil, fmt.Errorf("recall.%s needs a non-empty string %q", a.Operation, k)
		}
	}
	if a.Operation == "draft" {
		if _, ok := p["experience"].(ledger.Doc); !ok {
			return nil, errors.New("recall.draft needs an experience")
		}
	}
	return p, nil
}

// Execute implements engine.Adapter. Promote writes nothing here: OnVerified
// stores the experience in the same transaction that marks it verified.
func (x Adapter) Execute(ctx context.Context, id string, p engine.Payload) (engine.Receipt, error) {
	switch p["op"] {
	case "search":
		vec, err := x.Embedder.Embed(ctx, str(p, "query"))
		if err != nil {
			return nil, fmt.Errorf("embed query: %w", err)
		}
		hits, err := x.Index.Search(ctx, x.Sandbox, vec, 3)
		if err != nil {
			return nil, err
		}
		if len(hits) == 0 || hits[0].Score < MinScore {
			return nil, engine.Permanent(errors.New("no verified fix is close enough to this failure"))
		}
		h := hits[0]
		return engine.Receipt{"experience": ledger.Doc{
			"id": h.ID, "problem": h.Problem, "patch": h.Patch, "repo": h.Repo, "source": h.Source, "score": h.Score,
		}}, nil
	case "draft":
		e := p["experience"].(ledger.Doc)
		patch, _ := e["patch"].(string)
		return engine.Receipt{
			"title": "fix(ci): " + patch,
			"body":  fmt.Sprintf("Applies the fix verified by %v (experience %v).", e["source"], e["id"]),
			"patch": patch,
		}, nil
	}
	return engine.Receipt{"experience": experienceID(id)}, nil
}

// Lookup implements engine.Adapter. Only promote leaves a trace to find.
func (x Adapter) Lookup(ctx context.Context, id string) (engine.Found, error) {
	e, err := x.Index.BySource(ctx, id)
	if errors.Is(err, ErrNotFound) {
		return engine.Found{}, nil
	}
	if err != nil {
		return engine.Found{}, err
	}
	return engine.Found{Landed: true, Receipt: engine.Receipt{"experience": e.ID}}, nil
}

// Verify implements engine.Adapter. Promote runs after the merge was verified,
// so the patch it remembers is proven.
func (Adapter) Verify(_ context.Context, _ string, p engine.Payload) (engine.Verdict, error) {
	if p["op"] == "promote" {
		return engine.Verdict{Outcome: engine.Verified, Observed: ledger.Doc{"problem": str(p, "problem"), "patch": str(p, "patch")}}, nil
	}
	return engine.Verdict{Outcome: engine.Verified}, nil
}

// OnVerified implements engine.Promoter.
func (x Adapter) OnVerified(ctx context.Context, a ledger.Action, p engine.Payload) error {
	if p["op"] != "promote" {
		return nil
	}
	vec, err := x.Embedder.Embed(ctx, str(p, "problem"))
	if err != nil {
		return fmt.Errorf("embed problem: %w", err)
	}
	e := Experience{
		ID: experienceID(a.ID), Problem: str(p, "problem"), Patch: str(p, "patch"), Repo: str(p, "repo"),
		Source: a.ID, Sandbox: x.Sandbox, Verified: true, Embedding: vec, CreatedAt: x.Now(),
	}
	if x.TTL > 0 {
		e.ExpiresAt = e.CreatedAt.Add(x.TTL)
	}
	return x.Index.Put(ctx, e)
}

func experienceID(actionID string) string { return "exp_" + strings.TrimPrefix(actionID, "act_") }

func str(p engine.Payload, k string) string { s, _ := p[k].(string); return s }
