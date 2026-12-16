package api

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
)

// errLimited means the caller made too many requests in the current window.
var errLimited = errors.New("rate limited")

// Limiter allows at most n calls per key in each fixed window.
type Limiter interface {
	Allow(ctx context.Context, key string, n int, window time.Duration) error
}

func windowKey(key string, now time.Time, window time.Duration) string {
	return fmt.Sprintf("%s@%d", key, now.Unix()/int64(window.Seconds()))
}

// MemoryLimiter counts in process. Fine for one process; use MongoLimiter across instances.
type MemoryLimiter struct {
	Now func() time.Time

	mu         sync.Mutex
	keyToCount map[string]int
}

// Allow implements Limiter.
func (l *MemoryLimiter) Allow(_ context.Context, key string, n int, window time.Duration) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.keyToCount == nil {
		l.keyToCount = map[string]int{}
	}
	k := windowKey(key, l.Now(), window)
	if l.keyToCount[k] >= n {
		return errLimited
	}
	l.keyToCount[k]++
	return nil
}

// MongoLimiter counts in a shared collection, so every function instance sees one count.
type MongoLimiter struct {
	Coll *mongo.Collection
	Now  func() time.Time
}

// EnsureIndexes expires old windows.
func (l MongoLimiter) EnsureIndexes(ctx context.Context) error {
	_, err := l.Coll.Indexes().CreateOne(ctx, mongo.IndexModel{
		Keys: bson.D{{Key: "expiresAt", Value: 1}}, Options: options.Index().SetExpireAfterSeconds(0),
	})
	if err != nil {
		return fmt.Errorf("limits ttl index: %w", err)
	}
	return nil
}

// Allow implements Limiter. At the limit the filter stops matching and the upsert collides.
func (l MongoLimiter) Allow(ctx context.Context, key string, n int, window time.Duration) error {
	now := l.Now()
	_, err := l.Coll.UpdateOne(ctx,
		bson.D{{Key: "_id", Value: windowKey(key, now, window)}, {Key: "n", Value: bson.D{{Key: "$lt", Value: n}}}},
		bson.D{
			{Key: "$inc", Value: bson.D{{Key: "n", Value: 1}}},
			{Key: "$setOnInsert", Value: bson.D{{Key: "expiresAt", Value: now.Add(2 * window)}}},
		},
		options.UpdateOne().SetUpsert(true))
	if mongo.IsDuplicateKeyError(err) {
		return errLimited
	}
	if err != nil {
		return fmt.Errorf("rate limit: %w", err)
	}
	return nil
}
