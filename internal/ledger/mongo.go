package ledger

import (
	"context"
	"errors"
	"fmt"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
)

// Mongo is the production Store: one document per action, fenced with FindOneAndUpdate.
type Mongo struct {
	client    *mongo.Client
	campaigns *mongo.Collection
	actions   *mongo.Collection
	now       func() time.Time
}

// NewMongo returns a Store over db. Call EnsureIndexes once per deployment.
func NewMongo(db *mongo.Database, now func() time.Time) *Mongo {
	return &Mongo{client: db.Client(), campaigns: db.Collection("campaigns"), actions: db.Collection("actions"), now: now}
}

// EnsureIndexes creates the unique, lookup and TTL indexes the ledger relies on.
func (m *Mongo) EnsureIndexes(ctx context.Context) error {
	ttl := options.Index().SetExpireAfterSeconds(0)
	if _, err := m.actions.Indexes().CreateMany(ctx, []mongo.IndexModel{
		{Keys: bson.D{{Key: "campaignId", Value: 1}, {Key: "stepId", Value: 1}, {Key: "itemKey", Value: 1}}, Options: options.Index().SetUnique(true)},
		{Keys: bson.D{{Key: "state", Value: 1}, {Key: "deadlineAt", Value: 1}}},
		{Keys: bson.D{{Key: "expiresAt", Value: 1}}, Options: ttl},
	}); err != nil {
		return fmt.Errorf("action indexes: %w", err)
	}
	if _, err := m.campaigns.Indexes().CreateMany(ctx, []mongo.IndexModel{
		{Keys: bson.D{{Key: "sandbox", Value: 1}, {Key: "createdAt", Value: 1}}},
		{Keys: bson.D{{Key: "expiresAt", Value: 1}}, Options: ttl},
	}); err != nil {
		return fmt.Errorf("campaign indexes: %w", err)
	}
	return nil
}

var after = options.FindOneAndUpdate().SetReturnDocument(options.After)

// CreateCampaign implements Store.
func (m *Mongo) CreateCampaign(ctx context.Context, c Campaign) error {
	now := m.now()
	c.Status, c.CreatedAt, c.UpdatedAt = Running, now, now
	if c.Events == nil {
		c.Events = []Event{}
	}
	if _, err := m.campaigns.InsertOne(ctx, c); err != nil {
		return fmt.Errorf("create campaign %s: %w", c.ID, err)
	}
	return nil
}

// Campaign implements Store.
func (m *Mongo) Campaign(ctx context.Context, id string) (Campaign, error) {
	var c Campaign
	if err := m.campaigns.FindOne(ctx, bson.M{"_id": id}).Decode(&c); err != nil {
		return Campaign{}, fmt.Errorf("campaign %s: %w", id, notFound(err))
	}
	c.Trigger = normalizeDoc(c.Trigger)
	return c, nil
}

// Campaigns implements Store.
func (m *Mongo) Campaigns(ctx context.Context, sandbox string) ([]Campaign, error) {
	cur, err := m.campaigns.Find(ctx, bson.M{"sandbox": sandbox}, options.Find().SetSort(bson.D{{Key: "createdAt", Value: 1}}))
	if err != nil {
		return nil, fmt.Errorf("campaigns of %s: %w", sandbox, err)
	}
	var out []Campaign
	if err := cur.All(ctx, &out); err != nil {
		return nil, fmt.Errorf("campaigns of %s: %w", sandbox, err)
	}
	for i := range out {
		out[i].Trigger = normalizeDoc(out[i].Trigger)
	}
	return out, nil
}

// FinishCampaign implements Store.
func (m *Mongo) FinishCampaign(ctx context.Context, id string, status CampaignStatus) error {
	res, err := m.campaigns.UpdateOne(ctx, bson.M{"_id": id, "status": Running}, bson.M{"$set": bson.M{"status": status, "updatedAt": m.now()}})
	if err != nil {
		return fmt.Errorf("finish campaign %s: %w", id, err)
	}
	if res.MatchedCount == 0 {
		if _, err := m.Campaign(ctx, id); err != nil {
			return err
		}
		return fmt.Errorf("finish campaign %s: %w", id, ErrFenceLost)
	}
	return nil
}

// SetChaos implements Store.
func (m *Mongo) SetChaos(ctx context.Context, id string, chaos Chaos) error {
	return m.updateCampaign(ctx, id, bson.M{"$set": bson.M{"chaos": chaos, "updatedAt": m.now()}})
}

// AppendEvent implements Store.
func (m *Mongo) AppendEvent(ctx context.Context, id string, e Event) error {
	return m.updateCampaign(ctx, id, bson.M{
		"$push": bson.M{"events": bson.M{"$each": []Event{e}, "$slice": -maxEvents}},
		"$set":  bson.M{"updatedAt": m.now()},
	})
}

func (m *Mongo) updateCampaign(ctx context.Context, id string, update bson.M) error {
	res, err := m.campaigns.UpdateOne(ctx, bson.M{"_id": id}, update)
	if err != nil {
		return fmt.Errorf("update campaign %s: %w", id, err)
	}
	if res.MatchedCount == 0 {
		return fmt.Errorf("campaign %s: %w", id, ErrNotFound)
	}
	return nil
}

// EnsureAction implements Store.
func (m *Mongo) EnsureAction(ctx context.Context, a Action) error {
	now := m.now()
	a.State, a.CreatedAt, a.UpdatedAt = Intended, now, now
	if a.History == nil {
		a.History = []Move{}
	}
	if _, err := m.actions.InsertOne(ctx, a); err != nil && !mongo.IsDuplicateKeyError(err) {
		return fmt.Errorf("ensure action %s: %w", a.ID, err)
	}
	return nil
}

// Action implements Store.
func (m *Mongo) Action(ctx context.Context, id string) (Action, error) {
	return m.decodeOne(m.actions.FindOne(ctx, bson.M{"_id": id}), id)
}

// Actions implements Store.
func (m *Mongo) Actions(ctx context.Context, campaignID string) ([]Action, error) {
	return m.find(ctx, bson.M{"campaignId": campaignID}, options.Find().SetSort(bson.D{{Key: "createdAt", Value: 1}, {Key: "_id", Value: 1}}))
}

// Due implements Store.
func (m *Mongo) Due(ctx context.Context, now time.Time, limit int) ([]Action, error) {
	filter := bson.M{"state": bson.M{"$in": []State{Sent, Receipt, Unknown}}, "deadlineAt": bson.M{"$lt": now}}
	opts := options.Find().SetSort(bson.D{{Key: "deadlineAt", Value: 1}, {Key: "_id", Value: 1}}).SetLimit(int64(limit))
	return m.find(ctx, filter, opts)
}

// Transition implements Store.
func (m *Mongo) Transition(ctx context.Context, id string, from, to State, p Patch) (Action, error) {
	if !CanMove(from, to) {
		return Action{}, fmt.Errorf("%s -> %s: %w", from, to, ErrBadMove)
	}
	now := m.now()
	filter := bson.M{"_id": id, "state": from}
	if from != Intended {
		filter["leaseHolder"] = p.Worker
	}
	set := bson.M{"state": to, "updatedAt": now}
	update := bson.M{"$set": set, "$push": bson.M{"history": Move{From: from, To: to, At: now, Worker: p.Worker, Reason: p.Reason}}}
	if from == Intended && to == Sent {
		set["leaseHolder"], set["deadlineAt"] = p.Worker, now.Add(p.Lease)
		update["$inc"] = bson.M{"attempts": 1}
	}
	if p.Result != nil {
		set["result"] = p.Result
	}
	if p.Observed != nil {
		set["observed"] = p.Observed
	}

	move := func(ctx context.Context) (Action, error) {
		return m.decodeOne(m.actions.FindOneAndUpdate(ctx, filter, update, after), id)
	}
	if p.InTx == nil {
		a, err := move(ctx)
		return a, m.fenceErr(ctx, err, id, from, to)
	}
	sess, err := m.client.StartSession()
	if err != nil {
		return Action{}, fmt.Errorf("start session: %w", err)
	}
	defer sess.EndSession(ctx)
	out, err := sess.WithTransaction(ctx, func(ctx context.Context) (any, error) {
		a, err := move(ctx)
		if err != nil {
			return nil, err
		}
		return a, p.InTx(ctx)
	})
	if err != nil {
		return Action{}, m.fenceErr(ctx, err, id, from, to)
	}
	return out.(Action), nil
}

// fenceErr explains a FindOneAndUpdate that matched nothing: missing, or moved by someone else.
func (m *Mongo) fenceErr(ctx context.Context, err error, id string, from, to State) error {
	if err == nil || !errors.Is(err, ErrNotFound) {
		if err != nil {
			return fmt.Errorf("action %s %s -> %s: %w", id, from, to, err)
		}
		return nil
	}
	if _, getErr := m.Action(ctx, id); getErr != nil {
		return getErr
	}
	return fmt.Errorf("action %s %s -> %s: %w", id, from, to, ErrFenceLost)
}

// Claim implements Store.
func (m *Mongo) Claim(ctx context.Context, id string, state State, worker string, lease time.Duration) (Action, error) {
	if !state.InFlight() {
		return Action{}, fmt.Errorf("claim %s in %s: %w", id, state, ErrFenceLost)
	}
	now := m.now()
	filter := bson.M{"_id": id, "state": state, "$or": bson.A{bson.M{"deadlineAt": bson.M{"$lt": now}}, bson.M{"leaseHolder": worker}}}
	update := bson.M{
		"$set":  bson.M{"leaseHolder": worker, "deadlineAt": now.Add(lease), "updatedAt": now},
		"$push": bson.M{"history": Move{From: state, To: state, At: now, Worker: worker, Reason: "claimed lease"}},
	}
	a, err := m.decodeOne(m.actions.FindOneAndUpdate(ctx, filter, update, after), id)
	if !errors.Is(err, ErrNotFound) {
		return a, err
	}
	cur, err := m.Action(ctx, id)
	if err != nil {
		return Action{}, err
	}
	if cur.State == state {
		return Action{}, fmt.Errorf("claim %s: %w", id, ErrLeaseHeld)
	}
	return Action{}, fmt.Errorf("claim %s in %s: %w", id, state, ErrFenceLost)
}

// BeginAttempt implements Store.
func (m *Mongo) BeginAttempt(ctx context.Context, id, worker string, maxAttempts int, lease time.Duration) (Action, error) {
	now := m.now()
	filter := bson.M{"_id": id, "state": Sent, "leaseHolder": worker, "attempts": bson.M{"$lt": maxAttempts}}
	update := bson.M{
		"$inc":  bson.M{"attempts": 1},
		"$set":  bson.M{"deadlineAt": now.Add(lease), "updatedAt": now},
		"$push": bson.M{"history": Move{From: Sent, To: Sent, At: now, Worker: worker, Reason: "execute attempt"}},
	}
	a, err := m.decodeOne(m.actions.FindOneAndUpdate(ctx, filter, update, after), id)
	if !errors.Is(err, ErrNotFound) {
		return a, err
	}
	cur, err := m.Action(ctx, id)
	if err != nil {
		return Action{}, err
	}
	if cur.State == Sent && cur.LeaseHolder == worker {
		return Action{}, fmt.Errorf("attempt on %s: %w", id, ErrExhausted)
	}
	return Action{}, fmt.Errorf("attempt on %s: %w", id, ErrFenceLost)
}

// Adapt implements Store.
func (m *Mongo) Adapt(ctx context.Context, id, worker string, adaptation Doc) (Action, error) {
	filter := bson.M{"_id": id, "state": Unknown, "leaseHolder": worker}
	update := bson.M{"$set": bson.M{"adaptation": adaptation, "updatedAt": m.now()}}
	a, err := m.decodeOne(m.actions.FindOneAndUpdate(ctx, filter, update, after), id)
	if !errors.Is(err, ErrNotFound) {
		return a, err
	}
	if _, err := m.Action(ctx, id); err != nil {
		return Action{}, err
	}
	return Action{}, fmt.Errorf("adapt %s: %w", id, ErrFenceLost)
}

func (m *Mongo) decodeOne(res *mongo.SingleResult, id string) (Action, error) {
	var a Action
	if err := res.Decode(&a); err != nil {
		return Action{}, fmt.Errorf("action %s: %w", id, notFound(err))
	}
	normalizeAction(&a)
	return a, nil
}

func (m *Mongo) find(ctx context.Context, filter bson.M, opts *options.FindOptionsBuilder) ([]Action, error) {
	cur, err := m.actions.Find(ctx, filter, opts)
	if err != nil {
		return nil, fmt.Errorf("find actions: %w", err)
	}
	var out []Action
	if err := cur.All(ctx, &out); err != nil {
		return nil, fmt.Errorf("decode actions: %w", err)
	}
	for i := range out {
		normalizeAction(&out[i])
	}
	return out, nil
}

func notFound(err error) error {
	if errors.Is(err, mongo.ErrNoDocuments) {
		return ErrNotFound
	}
	return err
}

func normalizeAction(a *Action) {
	a.Inputs, a.Result, a.Observed, a.Adaptation = normalizeDoc(a.Inputs), normalizeDoc(a.Result), normalizeDoc(a.Observed), normalizeDoc(a.Adaptation)
	a.DeadlineAt, a.CreatedAt, a.UpdatedAt = a.DeadlineAt.UTC(), a.CreatedAt.UTC(), a.UpdatedAt.UTC()
}

// normalizeDoc turns driver types (bson.A, bson.M, bson.D, int32) into plain Go values, so callers see what the memory store returns.
func normalizeDoc(d Doc) Doc {
	if d == nil {
		return nil
	}
	out := make(Doc, len(d))
	for k, v := range d {
		out[k] = normalize(v)
	}
	return out
}

func normalize(v any) any {
	switch v := v.(type) {
	case map[string]any:
		return normalizeDoc(v)
	case bson.M:
		return normalizeDoc(Doc(v))
	case bson.D:
		out := make(Doc, len(v))
		for _, e := range v {
			out[e.Key] = normalize(e.Value)
		}
		return out
	case bson.A:
		return normalizeSlice(v)
	case []any:
		return normalizeSlice(v)
	case int32:
		return int(v)
	case int64:
		return int(v)
	case bson.DateTime:
		return v.Time().UTC()
	}
	return v
}

func normalizeSlice(v []any) []any {
	out := make([]any, len(v))
	for i, e := range v {
		out[i] = normalize(e)
	}
	return out
}
