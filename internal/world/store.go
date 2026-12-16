package world

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
)

// ErrNoWorld means the sandbox has no world yet.
var ErrNoWorld = errors.New("no world for this sandbox")

// Store keeps one World per sandbox and updates it atomically.
type Store interface {
	Load(ctx context.Context, sandbox string) (*World, error)
	// Update applies fn to the current world and commits it, retrying on a conflicting write.
	// If fn returns an error nothing is committed.
	Update(ctx context.Context, sandbox string, fn func(w *World) error) error
	// Put replaces the sandbox's world, creating it if needed.
	Put(ctx context.Context, sandbox string, w *World, expiresAt time.Time) error
}

// Memory is an in-process Store for tests and the simulator.
type Memory struct {
	mu             sync.Mutex
	sandboxToWorld map[string][]byte
}

// NewMemory returns an empty Memory store.
func NewMemory() *Memory { return &Memory{sandboxToWorld: map[string][]byte{}} }

// Load implements Store.
func (m *Memory) Load(_ context.Context, sandbox string) (*World, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.decode(sandbox)
}

func (m *Memory) decode(sandbox string) (*World, error) {
	b, ok := m.sandboxToWorld[sandbox]
	if !ok {
		return nil, fmt.Errorf("sandbox %s: %w", sandbox, ErrNoWorld)
	}
	var w World
	if err := json.Unmarshal(b, &w); err != nil {
		return nil, fmt.Errorf("decode world: %w", err)
	}
	return &w, nil
}

// Update implements Store.
func (m *Memory) Update(_ context.Context, sandbox string, fn func(w *World) error) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	w, err := m.decode(sandbox)
	if err != nil {
		return err
	}
	if err := fn(w); err != nil {
		return err
	}
	return m.put(sandbox, w)
}

// Put implements Store.
func (m *Memory) Put(_ context.Context, sandbox string, w *World, _ time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.put(sandbox, w)
}

func (m *Memory) put(sandbox string, w *World) error {
	b, err := json.Marshal(w)
	if err != nil {
		return fmt.Errorf("encode world: %w", err)
	}
	m.sandboxToWorld[sandbox] = b
	return nil
}

// Mongo keeps each world as one document, updated with optimistic concurrency on a version.
type Mongo struct {
	coll *mongo.Collection
}

// NewMongo returns a Store over db's worlds collection.
func NewMongo(db *mongo.Database) *Mongo { return &Mongo{coll: db.Collection("worlds")} }

// EnsureIndexes creates the TTL index that removes abandoned sandboxes.
func (m *Mongo) EnsureIndexes(ctx context.Context) error {
	_, err := m.coll.Indexes().CreateOne(ctx, mongo.IndexModel{Keys: bson.D{{Key: "expiresAt", Value: 1}}, Options: options.Index().SetExpireAfterSeconds(0)})
	if err != nil {
		return fmt.Errorf("world indexes: %w", err)
	}
	return nil
}

type worldDoc struct {
	ID        string    `bson:"_id"`
	World     *World    `bson:"world"`
	Version   int64     `bson:"version"`
	ExpiresAt time.Time `bson:"expiresAt"`
}

// Load implements Store.
func (m *Mongo) Load(ctx context.Context, sandbox string) (*World, error) {
	d, err := m.get(ctx, sandbox)
	if err != nil {
		return nil, err
	}
	return d.World, nil
}

func (m *Mongo) get(ctx context.Context, sandbox string) (worldDoc, error) {
	var d worldDoc
	err := m.coll.FindOne(ctx, bson.M{"_id": sandbox}).Decode(&d)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return d, fmt.Errorf("sandbox %s: %w", sandbox, ErrNoWorld)
	}
	if err != nil {
		return d, fmt.Errorf("load world %s: %w", sandbox, err)
	}
	return d, nil
}

// maxConflicts bounds retries when concurrent writers race on one sandbox.
const maxConflicts = 20

// Update implements Store.
func (m *Mongo) Update(ctx context.Context, sandbox string, fn func(w *World) error) error {
	for range maxConflicts {
		d, err := m.get(ctx, sandbox)
		if err != nil {
			return err
		}
		if err := fn(d.World); err != nil {
			return err
		}
		res, err := m.coll.UpdateOne(ctx, bson.M{"_id": sandbox, "version": d.Version}, bson.M{"$set": bson.M{"world": d.World, "version": d.Version + 1}})
		if err != nil {
			return fmt.Errorf("update world %s: %w", sandbox, err)
		}
		if res.MatchedCount == 1 {
			return nil
		}
	}
	return fmt.Errorf("update world %s: too many concurrent writers", sandbox)
}

// Put implements Store.
func (m *Mongo) Put(ctx context.Context, sandbox string, w *World, expiresAt time.Time) error {
	_, err := m.coll.UpdateOne(ctx, bson.M{"_id": sandbox},
		bson.M{"$set": bson.M{"world": w, "expiresAt": expiresAt}, "$inc": bson.M{"version": 1}},
		options.UpdateOne().SetUpsert(true))
	if err != nil {
		return fmt.Errorf("put world %s: %w", sandbox, err)
	}
	return nil
}
