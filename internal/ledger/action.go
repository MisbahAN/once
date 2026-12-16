package ledger

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"time"
)

// Errors returned by a Store.
var (
	ErrNotFound  = errors.New("not found")
	ErrFenceLost = errors.New("fence lost: another worker moved the action")
	ErrLeaseHeld = errors.New("lease held by another worker")
	ErrBadMove   = errors.New("not an edge of the state machine")
	ErrExhausted = errors.New("execute attempts exhausted")
)

// Doc is a loosely typed document: step inputs, receipts, observations.
type Doc = map[string]any

// Action is one step of a campaign: the unit that happens exactly once.
type Action struct {
	ID          string    `bson:"_id" json:"id"`
	CampaignID  string    `bson:"campaignId" json:"campaignId"`
	StepID      string    `bson:"stepId" json:"stepId"`
	ItemKey     string    `bson:"itemKey" json:"itemKey,omitempty"`
	Adapter     string    `bson:"adapter" json:"adapter"`
	Operation   string    `bson:"operation" json:"operation"`
	Inputs      Doc       `bson:"inputs,omitempty" json:"inputs,omitempty"`
	OnUnknown   string    `bson:"onUnknown,omitempty" json:"onUnknown,omitempty"`
	State       State     `bson:"state" json:"state"`
	Result      Doc       `bson:"result,omitempty" json:"result,omitempty"`
	Observed    Doc       `bson:"observed,omitempty" json:"observed,omitempty"`
	Adaptation  Doc       `bson:"adaptation,omitempty" json:"adaptation,omitempty"`
	Attempts    int       `bson:"attempts" json:"attempts"`
	LeaseHolder string    `bson:"leaseHolder,omitempty" json:"leaseHolder,omitempty"`
	DeadlineAt  time.Time `bson:"deadlineAt" json:"deadlineAt"`
	History     []Move    `bson:"history" json:"history"`
	CreatedAt   time.Time `bson:"createdAt" json:"createdAt"`
	UpdatedAt   time.Time `bson:"updatedAt" json:"updatedAt"`
	ExpiresAt   time.Time `bson:"expiresAt,omitempty" json:"-"`
}

// Move is one recorded step of an action's history: a transition, a claim or an attempt.
type Move struct {
	From   State     `bson:"from" json:"from"`
	To     State     `bson:"to" json:"to"`
	At     time.Time `bson:"at" json:"at"`
	Worker string    `bson:"worker,omitempty" json:"worker,omitempty"`
	Reason string    `bson:"reason,omitempty" json:"reason,omitempty"`
}

// ActionID derives the action's ID from where it sits, so materializing a step twice yields the same action.
func ActionID(campaignID, stepID, itemKey string) string {
	sum := sha256.Sum256([]byte(campaignID + "\x00" + stepID + "\x00" + itemKey))
	return "act_" + hex.EncodeToString(sum[:6])
}

// Patch is what a transition writes besides the state.
type Patch struct {
	// Worker must hold the lease for every move except one out of Intended, which takes it.
	Worker string
	Reason string
	// Lease is how long the worker holds the action after Intended -> Sent.
	Lease    time.Duration
	Result   Doc
	Observed Doc
	// InTx runs inside the same transaction as the move; an error rolls both back.
	InTx func(ctx context.Context) error
}

// Store is the ledger. Every write is fenced: it applies only if the action
// is still where the caller last saw it.
type Store interface {
	CreateCampaign(ctx context.Context, c Campaign) error
	Campaign(ctx context.Context, id string) (Campaign, error)
	Campaigns(ctx context.Context, sandbox string) ([]Campaign, error)
	// FinishCampaign moves a running campaign to done or failed.
	FinishCampaign(ctx context.Context, id string, status CampaignStatus) error
	SetChaos(ctx context.Context, id string, chaos Chaos) error
	AppendEvent(ctx context.Context, id string, e Event) error

	// EnsureAction inserts a in state Intended unless an action with its ID exists.
	EnsureAction(ctx context.Context, a Action) error
	Action(ctx context.Context, id string) (Action, error)
	Actions(ctx context.Context, campaignID string) ([]Action, error)
	// Due returns in-flight actions whose lease expired before now, oldest first.
	Due(ctx context.Context, now time.Time, limit int) ([]Action, error)

	// Transition is the only write of an action's state.
	Transition(ctx context.Context, id string, from, to State, p Patch) (Action, error)
	// Claim takes the lease on an in-flight action whose lease expired (or is already ours).
	Claim(ctx context.Context, id string, state State, worker string, lease time.Duration) (Action, error)
	// BeginAttempt counts one more execute of a Sent action we hold, refusing past max.
	BeginAttempt(ctx context.Context, id, worker string, maxAttempts int, lease time.Duration) (Action, error)
	// Adapt records proposed verify overrides on an Unknown action we hold.
	Adapt(ctx context.Context, id, worker string, adaptation Doc) (Action, error)
}
