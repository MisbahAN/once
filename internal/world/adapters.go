package world

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/MisbahAN/once/internal/engine"
	"github.com/MisbahAN/once/internal/ledger"
)

// Env binds adapters to one sandbox's world.
type Env struct {
	Store   Store
	Sandbox string
	Now     func() time.Time
}

// Adapters returns the iam, github and mail adapters for the sandbox.
func (e Env) Adapters() map[string]engine.Adapter {
	return map[string]engine.Adapter{"iam": iam{e}, "github": github{e}, "mail": mail{e}}
}

// writeOps are the operations that change the world; everything else is a read.
var writeOps = map[string]bool{
	"iam.create_key": true, "iam.revoke_key": true,
	"github.update_secret": true, "github.open_pr": true, "github.merge_pr": true,
	"mail.send": true,
}

// IsWrite reports whether adapter.op changes the world.
func IsWrite(adapter, op string) bool { return writeOps[adapter+"."+op] }

// errLate refuses a write that would land after the caller's lease.
var errLate = errors.New("refused: past the caller's lease deadline")

// write commits fn unless the caller's lease has run out, so a write lands before its deadline or never.
func (e Env) write(ctx context.Context, fn func(w *World) error) error {
	return e.Store.Update(ctx, e.Sandbox, func(w *World) error {
		if d, ok := engine.Deadline(ctx); ok && !e.Now().Before(d) {
			return errLate
		}
		return fn(w)
	})
}

func (e Env) read(ctx context.Context) (*World, error) { return e.Store.Load(ctx, e.Sandbox) }

// prepare checks the operation's required inputs are non-empty strings.
func prepare(a ledger.Action, ops map[string][]string) (engine.Payload, error) {
	required, ok := ops[a.Operation]
	if !ok {
		return nil, fmt.Errorf("unknown operation %s.%s", a.Adapter, a.Operation)
	}
	p := engine.Payload{"op": a.Operation}
	for k, v := range a.Inputs {
		p[k] = v
	}
	for _, k := range required {
		if s, ok := p[k].(string); !ok || s == "" {
			return nil, fmt.Errorf("%s.%s needs a non-empty string %q", a.Adapter, a.Operation, k)
		}
	}
	return p, nil
}

func str(p engine.Payload, k string) string { s, _ := p[k].(string); return s }

func prNumber(p engine.Payload) int {
	switch v := p["pr"].(type) {
	case int:
		return v
	case int64:
		return int(v)
	case float64:
		return int(v)
	}
	return 0
}

func verdict(o engine.Outcome, observed ledger.Doc) (engine.Verdict, error) {
	return engine.Verdict{Outcome: o, Observed: observed}, nil
}

// iam is the simulated AWS IAM.
type iam struct{ Env }

func (iam) Name() string { return "iam" }

func (iam) Prepare(_ context.Context, a ledger.Action) (engine.Payload, error) {
	return prepare(a, map[string][]string{"create_key": {"user"}, "revoke_key": {"user", "accessKeyId"}})
}

func (x iam) Execute(ctx context.Context, id string, p engine.Payload) (engine.Receipt, error) {
	var r engine.Receipt
	err := x.write(ctx, func(w *World) error {
		now := x.Now()
		switch p["op"] {
		case "create_key":
			u := w.user(str(p, "user"))
			if u == nil {
				return engine.Permanent(fmt.Errorf("NoSuchEntity: user %s", str(p, "user")))
			}
			if len(u.ActiveKeys()) >= MaxKeysPerUser {
				return engine.Permanent(fmt.Errorf("LimitExceeded: %s already has %d access keys", u.Name, MaxKeysPerUser))
			}
			k := &Key{ID: w.newID("AKIA", 16), Tag: id, CreatedAt: now}
			u.Keys = append(u.Keys, k)
			w.record(id, "create_key", k.ID, now)
			r = engine.Receipt{"accessKeyId": k.ID}
		case "revoke_key":
			k := w.findKey(str(p, "accessKeyId"))
			if k == nil {
				return engine.Permanent(fmt.Errorf("NoSuchEntity: key %s", str(p, "accessKeyId")))
			}
			if k.Deleted {
				r = engine.Receipt{"accessKeyId": k.ID, "alreadyDeleted": true}
				return nil
			}
			k.Deleted, k.DeletedAt, k.DeletedBy = true, now, id
			w.record(id, "revoke_key", k.ID, now)
			r = engine.Receipt{"accessKeyId": k.ID}
		}
		return nil
	})
	return r, err
}

func (x iam) Lookup(ctx context.Context, id string) (engine.Found, error) {
	w, err := x.read(ctx)
	if err != nil {
		return engine.Found{}, err
	}
	for _, u := range w.Users {
		for _, k := range u.Keys {
			if k.Tag == id || k.DeletedBy == id {
				return engine.Found{Landed: true, Receipt: engine.Receipt{"accessKeyId": k.ID}}, nil
			}
		}
	}
	return engine.Found{}, nil
}

func (x iam) Verify(ctx context.Context, id string, p engine.Payload) (engine.Verdict, error) {
	w, err := x.read(ctx)
	if err != nil {
		return engine.Verdict{}, err
	}
	now := x.Now()
	switch p["op"] {
	case "create_key":
		for _, u := range w.Users {
			for _, k := range u.Keys {
				if k.Tag == id && !k.Deleted && w.Authenticate(k.ID, now) {
					return verdict(engine.Verified, ledger.Doc{"accessKeyId": k.ID, "listed": true, "authenticates": true})
				}
			}
		}
		return verdict(engine.Failed, ledger.Doc{"listed": false})
	default: // revoke_key: gone from the list AND rejected by auth
		keyID := str(p, "accessKeyId")
		k := w.findKey(keyID)
		listed := k != nil && !k.Deleted
		auth := w.Authenticate(keyID, now)
		observed := ledger.Doc{"accessKeyId": keyID, "listed": listed, "authenticates": auth}
		switch {
		case listed:
			return verdict(engine.Failed, observed)
		case auth:
			return verdict(engine.Unknown, observed) // deleted, still propagating
		}
		return verdict(engine.Verified, observed)
	}
}

// github is the simulated GitHub: secrets, pull requests and CI.
type github struct{ Env }

func (github) Name() string { return "github" }

func (github) Prepare(_ context.Context, a ledger.Action) (engine.Payload, error) {
	return prepare(a, map[string][]string{
		"find_consumers": {"secret", "value"},
		"update_secret":  {"repo", "secret", "value"},
		"open_pr":        {"repo", "title", "patch"},
		"wait_ci":        {"repo"},
		"check_ci":       {"repo"},
		"merge_pr":       {"repo"},
	})
}

// actionMarker is stamped into a PR body so the PR can be found by action ID.
func actionMarker(id string) string { return "<!-- action-id: " + id + " -->" }

func (x github) Execute(ctx context.Context, id string, p engine.Payload) (engine.Receipt, error) {
	switch p["op"] {
	case "find_consumers":
		w, err := x.read(ctx)
		if err != nil {
			return nil, err
		}
		var repos []any
		for _, r := range w.Consumers(str(p, "secret"), str(p, "value")) {
			repos = append(repos, r)
		}
		if repos == nil {
			repos = []any{}
		}
		return engine.Receipt{"repos": repos}, nil
	case "wait_ci", "check_ci":
		return engine.Receipt{"pr": prNumber(p)}, nil
	}
	var r engine.Receipt
	err := x.write(ctx, func(w *World) error {
		now := x.Now()
		repo := w.repo(str(p, "repo"))
		if repo == nil {
			return engine.Permanent(fmt.Errorf("not found: repo %s", str(p, "repo")))
		}
		switch p["op"] {
		case "update_secret":
			repo.SetSecret(str(p, "secret"), str(p, "value"), id, now)
			w.record(id, "update_secret", repo.Name+"/"+str(p, "secret"), now)
			r = engine.Receipt{"repo": repo.Name}
		case "open_pr":
			pr := &PR{
				Number: len(w.PRs) + 1, Repo: repo.Name, Branch: "recovery/" + id,
				Title: str(p, "title"), Body: str(p, "body") + "\n\n" + actionMarker(id), Patch: str(p, "patch"),
				CIDoneAt: now.Add(CIDuration), CIPassed: repo.NeedsFix != "" && str(p, "patch") == repo.NeedsFix,
			}
			w.PRs = append(w.PRs, pr)
			w.record(id, "open_pr", fmt.Sprintf("%s#%d", repo.Name, pr.Number), now)
			r = engine.Receipt{"number": pr.Number, "branch": pr.Branch}
		case "merge_pr":
			pr := w.pr(repo.Name, prNumber(p))
			if pr == nil {
				return engine.Permanent(fmt.Errorf("not found: %s#%d", repo.Name, prNumber(p)))
			}
			if pr.Merged {
				r = engine.Receipt{"number": pr.Number, "alreadyMerged": true}
				return nil
			}
			pr.Merged, pr.MergedBy, repo.NeedsFix = true, id, ""
			w.record(id, "merge_pr", fmt.Sprintf("%s#%d", repo.Name, pr.Number), now)
			r = engine.Receipt{"number": pr.Number}
		}
		return nil
	})
	return r, err
}

func (x github) Lookup(ctx context.Context, id string) (engine.Found, error) {
	w, err := x.read(ctx)
	if err != nil {
		return engine.Found{}, err
	}
	for _, repo := range w.Repos {
		for _, s := range repo.Secrets {
			if s.WrittenBy == id {
				return engine.Found{Landed: true, Receipt: engine.Receipt{"repo": repo.Name}}, nil
			}
		}
	}
	for _, pr := range w.PRs {
		if pr.Branch == "recovery/"+id { // found by branch, so a crash never opens a second PR
			return engine.Found{Landed: true, Receipt: engine.Receipt{"number": pr.Number, "branch": pr.Branch}}, nil
		}
		if pr.MergedBy == id {
			return engine.Found{Landed: true, Receipt: engine.Receipt{"number": pr.Number}}, nil
		}
	}
	return engine.Found{}, nil
}

func (x github) Verify(ctx context.Context, id string, p engine.Payload) (engine.Verdict, error) {
	w, err := x.read(ctx)
	if err != nil {
		return engine.Verdict{}, err
	}
	now := x.Now()
	switch p["op"] {
	case "find_consumers":
		return verdict(engine.Verified, nil)
	case "update_secret":
		repo := w.repo(str(p, "repo"))
		if repo == nil || repo.secret(str(p, "secret")) == nil {
			return verdict(engine.Failed, ledger.Doc{"present": false})
		}
		matches := repo.secret(str(p, "secret")).Value == str(p, "value")
		if !matches {
			return verdict(engine.Failed, ledger.Doc{"repo": repo.Name, "holdsNewKey": false})
		}
		return verdict(engine.Verified, ledger.Doc{"repo": repo.Name, "holdsNewKey": true})
	case "open_pr":
		for _, pr := range w.PRs {
			if pr.Branch == "recovery/"+id && strings.Contains(pr.Body, actionMarker(id)) {
				return verdict(engine.Verified, ledger.Doc{"number": pr.Number, "branch": pr.Branch})
			}
		}
		return verdict(engine.Failed, ledger.Doc{"found": false})
	case "merge_pr":
		pr := w.pr(str(p, "repo"), prNumber(p))
		if pr != nil && pr.Merged {
			return verdict(engine.Verified, ledger.Doc{"number": pr.Number, "merged": true})
		}
		return verdict(engine.Failed, ledger.Doc{"merged": false})
	}
	pr := w.pr(str(p, "repo"), prNumber(p))
	if pr == nil {
		return verdict(engine.Failed, ledger.Doc{"found": false})
	}
	run := w.CIRun(pr, now)
	if p["op"] == "wait_ci" {
		if run["completed"] == true {
			return verdict(engine.Verified, ledger.Doc{"run": run})
		}
		return verdict(engine.Unknown, ledger.Doc{"run": run})
	}
	field := str(p, "statusField")
	if field == "" {
		field = "status"
	}
	result, ok := run[field]
	switch {
	case !ok:
		return verdict(engine.Unknown, ledger.Doc{"run": run, "missingField": field})
	case result == "success":
		return verdict(engine.Verified, ledger.Doc{"run": run, "field": field})
	}
	return verdict(engine.Failed, ledger.Doc{"run": run, "field": field})
}

// mail is the simulated mailbox. Delivery is confirmed by reading the message back.
type mail struct{ Env }

func (mail) Name() string { return "mail" }

func (mail) Prepare(_ context.Context, a ledger.Action) (engine.Payload, error) {
	return prepare(a, map[string][]string{"send": {"to", "subject", "body"}})
}

func (x mail) Execute(ctx context.Context, id string, p engine.Payload) (engine.Receipt, error) {
	var r engine.Receipt
	err := x.write(ctx, func(w *World) error {
		now := x.Now()
		m := &Mail{ID: w.newID("msg-", 10), To: str(p, "to"), Subject: str(p, "subject"), Body: str(p, "body"), Headers: map[string]string{"X-Action-Id": id}, At: now}
		w.Mailbox = append(w.Mailbox, m)
		w.record(id, "send", m.To, now)
		r = engine.Receipt{"messageId": m.ID}
		return nil
	})
	return r, err
}

func (x mail) find(ctx context.Context, id string) (*Mail, error) {
	w, err := x.read(ctx)
	if err != nil {
		return nil, err
	}
	for _, m := range w.Mailbox {
		if m.Headers["X-Action-Id"] == id {
			return m, nil
		}
	}
	return nil, nil
}

func (x mail) Lookup(ctx context.Context, id string) (engine.Found, error) {
	m, err := x.find(ctx, id)
	if err != nil || m == nil {
		return engine.Found{}, err
	}
	return engine.Found{Landed: true, Receipt: engine.Receipt{"messageId": m.ID}}, nil
}

func (x mail) Verify(ctx context.Context, id string, p engine.Payload) (engine.Verdict, error) {
	m, err := x.find(ctx, id)
	if err != nil {
		return engine.Verdict{}, err
	}
	if m == nil || m.Body != str(p, "body") || m.To != str(p, "to") {
		return verdict(engine.Failed, ledger.Doc{"delivered": false})
	}
	return verdict(engine.Verified, ledger.Doc{"messageId": m.ID, "to": m.To, "readBack": true})
}
