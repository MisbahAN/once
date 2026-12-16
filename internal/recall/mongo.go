package recall

import (
	"context"
	"errors"
	"fmt"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
)

const vectorIndex = "experience_vector_v2" // bump when the definition changes; Atlas keeps the old one otherwise

// Mongo is an Index backed by Atlas Vector Search, filtered to verified experiences.
type Mongo struct{ coll *mongo.Collection }

// NewMongo uses the experiences collection in db.
func NewMongo(db *mongo.Database) *Mongo { return &Mongo{coll: db.Collection("experiences")} }

// EnsureIndexes creates the source index and the vector search index, then waits
// until the vector index can be queried.
func (m *Mongo) EnsureIndexes(ctx context.Context) error {
	_, err := m.coll.Indexes().CreateOne(ctx, mongo.IndexModel{
		Keys: bson.D{{Key: "source", Value: 1}}, Options: options.Index().SetUnique(true),
	})
	if err != nil {
		return fmt.Errorf("source index: %w", err)
	}
	_, err = m.coll.Indexes().CreateOne(ctx, mongo.IndexModel{
		Keys: bson.D{{Key: "expiresAt", Value: 1}}, Options: options.Index().SetExpireAfterSeconds(0),
	})
	if err != nil {
		return fmt.Errorf("ttl index: %w", err)
	}
	if ready, err := m.vectorReady(ctx); err != nil || ready {
		return err
	}
	def := bson.D{{Key: "fields", Value: bson.A{
		bson.D{{Key: "type", Value: "vector"}, {Key: "path", Value: "embedding"}, {Key: "numDimensions", Value: Dims}, {Key: "similarity", Value: "cosine"}},
		bson.D{{Key: "type", Value: "filter"}, {Key: "path", Value: "verified"}},
		bson.D{{Key: "type", Value: "filter"}, {Key: "path", Value: "sandbox"}},
	}}}
	opts := options.SearchIndexes().SetName(vectorIndex).SetType("vectorSearch")
	if _, err := m.coll.SearchIndexes().CreateOne(ctx, mongo.SearchIndexModel{Definition: def, Options: opts}); err != nil {
		if ready, again := m.vectorReady(ctx); again == nil && ready {
			return nil // another process created it first
		}
		return fmt.Errorf("vector index: %w", err)
	}
	for {
		ready, err := m.vectorReady(ctx)
		if err != nil || ready {
			return err
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("vector index not ready: %w", ctx.Err())
		case <-time.After(500 * time.Millisecond):
		}
	}
}

func (m *Mongo) vectorReady(ctx context.Context) (bool, error) {
	cur, err := m.coll.SearchIndexes().List(ctx, options.SearchIndexes().SetName(vectorIndex))
	if err != nil {
		return false, fmt.Errorf("list search indexes: %w", err)
	}
	var found []struct {
		Queryable bool `bson:"queryable"`
	}
	if err := cur.All(ctx, &found); err != nil {
		return false, fmt.Errorf("list search indexes: %w", err)
	}
	return len(found) > 0 && found[0].Queryable, nil
}

// Search implements Index.
func (m *Mongo) Search(ctx context.Context, sandbox string, vec []float64, k int) ([]Hit, error) {
	pipeline := mongo.Pipeline{
		{{Key: "$vectorSearch", Value: bson.D{
			{Key: "index", Value: vectorIndex}, {Key: "path", Value: "embedding"}, {Key: "queryVector", Value: vec},
			{Key: "numCandidates", Value: 20 * k}, {Key: "limit", Value: k},
			{Key: "filter", Value: bson.D{{Key: "verified", Value: true}, {Key: "sandbox", Value: bson.D{{Key: "$in", Value: bson.A{"", sandbox}}}}}},
		}}},
		{{Key: "$set", Value: bson.D{{Key: "score", Value: bson.D{{Key: "$meta", Value: "vectorSearchScore"}}}}}},
	}
	cur, err := m.coll.Aggregate(ctx, pipeline)
	if err != nil {
		return nil, fmt.Errorf("vector search: %w", err)
	}
	var hits []Hit
	if err := cur.All(ctx, &hits); err != nil {
		return nil, fmt.Errorf("vector search: %w", err)
	}
	return hits, nil
}

// Put implements Index. Inside a ledger transaction, ctx carries its session.
func (m *Mongo) Put(ctx context.Context, e Experience) error {
	_, err := m.coll.ReplaceOne(ctx, bson.D{{Key: "_id", Value: e.ID}}, e, options.Replace().SetUpsert(true))
	if err != nil {
		return fmt.Errorf("put experience %s: %w", e.ID, err)
	}
	return nil
}

// BySource implements Index.
func (m *Mongo) BySource(ctx context.Context, source string) (Experience, error) {
	var e Experience
	err := m.coll.FindOne(ctx, bson.D{{Key: "source", Value: source}}).Decode(&e)
	if errors.Is(err, mongo.ErrNoDocuments) {
		return Experience{}, ErrNotFound
	}
	if err != nil {
		return Experience{}, fmt.Errorf("experience by source %s: %w", source, err)
	}
	return e, nil
}
