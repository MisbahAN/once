// Package world is the simulated outside world: IAM keys, GitHub repos, secrets,
// pull requests and CI, and a mailbox. It lives in storage, not in the worker,
// so it survives a crashed worker exactly like real services would. Like real
// services it does not deduplicate: a write sent twice lands twice.
package world

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"slices"
	"strings"
	"time"
)

// World is one sandbox's outside world.
type World struct {
	Users   []*User `bson:"users" json:"users"`
	Repos   []*Repo `bson:"repos" json:"repos"`
	PRs     []*PR   `bson:"prs" json:"prs"`
	Mailbox []*Mail `bson:"mailbox" json:"mailbox"`
	// CIField is the name CI reports its result under; chaos renames it.
	CIField string   `bson:"ciField" json:"ciField"`
	Effects []Effect `bson:"effects" json:"effects"`
	Seq     int      `bson:"seq" json:"-"`
}

// User is an IAM user. AWS allows at most two access keys per user.
type User struct {
	Name string `bson:"name" json:"name"`
	Keys []*Key `bson:"keys" json:"keys"`
}

// MaxKeysPerUser is IAM's limit on access keys per user.
const MaxKeysPerUser = 2

// Key is an access key. Deleting one takes effect in the list at once but
// keeps authenticating for Propagation, like IAM's eventual consistency.
type Key struct {
	ID        string    `bson:"id" json:"id"`
	Tag       string    `bson:"tag,omitempty" json:"tag,omitempty"` // the action that created it
	CreatedAt time.Time `bson:"createdAt" json:"createdAt"`
	Deleted   bool      `bson:"deleted" json:"deleted"`
	DeletedAt time.Time `bson:"deletedAt,omitempty" json:"deletedAt,omitempty"`
	DeletedBy string    `bson:"deletedBy,omitempty" json:"deletedBy,omitempty"`
}

// Propagation is how long a deleted key still authenticates.
const Propagation = 2 * time.Second

// Repo is a GitHub repository with Actions secrets.
type Repo struct {
	Name    string    `bson:"name" json:"name"`
	Secrets []*Secret `bson:"secrets" json:"secrets"`
	// NeedsFix is the patch that makes this repo's CI pass; empty when CI is green.
	NeedsFix string `bson:"needsFix,omitempty" json:"needsFix,omitempty"`
}

// Secret is an Actions secret. WrittenBy stands in for the marker a real
// rotation would leave (a sidecar secret or an audit-log entry).
type Secret struct {
	Name      string    `bson:"name" json:"name"`
	Value     string    `bson:"value" json:"value"`
	WrittenBy string    `bson:"writtenBy,omitempty" json:"writtenBy,omitempty"`
	UpdatedAt time.Time `bson:"updatedAt" json:"updatedAt"`
}

// PR is a pull request with one CI check run.
type PR struct {
	Number   int       `bson:"number" json:"number"`
	Repo     string    `bson:"repo" json:"repo"`
	Branch   string    `bson:"branch" json:"branch"`
	Title    string    `bson:"title" json:"title"`
	Body     string    `bson:"body" json:"body"`
	Patch    string    `bson:"patch" json:"patch"`
	Merged   bool      `bson:"merged" json:"merged"`
	MergedBy string    `bson:"mergedBy,omitempty" json:"mergedBy,omitempty"`
	CIDoneAt time.Time `bson:"ciDoneAt" json:"ciDoneAt"`
	CIPassed bool      `bson:"ciPassed" json:"ciPassed"`
}

// CIDuration is how long a PR's CI runs.
const CIDuration = 2 * time.Second

// Mail is a delivered message.
type Mail struct {
	ID      string            `bson:"id" json:"id"`
	To      string            `bson:"to" json:"to"`
	Subject string            `bson:"subject" json:"subject"`
	Body    string            `bson:"body" json:"body"`
	Headers map[string]string `bson:"headers" json:"headers"`
	At      time.Time         `bson:"at" json:"at"`
}

// Effect is one write that landed, for the proof view and the naive comparison.
type Effect struct {
	ActionID string    `bson:"actionId" json:"actionId"`
	Op       string    `bson:"op" json:"op"`
	Target   string    `bson:"target" json:"target"`
	At       time.Time `bson:"at" json:"at"`
}

func (w *World) user(name string) *User {
	for _, u := range w.Users {
		if u.Name == name {
			return u
		}
	}
	return nil
}

func (w *World) repo(name string) *Repo {
	for _, r := range w.Repos {
		if r.Name == name {
			return r
		}
	}
	return nil
}

func (w *World) pr(repo string, number int) *PR {
	for _, p := range w.PRs {
		if p.Repo == repo && p.Number == number {
			return p
		}
	}
	return nil
}

func (r *Repo) secret(name string) *Secret {
	for _, s := range r.Secrets {
		if s.Name == name {
			return s
		}
	}
	return nil
}

// SetSecret writes a secret, creating it if needed.
func (r *Repo) SetSecret(name, value, by string, at time.Time) {
	if s := r.secret(name); s != nil {
		s.Value, s.WrittenBy, s.UpdatedAt = value, by, at
		return
	}
	r.Secrets = append(r.Secrets, &Secret{Name: name, Value: value, WrittenBy: by, UpdatedAt: at})
}

// ActiveKeys returns a user's keys that are listed (not deleted).
func (u *User) ActiveKeys() []*Key {
	var out []*Key
	for _, k := range u.Keys {
		if !k.Deleted {
			out = append(out, k)
		}
	}
	return out
}

func (w *World) findKey(id string) *Key {
	for _, u := range w.Users {
		for _, k := range u.Keys {
			if k.ID == id {
				return k
			}
		}
	}
	return nil
}

// Authenticate reports whether a request signed with key id would be accepted at now.
func (w *World) Authenticate(id string, now time.Time) bool {
	k := w.findKey(id)
	return k != nil && (!k.Deleted || now.Before(k.DeletedAt.Add(Propagation)))
}

// Consumers lists repos whose secret holds value, sorted by name.
func (w *World) Consumers(secret, value string) []string {
	var out []string
	for _, r := range w.Repos {
		if s := r.secret(secret); s != nil && s.Value == value {
			out = append(out, r.Name)
		}
	}
	slices.Sort(out)
	return out
}

// newID returns a deterministic ID with prefix, unique within the world.
func (w *World) newID(prefix string, n int) string {
	w.Seq++
	sum := sha256.Sum256([]byte(fmt.Sprintf("%s/%d", prefix, w.Seq)))
	return prefix + strings.ToUpper(hex.EncodeToString(sum[:])[:n])
}

func (w *World) record(actionID, op, target string, at time.Time) {
	w.Effects = append(w.Effects, Effect{ActionID: actionID, Op: op, Target: target, At: at})
}

// CIRun is the check run as CI reports it, under whatever field name CI uses today.
func (w *World) CIRun(p *PR, now time.Time) map[string]any {
	run := map[string]any{"id": fmt.Sprintf("run-%d", p.Number), "head": p.Branch, "completed": !now.Before(p.CIDoneAt)}
	if now.Before(p.CIDoneAt) {
		return run
	}
	result := "failure"
	if p.CIPassed {
		result = "success"
	}
	run[w.CIField] = result
	return run
}
