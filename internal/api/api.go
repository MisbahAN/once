// Package api serves the demo: each visitor gets a sandboxed world and drives
// campaigns through it one worker tick at a time. Nothing here spends money.
package api

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/MisbahAN/once/internal/engine"
	"github.com/MisbahAN/once/internal/ledger"
	"github.com/MisbahAN/once/internal/model"
	"github.com/MisbahAN/once/internal/playbook"
	"github.com/MisbahAN/once/internal/recall"
	"github.com/MisbahAN/once/internal/world"
)

// Config is everything the server needs; main and the Vercel handler build it.
type Config struct {
	Ledger    ledger.Store
	Worlds    world.Store
	Index     recall.Index
	Model     model.Client
	Limiter   Limiter
	Playbooks map[string]*playbook.Playbook
	Now       func() time.Time
	Log       *slog.Logger
	TTL       time.Duration // how long a sandbox and everything in it lives
	Lease     time.Duration // short, so a killed worker's action is taken over within seconds
}

// Limits on what one visitor can do.
const (
	maxBody             = 4 << 10
	requestsPerMinute   = 240
	sandboxesPerHour    = 20
	campaignsPerHour    = 20
	runningPerSandbox   = 2
	tickBudget          = 1 // one action per tick, so a visitor can watch and interfere
)

type server struct{ Config }

// New returns the HTTP handler for /api.
func New(cfg Config) http.Handler {
	s := &server{cfg}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/health", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{"ok": "true"})
	})
	mux.HandleFunc("GET /api/playbooks/{name}", s.getPlaybook)
	mux.HandleFunc("GET /api/sandbox", s.sandboxed(s.getSandbox))
	mux.HandleFunc("POST /api/sandbox/reset", s.sandboxed(s.resetSandbox))
	mux.HandleFunc("GET /api/campaigns", s.sandboxed(s.listCampaigns))
	mux.HandleFunc("POST /api/campaigns", s.sandboxed(s.createCampaign))
	mux.HandleFunc("GET /api/campaigns/{id}", s.sandboxed(s.campaign(s.getCampaign)))
	mux.HandleFunc("POST /api/campaigns/{id}/tick", s.sandboxed(s.campaign(s.tick)))
	mux.HandleFunc("POST /api/campaigns/{id}/chaos", s.sandboxed(s.campaign(s.chaos)))
	mux.HandleFunc("GET /api/campaigns/{id}/retro", s.sandboxed(s.campaign(s.retro)))
	mux.HandleFunc("POST /api/naive", s.sandboxed(s.naive))
	return mux
}

type apiError struct {
	status int
	msg    string
}

func (e apiError) Error() string { return e.msg }

func fail(status int, format string, args ...any) error {
	return apiError{status, fmt.Sprintf(format, args...)}
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// handler is an endpoint that runs inside a visitor's sandbox.
type handler func(w http.ResponseWriter, r *http.Request, sb string) error

const cookieName = "once_sb"

var sandboxID = regexp.MustCompile(`^sb_[0-9a-f]{16}$`)

func newID(prefix string, bytes int) string {
	b := make([]byte, bytes)
	_, _ = rand.Read(b)
	return prefix + hex.EncodeToString(b)
}

// clientIP is the first X-Forwarded-For hop, which Vercel sets, else the peer address.
func clientIP(r *http.Request) string {
	if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
		return strings.TrimSpace(strings.Split(xff, ",")[0])
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

// sandboxed finds or makes the visitor's sandbox, rate limits it, and turns errors into JSON.
func (s *server) sandboxed(h handler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		r.Body = http.MaxBytesReader(w, r.Body, maxBody)
		err := s.serveSandboxed(w, r, h)
		var ae apiError
		switch {
		case err == nil:
		case errors.As(err, &ae):
			writeJSON(w, ae.status, map[string]string{"error": ae.msg})
		case errors.Is(err, errLimited):
			writeJSON(w, http.StatusTooManyRequests, map[string]string{"error": "too many requests; try again in a minute"})
		default:
			s.Log.Error("request failed", "path", r.URL.Path, "err", err)
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "internal error"})
		}
	}
}

func (s *server) serveSandboxed(w http.ResponseWriter, r *http.Request, h handler) error {
	ctx := r.Context()
	sb := ""
	if c, err := r.Cookie(cookieName); err == nil && sandboxID.MatchString(c.Value) {
		sb = c.Value
	}
	if sb != "" {
		if _, err := s.Worlds.Load(ctx, sb); errors.Is(err, world.ErrNoWorld) {
			sb = "" // expired; start over
		} else if err != nil {
			return err
		}
	}
	if sb == "" {
		if err := s.Limiter.Allow(ctx, "ip:"+clientIP(r), sandboxesPerHour, time.Hour); err != nil {
			return err
		}
		sb = newID("sb_", 8)
		if err := s.seed(ctx, sb); err != nil {
			return err
		}
		http.SetCookie(w, &http.Cookie{
			Name: cookieName, Value: sb, Path: "/", MaxAge: int(s.TTL.Seconds()),
			HttpOnly: true, Secure: r.TLS != nil || r.Header.Get("X-Forwarded-Proto") == "https", SameSite: http.SameSiteLaxMode,
		})
	}
	if err := s.Limiter.Allow(ctx, "sb:"+sb, requestsPerMinute, time.Minute); err != nil {
		return err
	}
	return h(w, r, sb)
}

func (s *server) seed(ctx context.Context, sb string) error {
	now := s.Now()
	return s.Worlds.Put(ctx, sb, world.Seed(now), now.Add(s.TTL))
}

// decode reads a small JSON body, rejecting unknown fields.
func decode(r *http.Request, v any) error {
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return fail(http.StatusBadRequest, "bad request body: %v", err)
	}
	return nil
}

// engineFor binds the adapters to one sandbox.
func (s *server) engineFor(sb string, crash func(engine.Point, string, string)) *engine.Engine {
	adapters := world.Env{Store: s.Worlds, Sandbox: sb, Now: s.Now}.Adapters()
	adapters["recall"] = recall.Adapter{Index: s.Index, Embedder: recall.Hashed{}, Now: s.Now, Sandbox: sb, TTL: s.TTL}
	return &engine.Engine{
		Store: s.Ledger, Adapters: adapters, Playbooks: s.Playbooks, Now: s.Now, Lease: s.Lease, Log: s.Log,
		Resolvers: map[string]engine.Resolver{"model_mapping": model.Mapping{Client: s.Model}},
		Crash:     crash,
	}
}
