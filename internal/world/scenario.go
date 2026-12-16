package world

import (
	"fmt"
	"time"

	"github.com/MisbahAN/once/internal/ledger"
)

// The demo scenario's fixed names. Owner mail goes to a reserved example domain:
// the mailbox is simulated and nothing is ever sent.
const (
	LeakedUser  = "deploy-bot"
	LeakedKeyID = "AKIAQ3EGRTLW7XK2M5QZ"
	SecretName  = "AWS_ACCESS_KEY_ID"
	Owner       = "owner@example.com"
	BrokenRepo  = "billing"
	BrokenCI    = "ImportError: cannot import name 'json' from 'requests.compat'"
	// FixPatch is what makes billing's CI pass; recall must find it.
	FixPatch = "pin requests<2.32 in requirements.txt"
)

// Seed returns a fresh world: a leaked key used by three of four repos, and a repo with broken CI.
func Seed(now time.Time) *World {
	w := &World{CIField: "status"}
	w.Users = []*User{{Name: LeakedUser, Keys: []*Key{{ID: LeakedKeyID, CreatedAt: now.Add(-90 * 24 * time.Hour)}}}}
	for _, name := range []string{"api", "web", "worker"} {
		r := &Repo{Name: name}
		r.SetSecret(SecretName, LeakedKeyID, "", now.Add(-90*24*time.Hour))
		w.Repos = append(w.Repos, r)
	}
	docs := &Repo{Name: "docs"}
	docs.SetSecret("NETLIFY_TOKEN", "nf-redacted", "", now.Add(-30*24*time.Hour))
	w.Repos = append(w.Repos, docs, &Repo{Name: BrokenRepo, NeedsFix: FixPatch})
	return w
}

// RotateTrigger is the leak alert that starts a rotate campaign.
func RotateTrigger() ledger.Doc {
	return ledger.Doc{"accessKeyId": LeakedKeyID, "user": LeakedUser, "owner": Owner, "source": "public commit a3f9c1e in web"}
}

// FixTrigger is the CI failure that starts a fix campaign.
func FixTrigger() ledger.Doc {
	return ledger.Doc{"repo": BrokenRepo, "failure": BrokenCI}
}

// RenameCIField makes CI report its result under a new field name, as an API change would.
func (w *World) RenameCIField(to string) { w.CIField = to }

// AddLateConsumer adds a repo that started using the leaked key after discovery ran.
func (w *World) AddLateConsumer(now time.Time) string {
	name := fmt.Sprintf("late-%d", len(w.Repos)+1)
	r := &Repo{Name: name}
	r.SetSecret(SecretName, LeakedKeyID, "", now)
	w.Repos = append(w.Repos, r)
	return name
}
