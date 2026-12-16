// Package model asks Claude for structured proposals. The engine never trusts
// them: a proposal only matters if an adapter's Verify confirms it.
package model

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"regexp"
	"time"

	"github.com/MisbahAN/once/internal/ledger"
)

// Request is one structured question. Output must match Schema.
type Request struct {
	Task   string         `json:"task"`
	System string         `json:"system"`
	Prompt string         `json:"prompt"`
	Schema map[string]any `json:"schema"`
}

// Source says where a response came from, so the site can label it.
type Source string

// Response sources.
const (
	Live     Source = "live"
	Recorded Source = "recorded"
)

// Response is the model's structured answer.
type Response struct {
	Output ledger.Doc `json:"output"`
	Source Source     `json:"source"`
	Model  string     `json:"model"`
}

// Client answers requests.
type Client interface {
	Complete(ctx context.Context, r Request) (Response, error)
}

// Errors a client returns instead of an answer.
var (
	ErrNoRecording = errors.New("no recorded response for this request")
	ErrCapReached  = errors.New("daily model call cap reached")
)

// ids are stripped from prompts before keying, so a replay matches any run.
var ids = regexp.MustCompile(`\b(act|exp|camp|sb)_[0-9a-zA-Z]+|\b(run)-[0-9]+`)

// Key identifies a request independently of the run's generated IDs.
func Key(r Request) string {
	schema, _ := json.Marshal(r.Schema) // map keys marshal sorted
	h := sha256.New()
	for _, part := range []string{r.Task, ids.ReplaceAllString(r.System, "$1$2_*"), ids.ReplaceAllString(r.Prompt, "$1$2_*"), string(schema)} {
		h.Write([]byte(part))
		h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil))[:16]
}

// Recording is a saved live response, replayed for free.
type Recording struct {
	Key        string     `json:"key"`
	Task       string     `json:"task"`
	Prompt     string     `json:"prompt"`
	Output     ledger.Doc `json:"output"`
	Model      string     `json:"model"`
	RecordedAt time.Time  `json:"recordedAt"`
}
