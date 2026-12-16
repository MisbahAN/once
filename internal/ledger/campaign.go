package ledger

import "time"

// CampaignStatus is where a campaign is overall.
type CampaignStatus string

// Campaign statuses.
const (
	Running CampaignStatus = "running"
	Done    CampaignStatus = "done"
	Halted  CampaignStatus = "failed"
)

// Campaign is one incident: a playbook run against a trigger.
type Campaign struct {
	ID        string         `bson:"_id" json:"id"`
	Sandbox   string         `bson:"sandbox" json:"-"`
	Playbook  string         `bson:"playbook" json:"playbook"`
	Trigger   Doc            `bson:"trigger" json:"trigger"`
	Status    CampaignStatus `bson:"status" json:"status"`
	Chaos     Chaos          `bson:"chaos" json:"chaos"`
	Events    []Event        `bson:"events" json:"events"`
	CreatedAt time.Time      `bson:"createdAt" json:"createdAt"`
	UpdatedAt time.Time      `bson:"updatedAt" json:"updatedAt"`
	ExpiresAt time.Time      `bson:"expiresAt,omitempty" json:"-"` // zero means never; a stored zero date would expire at once
}

// Chaos is the fault a visitor armed for the next worker.
type Chaos struct {
	// CrashAt is a crash point spec, see engine.ParseCrashPlan; empty when unarmed.
	CrashAt string `bson:"crashAt,omitempty" json:"crashAt,omitempty"`
}

// Event is a line of the worker log shown beside the ledger.
type Event struct {
	At     time.Time `bson:"at" json:"at"`
	Worker string    `bson:"worker" json:"worker"`
	Text   string    `bson:"text" json:"text"`
}

// maxEvents bounds the log kept on a campaign document.
const maxEvents = 200
