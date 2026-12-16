package recall

import (
	"context"
	"sort"
	"sync"
)

// Memory is an in-process Index that scores every experience.
type Memory struct {
	mu   sync.Mutex
	byID map[string]Experience
}

// NewMemory returns an empty Memory index.
func NewMemory() *Memory { return &Memory{byID: map[string]Experience{}} }

// Search implements Index.
func (m *Memory) Search(_ context.Context, sandbox string, vec []float64, k int) ([]Hit, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var hits []Hit
	for _, e := range m.byID {
		if e.Verified && (e.Sandbox == "" || e.Sandbox == sandbox) {
			hits = append(hits, Hit{Experience: e, Score: score(vec, e.Embedding)})
		}
	}
	sort.Slice(hits, func(i, j int) bool {
		if hits[i].Score != hits[j].Score {
			return hits[i].Score > hits[j].Score
		}
		return hits[i].ID < hits[j].ID
	})
	if len(hits) > k {
		hits = hits[:k]
	}
	return hits, nil
}

// Put implements Index.
func (m *Memory) Put(_ context.Context, e Experience) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.byID[e.ID] = e
	return nil
}

// BySource implements Index.
func (m *Memory) BySource(_ context.Context, source string) (Experience, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, e := range m.byID {
		if e.Source == source {
			return e, nil
		}
	}
	return Experience{}, ErrNotFound
}
