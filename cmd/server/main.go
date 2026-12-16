// Command server runs the API locally against MONGODB_URI (default: the compose container).
package main

import (
	"context"
	"log/slog"
	"net/http"
	"os"
	"time"

	"github.com/MisbahAN/once/internal/api"
)

func main() {
	log := slog.New(slog.NewTextHandler(os.Stderr, nil))
	uri := os.Getenv("MONGODB_URI")
	if uri == "" {
		uri = "mongodb://localhost:27017/?directConnection=true"
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	cfg, err := api.FromMongo(ctx, uri, time.Now, log)
	cancel()
	if err != nil {
		log.Error("init", "err", err)
		os.Exit(1)
	}
	addr := "localhost:8080"
	log.Info("listening", "addr", addr)
	srv := &http.Server{Addr: addr, Handler: api.New(cfg), ReadHeaderTimeout: 5 * time.Second}
	if err := srv.ListenAndServe(); err != nil {
		log.Error("serve", "err", err)
		os.Exit(1)
	}
}
