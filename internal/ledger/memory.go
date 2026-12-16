package ledger

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"sync"
	"time"
)

// Memory is an in-process Store with the same fencing as Mongo. The simulator runs on it.
type Memory struct {
	now func() time.Time

	mu            sync.Mutex
	idToCampaign  map[string]*Campaign
	idToAction    map[string]*Action
	actionsByCamp map[string][]string
}

// NewMemory returns an empty Store reading time from now.
func NewMemory(now func() time.Time) *Memory {
	return &Memory{
		now:           now,
		idToCampaign:  map[string]*Campaign{},
		idToAction:    map[string]*Action{},
		actionsByCamp: map[string][]string{},
	}
}

// CreateCampaign implements Store.
func (m *Memory) CreateCampaign(_ context.Context, c Campaign) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.idToCampaign[c.ID]; ok {
		return fmt.Errorf("campaign %s exists", c.ID)
	}
	now := m.now()
	c.Status, c.CreatedAt, c.UpdatedAt = Running, now, now
	c.Trigger = copyDoc(c.Trigger)
	m.idToCampaign[c.ID] = &c
	return nil
}

// Campaign implements Store.
func (m *Memory) Campaign(_ context.Context, id string) (Campaign, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	c, ok := m.idToCampaign[id]
	if !ok {
		return Campaign{}, fmt.Errorf("campaign %s: %w", id, ErrNotFound)
	}
	return copyCampaign(c), nil
}

// Campaigns implements Store.
func (m *Memory) Campaigns(_ context.Context, sandbox string) ([]Campaign, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []Campaign
	for _, c := range m.idToCampaign {
		if c.Sandbox == sandbox {
			out = append(out, copyCampaign(c))
		}
	}
	slices.SortFunc(out, func(a, b Campaign) int {
		if c := a.CreatedAt.Compare(b.CreatedAt); c != 0 {
			return c
		}
		return cmp.Compare(a.ID, b.ID)
	})
	return out, nil
}

// FinishCampaign implements Store.
func (m *Memory) FinishCampaign(_ context.Context, id string, status CampaignStatus) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	c, ok := m.idToCampaign[id]
	if !ok {
		return fmt.Errorf("campaign %s: %w", id, ErrNotFound)
	}
	if c.Status != Running {
		return fmt.Errorf("campaign %s is %s: %w", id, c.Status, ErrFenceLost)
	}
	c.Status, c.UpdatedAt = status, m.now()
	return nil
}

// SetChaos implements Store.
func (m *Memory) SetChaos(_ context.Context, id string, chaos Chaos) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	c, ok := m.idToCampaign[id]
	if !ok {
		return fmt.Errorf("campaign %s: %w", id, ErrNotFound)
	}
	c.Chaos, c.UpdatedAt = chaos, m.now()
	return nil
}

// AppendEvent implements Store.
func (m *Memory) AppendEvent(_ context.Context, id string, e Event) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	c, ok := m.idToCampaign[id]
	if !ok {
		return fmt.Errorf("campaign %s: %w", id, ErrNotFound)
	}
	c.Events = append(c.Events, e)
	if len(c.Events) > maxEvents {
		c.Events = c.Events[len(c.Events)-maxEvents:]
	}
	c.UpdatedAt = m.now()
	return nil
}

// EnsureAction implements Store.
func (m *Memory) EnsureAction(_ context.Context, a Action) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.idToAction[a.ID]; ok {
		return nil
	}
	now := m.now()
	a.State, a.CreatedAt, a.UpdatedAt = Intended, now, now
	a.Inputs = copyDoc(a.Inputs)
	m.idToAction[a.ID] = &a
	m.actionsByCamp[a.CampaignID] = append(m.actionsByCamp[a.CampaignID], a.ID)
	return nil
}

// Action implements Store.
func (m *Memory) Action(_ context.Context, id string) (Action, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	a, ok := m.idToAction[id]
	if !ok {
		return Action{}, fmt.Errorf("action %s: %w", id, ErrNotFound)
	}
	return copyAction(a), nil
}

// Actions implements Store.
func (m *Memory) Actions(_ context.Context, campaignID string) ([]Action, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	ids := m.actionsByCamp[campaignID]
	out := make([]Action, 0, len(ids))
	for _, id := range ids {
		out = append(out, copyAction(m.idToAction[id]))
	}
	return out, nil
}

// Due implements Store.
func (m *Memory) Due(_ context.Context, now time.Time, limit int) ([]Action, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []Action
	for _, a := range m.idToAction {
		if a.State.InFlight() && a.DeadlineAt.Before(now) {
			out = append(out, copyAction(a))
		}
	}
	slices.SortFunc(out, func(a, b Action) int {
		if c := a.DeadlineAt.Compare(b.DeadlineAt); c != 0 {
			return c
		}
		return cmp.Compare(a.ID, b.ID)
	})
	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

// Transition implements Store.
func (m *Memory) Transition(ctx context.Context, id string, from, to State, p Patch) (Action, error) {
	if !CanMove(from, to) {
		return Action{}, fmt.Errorf("%s -> %s: %w", from, to, ErrBadMove)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	a, ok := m.idToAction[id]
	if !ok {
		return Action{}, fmt.Errorf("action %s: %w", id, ErrNotFound)
	}
	if a.State != from || (from != Intended && a.LeaseHolder != p.Worker) {
		return Action{}, fmt.Errorf("action %s %s -> %s: %w", id, from, to, ErrFenceLost)
	}
	if p.InTx != nil {
		if err := p.InTx(ctx); err != nil {
			return Action{}, fmt.Errorf("action %s %s -> %s: %w", id, from, to, err)
		}
	}
	now := m.now()
	if from == Intended && to == Sent {
		a.LeaseHolder, a.DeadlineAt = p.Worker, now.Add(p.Lease)
		a.Attempts++
	}
	a.State = to
	if p.Result != nil {
		a.Result = copyDoc(p.Result)
	}
	if p.Observed != nil {
		a.Observed = copyDoc(p.Observed)
	}
	a.History = append(a.History, Move{From: from, To: to, At: now, Worker: p.Worker, Reason: p.Reason})
	a.UpdatedAt = now
	return copyAction(a), nil
}

// Claim implements Store.
func (m *Memory) Claim(_ context.Context, id string, state State, worker string, lease time.Duration) (Action, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	a, ok := m.idToAction[id]
	if !ok {
		return Action{}, fmt.Errorf("action %s: %w", id, ErrNotFound)
	}
	now := m.now()
	if a.State != state || !state.InFlight() {
		return Action{}, fmt.Errorf("claim %s in %s: %w", id, state, ErrFenceLost)
	}
	if a.LeaseHolder != worker && !a.DeadlineAt.Before(now) {
		return Action{}, fmt.Errorf("claim %s: %w", id, ErrLeaseHeld)
	}
	a.LeaseHolder, a.DeadlineAt, a.UpdatedAt = worker, now.Add(lease), now
	a.History = append(a.History, Move{From: state, To: state, At: now, Worker: worker, Reason: "claimed lease"})
	return copyAction(a), nil
}

// BeginAttempt implements Store.
func (m *Memory) BeginAttempt(_ context.Context, id, worker string, maxAttempts int, lease time.Duration) (Action, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	a, ok := m.idToAction[id]
	if !ok {
		return Action{}, fmt.Errorf("action %s: %w", id, ErrNotFound)
	}
	if a.State != Sent || a.LeaseHolder != worker {
		return Action{}, fmt.Errorf("attempt on %s: %w", id, ErrFenceLost)
	}
	if a.Attempts >= maxAttempts {
		return Action{}, fmt.Errorf("attempt on %s: %w", id, ErrExhausted)
	}
	now := m.now()
	a.Attempts++
	a.DeadlineAt, a.UpdatedAt = now.Add(lease), now
	a.History = append(a.History, Move{From: Sent, To: Sent, At: now, Worker: worker, Reason: fmt.Sprintf("execute attempt %d", a.Attempts)})
	return copyAction(a), nil
}

// Adapt implements Store.
func (m *Memory) Adapt(_ context.Context, id, worker string, adaptation Doc) (Action, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	a, ok := m.idToAction[id]
	if !ok {
		return Action{}, fmt.Errorf("action %s: %w", id, ErrNotFound)
	}
	if a.State != Unknown || a.LeaseHolder != worker {
		return Action{}, fmt.Errorf("adapt %s: %w", id, ErrFenceLost)
	}
	a.Adaptation, a.UpdatedAt = copyDoc(adaptation), m.now()
	return copyAction(a), nil
}

func copyAction(a *Action) Action {
	c := *a
	c.Inputs, c.Result, c.Observed, c.Adaptation = copyDoc(a.Inputs), copyDoc(a.Result), copyDoc(a.Observed), copyDoc(a.Adaptation)
	c.History = slices.Clone(a.History)
	return c
}

func copyCampaign(c *Campaign) Campaign {
	out := *c
	out.Trigger = copyDoc(c.Trigger)
	out.Events = slices.Clone(c.Events)
	return out
}

func copyDoc(d Doc) Doc {
	if d == nil {
		return nil
	}
	out := make(Doc, len(d))
	for k, v := range d {
		out[k] = copyValue(v)
	}
	return out
}

func copyValue(v any) any {
	switch v := v.(type) {
	case map[string]any:
		return copyDoc(v)
	case []any:
		out := make([]any, len(v))
		for i, e := range v {
			out[i] = copyValue(e)
		}
		return out
	}
	return v
}
