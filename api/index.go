// Package handler is the Vercel Go function behind every /api route.
package handler

import (
	"context"
	"log/slog"
	"net/http"
	"os"
	"sync"
	"time"

	"github.com/MisbahAN/once/internal/api"
)

var (
	once    sync.Once
	served  http.Handler
	initErr error
)

// Handler serves /api. The Mongo connection is made once per warm instance.
func Handler(w http.ResponseWriter, r *http.Request) {
	once.Do(func() {
		log := slog.New(slog.NewJSONHandler(os.Stderr, nil))
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		cfg, err := api.FromMongo(ctx, os.Getenv("MONGODB_URI"), time.Now, log)
		if err != nil {
			initErr = err
			log.Error("init", "err", err)
			return
		}
		served = api.New(cfg)
	})
	if initErr != nil {
		http.Error(w, `{"error":"service unavailable"}`, http.StatusServiceUnavailable)
		return
	}
	served.ServeHTTP(w, r)
}
