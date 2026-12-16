// Package handler is the Vercel Go function behind every /api route.
package handler

import (
	"context"
	"log/slog"
	"net/http"
	"os"
	"sync"
	"time"

	"github.com/MisbahAN/once/site"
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
		served, initErr = site.Handler(ctx, os.Getenv("MONGODB_URI"), time.Now, log)
		if initErr != nil {
			log.Error("init", "err", initErr)
		}
	})
	if initErr != nil {
		http.Error(w, `{"error":"service unavailable"}`, http.StatusServiceUnavailable)
		return
	}
	served.ServeHTTP(w, r)
}
