package model

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"time"
)

//go:embed recordings.json
var recordings []byte

// Shipped returns the replay client over the recordings shipped with the binary.
func Shipped() (*Replay, error) { return NewReplay(recordings) }

// CLI answers through a locally signed-in `claude` command. Recording uses it,
// so making recordings needs no API key.
type CLI struct{ Model string }

// Complete implements Client.
func (c CLI) Complete(ctx context.Context, r Request) (Response, error) {
	model := c.Model
	if model == "" {
		model = DefaultModel
	}
	schema, err := json.Marshal(r.Schema)
	if err != nil {
		return Response{}, fmt.Errorf("%s: schema: %w", r.Task, err)
	}
	out, err := exec.CommandContext(ctx, "claude", "-p", "--output-format", "json", "--no-session-persistence",
		"--tools", "", "--model", model, "--system-prompt", r.System, "--json-schema", string(schema), r.Prompt).Output()
	if err != nil {
		return Response{}, fmt.Errorf("%s: claude: %w", r.Task, err)
	}
	var res struct {
		IsError bool           `json:"is_error"`
		Output  map[string]any `json:"structured_output"`
	}
	if err := json.Unmarshal(out, &res); err != nil {
		return Response{}, fmt.Errorf("%s: claude output: %w", r.Task, err)
	}
	if res.IsError || res.Output == nil {
		return Response{}, errors.New(r.Task + ": claude returned no structured output")
	}
	return Response{Output: res.Output, Source: Live, Model: model}, nil
}

// Recorder passes requests to Client and keeps every answer in Replay.
type Recorder struct {
	Client Client
	Replay *Replay
	Now    func() time.Time
}

// Complete implements Client.
func (r Recorder) Complete(ctx context.Context, req Request) (Response, error) {
	resp, err := r.Client.Complete(ctx, req)
	if err != nil {
		return resp, err
	}
	r.Replay.Add(Recording{Key: Key(req), Task: req.Task, Prompt: req.Prompt, Output: resp.Output, Model: resp.Model, RecordedAt: r.Now()})
	return resp, nil
}
