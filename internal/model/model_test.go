package model

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/anthropics/anthropic-sdk-go/v2"
	"github.com/anthropics/anthropic-sdk-go/v2/option"

	"github.com/MisbahAN/once/internal/mongotest"
)

var (
	ctx = context.Background()
	t0  = time.Date(2026, 3, 1, 23, 59, 0, 0, time.UTC)
	req = Request{
		Task:   "ci_mapping",
		System: "Map the CI field.",
		Prompt: "action act_3f2a9c01beef saw run {conclusion: success} in camp_x1",
		Schema: map[string]any{"type": "object", "properties": map[string]any{"field": map[string]any{"type": "string"}}},
	}
)

func TestKeyIgnoresGeneratedIDs(t *testing.T) {
	other := req
	other.Prompt = "action act_0000aaaa1111 saw run {conclusion: success} in camp_y9"
	if Key(req) != Key(other) {
		t.Fatal("same request with different IDs should share a key")
	}
	for _, change := range []func(*Request){
		func(r *Request) { r.Task = "retro" },
		func(r *Request) { r.Prompt += " more" },
		func(r *Request) { r.System = "other" },
		func(r *Request) { r.Schema = map[string]any{"type": "string"} },
	} {
		changed := req
		change(&changed)
		if Key(changed) == Key(req) {
			t.Fatalf("changed request kept key: %+v", changed)
		}
	}
}

func TestReplay(t *testing.T) {
	r, err := NewReplay([]byte("[]"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.Complete(ctx, req); !errors.Is(err, ErrNoRecording) {
		t.Fatalf("empty replay: %v", err)
	}
	r.Add(Recording{Key: Key(req), Task: req.Task, Output: map[string]any{"field": "conclusion"}, Model: DefaultModel})
	data, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	again, err := NewReplay(data)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := again.Complete(ctx, req)
	if err != nil || resp.Output["field"] != "conclusion" || resp.Source != Recorded {
		t.Fatalf("replayed %+v %v", resp, err)
	}
	if _, err := NewReplay([]byte("{")); err == nil {
		t.Fatal("bad JSON accepted")
	}
}

// fakeAPI answers the Messages API locally and records what it was sent.
func fakeAPI(t *testing.T, stop, text string) (*httptest.Server, *atomic.Int32, *map[string]any) {
	t.Helper()
	var calls atomic.Int32
	var mu sync.Mutex
	got := map[string]any{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		_ = json.Unmarshal(body, &got)
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id": "msg_1", "type": "message", "role": "assistant", "model": DefaultModel,
			"stop_reason": stop, "content": []map[string]any{{"type": "text", "text": text}},
			"usage": map[string]any{"input_tokens": 1, "output_tokens": 1},
		})
	}))
	t.Cleanup(srv.Close)
	return srv, &calls, &got
}

func claude(srv *httptest.Server, limit int) Claude {
	api := anthropic.NewClient(option.WithBaseURL(srv.URL), option.WithAPIKey("test"), option.WithMaxRetries(0))
	return Claude{API: api, Cap: &MemoryCap{Limit: limit, Now: func() time.Time { return t0 }}}
}

func TestClaudeSendsSchemaAndParsesOutput(t *testing.T) {
	srv, _, got := fakeAPI(t, "end_turn", `{"field":"conclusion"}`)
	resp, err := claude(srv, 5).Complete(ctx, req)
	if err != nil || resp.Output["field"] != "conclusion" || resp.Source != Live {
		t.Fatalf("live %+v %v", resp, err)
	}
	sent := *got
	format, _ := sent["output_config"].(map[string]any)["format"].(map[string]any)
	if sent["model"] != DefaultModel || format["type"] != "json_schema" || sent["fallbacks"] != "default" {
		t.Fatalf("request %v", sent)
	}
}

func TestClaudeRejectsRefusalAndBadJSON(t *testing.T) {
	for stop, text := range map[string]string{"refusal": "", "end_turn": "not json"} {
		srv, _, _ := fakeAPI(t, stop, text)
		if _, err := claude(srv, 5).Complete(ctx, req); err == nil {
			t.Errorf("%s %q: want error", stop, text)
		}
	}
}

func TestClaudeStopsAtCap(t *testing.T) {
	srv, calls, _ := fakeAPI(t, "end_turn", `{}`)
	c := claude(srv, 2)
	for range 2 {
		if _, err := c.Complete(ctx, req); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := c.Complete(ctx, req); !errors.Is(err, ErrCapReached) {
		t.Fatalf("third call: %v", err)
	}
	if calls.Load() != 2 {
		t.Fatalf("API called %d times past the cap", calls.Load())
	}
}

func TestMemoryCapResetsDaily(t *testing.T) {
	now := t0
	c := &MemoryCap{Limit: 1, Now: func() time.Time { return now }}
	if c.Take(ctx) != nil || !errors.Is(c.Take(ctx), ErrCapReached) {
		t.Fatal("limit 1 not enforced")
	}
	now = now.Add(time.Minute) // past midnight UTC
	if err := c.Take(ctx); err != nil {
		t.Fatalf("new day: %v", err)
	}
}

func TestMongoCap(t *testing.T) {
	coll := mongotest.DB(t).Collection("model_calls")
	now := t0
	c := MongoCap{Coll: coll, Limit: 5, Now: func() time.Time { return now }}
	var ok atomic.Int32
	var wg sync.WaitGroup
	for range 20 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			switch err := c.Take(ctx); {
			case err == nil:
				ok.Add(1)
			case !errors.Is(err, ErrCapReached):
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if ok.Load() != 5 {
		t.Fatalf("%d calls allowed, want 5", ok.Load())
	}
	now = now.Add(time.Minute)
	if err := c.Take(ctx); err != nil {
		t.Fatalf("new day: %v", err)
	}
	if err := (MongoCap{Coll: coll, Now: c.Now}).Take(ctx); !errors.Is(err, ErrCapReached) {
		t.Fatalf("zero limit: %v", err)
	}
}
