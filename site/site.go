// Package site exposes the API handler outside internal/, because Vercel builds
// api/index.go as its own module, which may not import internal packages.
package site

import (
	"context"
	"log/slog"
	"net/http"
	"time"

	"github.com/MisbahAN/once/internal/api"
)

// Handler connects to MongoDB at uri and returns the /api handler.
func Handler(ctx context.Context, uri string, now func() time.Time, log *slog.Logger) (http.Handler, error) {
	cfg, err := api.FromMongo(ctx, uri, now, log)
	if err != nil {
		return nil, err
	}
	return api.New(cfg), nil
}
