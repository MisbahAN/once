package sim

import (
	"context"
	"fmt"

	"github.com/MisbahAN/once/internal/engine"
	"github.com/MisbahAN/once/internal/ledger"
	"github.com/MisbahAN/once/internal/playbook"
)

// kvPlaybook is the generic workload: a read, a write, a fan-out of writes, and a final write.
const kvPlaybook = `
name: kv
steps:
  - id: discover
    adapter: kv
    operation: read
    inputs: { items: "${campaign.trigger.items}" }
  - id: create
    adapter: kv
    operation: write
    dependsOn: [discover]
    inputs: { key: "${campaign.id}/new" }
  - id: update
    adapter: kv
    operation: write
    dependsOn: [create]
    fanOut: { from: discover.result.items, as: item }
    inputs: { key: "${campaign.id}/${item}", value: "${create.result.key}" }
  - id: close
    adapter: kv
    operation: write
    dependsOn: [update]
    inputs: { key: "${campaign.id}/closed" }
`

func mustPlaybook(src string) *playbook.Playbook {
	p, err := playbook.Parse([]byte(src))
	if err != nil {
		panic(err)
	}
	return p
}

// kv is a toy external system: writes are stamped with the action ID that made them.
type kv struct {
	idToKey map[string]string
}

func (k *kv) Name() string { return "kv" }

func (k *kv) Prepare(_ context.Context, a ledger.Action) (engine.Payload, error) {
	return engine.Payload{"op": a.Operation, "inputs": a.Inputs}, nil
}

func (k *kv) Execute(_ context.Context, id string, p engine.Payload) (engine.Receipt, error) {
	in := p["inputs"].(ledger.Doc)
	if p["op"] == "read" {
		return engine.Receipt{"items": in["items"]}, nil
	}
	key := fmt.Sprint(in["key"])
	k.idToKey[id] = key
	return engine.Receipt{"key": key}, nil
}

func (k *kv) Lookup(_ context.Context, id string) (engine.Found, error) {
	if key, ok := k.idToKey[id]; ok {
		return engine.Found{Landed: true, Receipt: engine.Receipt{"key": key}}, nil
	}
	return engine.Found{}, nil
}

func (k *kv) Verify(_ context.Context, id string, p engine.Payload) (engine.Verdict, error) {
	if p["op"] == "read" {
		return engine.Verdict{Outcome: engine.Verified}, nil
	}
	if _, ok := k.idToKey[id]; ok {
		return engine.Verdict{Outcome: engine.Verified}, nil
	}
	return engine.Verdict{Outcome: engine.Failed}, nil
}
