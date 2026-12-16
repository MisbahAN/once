package api

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"

	"github.com/MisbahAN/once/internal/ledger"
	"github.com/MisbahAN/once/internal/model"
	"github.com/MisbahAN/once/internal/recall"
	"github.com/MisbahAN/once/internal/world"
	"github.com/MisbahAN/once/playbooks"
)

// FromMongo connects to uri and builds a Config on database "once" with
// replayed model answers, so the public site never pays for a model call.
func FromMongo(ctx context.Context, uri string, now func() time.Time, log *slog.Logger) (Config, error) {
	client, err := mongo.Connect(options.Client().ApplyURI(uri).SetBSONOptions(&options.BSONOptions{DefaultDocumentMap: true}))
	if err != nil {
		return Config{}, fmt.Errorf("connect: %w", err)
	}
	db := client.Database("once")
	store := ledger.NewMongo(db, now)
	worlds := world.NewMongo(db)
	idx := recall.NewMongo(db)
	limiter := MongoLimiter{Coll: db.Collection("limits"), Now: now}
	for _, ensure := range []func(context.Context) error{store.EnsureIndexes, worlds.EnsureIndexes, idx.EnsureIndexes, limiter.EnsureIndexes} {
		if err := ensure(ctx); err != nil {
			return Config{}, err
		}
	}
	if _, err := idx.BySource(ctx, "seed:1"); err != nil {
		if err := recall.Seed(ctx, idx, recall.Hashed{}, now()); err != nil {
			return Config{}, err
		}
	}
	pbs, err := playbooks.Load()
	if err != nil {
		return Config{}, err
	}
	replay, err := model.Shipped()
	if err != nil {
		return Config{}, err
	}
	return Config{
		Ledger: store, Worlds: worlds, Index: idx, Model: replay, Limiter: limiter, Playbooks: pbs,
		Now: now, Log: log, TTL: 24 * time.Hour, Lease: 3 * time.Second,
	}, nil
}
