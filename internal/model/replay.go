package model

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
)

// Replay answers only requests it has recordings for. It never calls out.
type Replay struct{ keyToRecording map[string]Recording }

// NewReplay parses a JSON array of recordings.
func NewReplay(data []byte) (*Replay, error) {
	var recs []Recording
	if err := json.Unmarshal(data, &recs); err != nil {
		return nil, fmt.Errorf("parse recordings: %w", err)
	}
	r := &Replay{keyToRecording: map[string]Recording{}}
	for _, rec := range recs {
		r.keyToRecording[rec.Key] = rec
	}
	return r, nil
}

// Complete implements Client.
func (r *Replay) Complete(_ context.Context, req Request) (Response, error) {
	rec, ok := r.keyToRecording[Key(req)]
	if !ok {
		return Response{}, fmt.Errorf("%s: %w", req.Task, ErrNoRecording)
	}
	return Response{Output: rec.Output, Source: Recorded, Model: rec.Model}, nil
}

// Add stores a recording, replacing any with the same key.
func (r *Replay) Add(rec Recording) { r.keyToRecording[rec.Key] = rec }

// MarshalJSON writes recordings sorted by key, so the file diffs cleanly.
func (r *Replay) MarshalJSON() ([]byte, error) {
	recs := make([]Recording, 0, len(r.keyToRecording))
	for _, k := range slices.Sorted(maps.Keys(r.keyToRecording)) {
		recs = append(recs, r.keyToRecording[k])
	}
	return json.MarshalIndent(recs, "", "  ")
}
