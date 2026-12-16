package model

import (
	"context"
	"fmt"
	"sync"
	"time"

	"go.mongodb.org/mongo-driver/v2/bson"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
)

// Cap limits live model calls per UTC day.
type Cap interface {
	Take(ctx context.Context) error
}

func day(t time.Time) string { return t.UTC().Format(time.DateOnly) }

// MemoryCap counts calls in process.
type MemoryCap struct {
	Limit int
	Now   func() time.Time

	mu       sync.Mutex
	dayToUse map[string]int
}

// Take implements Cap.
func (c *MemoryCap) Take(context.Context) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.dayToUse == nil {
		c.dayToUse = map[string]int{}
	}
	d := day(c.Now())
	if c.dayToUse[d] >= c.Limit {
		return ErrCapReached
	}
	c.dayToUse[d]++
	return nil
}

// MongoCap counts calls in a shared collection, so every function instance obeys one cap.
type MongoCap struct {
	Coll  *mongo.Collection
	Limit int
	Now   func() time.Time
}

// Take implements Cap. At the limit the filter stops matching, the upsert
// collides with the day's document, and the call is refused.
func (c MongoCap) Take(ctx context.Context) error {
	if c.Limit <= 0 {
		return ErrCapReached // the first upsert would otherwise insert past a zero limit
	}
	_, err := c.Coll.UpdateOne(ctx,
		bson.D{{Key: "_id", Value: day(c.Now())}, {Key: "n", Value: bson.D{{Key: "$lt", Value: c.Limit}}}},
		bson.D{{Key: "$inc", Value: bson.D{{Key: "n", Value: 1}}}},
		options.UpdateOne().SetUpsert(true))
	if mongo.IsDuplicateKeyError(err) {
		return ErrCapReached
	}
	if err != nil {
		return fmt.Errorf("model cap: %w", err)
	}
	return nil
}
