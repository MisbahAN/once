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
	mu     sync.Mutex
	served http.Handler
)

// handler connects once per warm instance. A failed connect is retried on the next request.
func handler() (http.Handler, error) {
	mu.Lock()
	defer mu.Unlock()
	if served != nil {
		return served, nil
	}
	log := slog.New(slog.NewJSONHandler(os.Stderr, nil))
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	h, err := site.Handler(ctx, os.Getenv("MONGODB_URI"), time.Now, log)
	if err != nil {
		log.Error("init", "err", err)
		return nil, err
	}
	served = h
	return h, nil
}

// Handler serves /api.
func Handler(w http.ResponseWriter, r *http.Request) {
	h, err := handler()
	if err != nil {
		w.Header().Set("Content-Type", "application/json")
		http.Error(w, `{"error":"service unavailable"}`, http.StatusServiceUnavailable)
		return
	}
	h.ServeHTTP(w, r)
}
