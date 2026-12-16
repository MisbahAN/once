// Package naive rotates a leaked key the way a plain retrying script would:
// no ledger, no lookup before retry, no second search, and it trusts each API
// response. It exists to be compared with the engine on the same world.
package naive

import (
	"context"
	"errors"
	"fmt"

	"github.com/MisbahAN/once/internal/engine"
	"github.com/MisbahAN/once/internal/ledger"
	"github.com/MisbahAN/once/internal/world"
)

// Result is what a naive rotation did and what it left behind.
type Result struct {
	Calls    int      `json:"calls"`
	Writes   int      `json:"writes"`
	Restarts int      `json:"restarts"`
	Error    string   `json:"error,omitempty"`
	Problems []string `json:"problems"`
}

// errKilled is the worker dying mid-script.
var errKilled = errors.New("killed")

// Chaos is what goes wrong during a run, matching the demo's buttons.
type Chaos struct {
	// KillAfterWrites kills the worker right after that many writes land, before it sees the response.
	KillAfterWrites int
	// LateRepo adds a repo holding the leaked key right after the first search.
	LateRepo bool
}

// script runs once through the rotation.
type script struct {
	ctx   context.Context
	env   world.Env
	ads   map[string]engine.Adapter
	res   *Result
	chaos Chaos
}

func (s *script) call(adapter, op string, p engine.Payload) (engine.Receipt, error) {
	s.res.Calls++
	p["op"] = op
	r, err := s.ads[adapter].Execute(s.ctx, fmt.Sprintf("naive-%d", s.res.Calls), p)
	if err != nil || !world.IsWrite(adapter, op) {
		return r, err
	}
	s.res.Writes++
	if s.res.Writes == s.chaos.KillAfterWrites {
		s.chaos.KillAfterWrites = 0
		return nil, errKilled
	}
	return r, nil
}

func (s *script) run(trigger ledger.Doc) error {
	key, _ := trigger["accessKeyId"].(string)
	user, _ := trigger["user"].(string)
	found, err := s.call("github", "find_consumers", engine.Payload{"secret": world.SecretName, "value": key})
	if err != nil {
		return err
	}
	if s.chaos.LateRepo {
		s.chaos.LateRepo = false
		err := s.env.Store.Update(s.ctx, s.env.Sandbox, func(w *world.World) error { w.AddLateConsumer(s.env.Now()); return nil })
		if err != nil {
			return err
		}
	}
	created, err := s.call("iam", "create_key", engine.Payload{"user": user})
	if err != nil {
		return err
	}
	newKey, _ := created["accessKeyId"].(string)
	repos, _ := found["repos"].([]any)
	for _, r := range repos {
		if _, err := s.call("github", "update_secret", engine.Payload{"repo": r, "secret": world.SecretName, "value": newKey}); err != nil {
			return err
		}
	}
	if _, err := s.call("iam", "revoke_key", engine.Payload{"user": user, "accessKeyId": key}); err != nil {
		return err
	}
	_, err = s.call("mail", "send", engine.Payload{"to": trigger["owner"], "subject": "Rotated leaked key " + key, "body": "Every repo now uses " + newKey + "."})
	return err
}

// Rotate runs the naive script against env's world. A killed worker is
// replaced and the script restarts from the top, as a cron retry would.
func Rotate(ctx context.Context, env world.Env, trigger ledger.Doc, chaos Chaos) (Result, error) {
	var res Result
	s := &script{ctx: ctx, env: env, ads: env.Adapters(), res: &res, chaos: chaos}
	err := s.run(trigger)
	if errors.Is(err, errKilled) {
		res.Restarts++
		err = s.run(trigger)
	}
	if err != nil {
		res.Error = err.Error()
	}
	w, loadErr := env.Store.Load(ctx, env.Sandbox)
	if loadErr != nil {
		return res, fmt.Errorf("load world: %w", loadErr)
	}
	res.Problems = w.RotationProblems()
	return res, nil
}
