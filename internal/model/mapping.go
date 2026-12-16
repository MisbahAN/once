package model

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/MisbahAN/once/internal/ledger"
)

// mappingSchema is the only shape a mapping answer may take.
var mappingSchema = map[string]any{
	"type": "object",
	"properties": map[string]any{
		"field":  map[string]any{"type": "string", "description": "the exact key in the run that now holds the result"},
		"reason": map[string]any{"type": "string", "description": "one sentence on why"},
	},
	"required":             []any{"field", "reason"},
	"additionalProperties": false,
}

const mappingSystem = "You map renamed fields in CI API responses. Answer only from the JSON you are given."

// Mapping is the model_mapping resolver: when a CI check cannot find its result
// field, the model names the field that replaced it. Code checks the name exists,
// and the adapter's Verify decides whether the run passed.
type Mapping struct{ Client Client }

// MappingRequest is the request Mapping sends for a run missing field missing.
func MappingRequest(missing string, run ledger.Doc) Request {
	runJSON, _ := json.Marshal(run) // map keys marshal sorted, so the request is stable
	return Request{
		Task:   "ci_mapping",
		System: mappingSystem,
		Prompt: fmt.Sprintf("A CI check expected the run's result in the field %q, but the run no longer has it.\nRun: %s\nWhich field of the run now holds the result?", missing, runJSON),
		Schema: mappingSchema,
	}
}

// Propose implements engine.Resolver.
func (m Mapping) Propose(ctx context.Context, _ ledger.Action, observed ledger.Doc) (ledger.Doc, error) {
	missing, _ := observed["missingField"].(string)
	run, _ := observed["run"].(ledger.Doc)
	if missing == "" || run == nil {
		return nil, errors.New("nothing to map: verify did not report a missing field")
	}
	resp, err := m.Client.Complete(ctx, MappingRequest(missing, run))
	if err != nil {
		return nil, err
	}
	field, _ := resp.Output["field"].(string)
	if _, ok := run[field].(string); !ok || field == missing {
		return nil, fmt.Errorf("model proposed %q, which is not a result field in the run", field)
	}
	return ledger.Doc{"statusField": field, "proposedBy": fmt.Sprintf("%s (%s)", resp.Model, resp.Source)}, nil
}
