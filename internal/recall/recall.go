// Package recall remembers fixes that were verified to work and finds them again
// by meaning. Only verified experiences are ever recalled.
package recall

import (
	"context"
	"errors"
	"hash/fnv"
	"math"
	"strings"
	"time"
	"unicode"
)

// Experience is one remembered fix.
type Experience struct {
	ID        string    `bson:"_id" json:"id"`
	Problem   string    `bson:"problem" json:"problem"`
	Patch     string    `bson:"patch" json:"patch"`
	Repo      string    `bson:"repo" json:"repo"`
	Source    string    `bson:"source" json:"source"`   // the action that proved it, or "seed:<n>"
	Sandbox   string    `bson:"sandbox" json:"sandbox"` // empty for experiences every sandbox shares
	Verified  bool      `bson:"verified" json:"verified"`
	Embedding []float64 `bson:"embedding" json:"-"`
	CreatedAt time.Time `bson:"createdAt" json:"createdAt"`
	ExpiresAt time.Time `bson:"expiresAt,omitempty" json:"-"` // zero means never
}

// Hit is a recalled experience and its similarity score in [0, 1].
type Hit struct {
	Experience `bson:",inline"`
	Score      float64 `bson:"score" json:"score"`
}

// ErrNotFound means no experience has that source.
var ErrNotFound = errors.New("experience not found")

// Index stores experiences and searches the verified ones by vector.
type Index interface {
	// Search returns up to k verified experiences closest to vec that are shared
	// or belong to sandbox, best first.
	Search(ctx context.Context, sandbox string, vec []float64, k int) ([]Hit, error)
	// Put inserts e, or replaces the experience with the same ID.
	Put(ctx context.Context, e Experience) error
	// BySource returns the experience recorded by source.
	BySource(ctx context.Context, source string) (Experience, error)
}

// Embedder turns text into a unit vector.
type Embedder interface {
	Embed(ctx context.Context, text string) ([]float64, error)
}

// Dims is the length of every embedding.
const Dims = 256

// Hashed embeds text as hashed word and word-pair counts. It needs no network,
// so tests and the public demo cost nothing.
// shortcut: lexical, not semantic; swap in a hosted embedder once paraphrased failures matter.
type Hashed struct{}

// Embed implements Embedder.
func (Hashed) Embed(_ context.Context, text string) ([]float64, error) {
	words := strings.FieldsFunc(strings.ToLower(text), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	})
	vec := make([]float64, Dims)
	for i, w := range words {
		add(vec, w, 1)
		if i > 0 {
			add(vec, words[i-1]+" "+w, 0.5)
		}
	}
	return normalize(vec), nil
}

func add(vec []float64, token string, weight float64) {
	h := fnv.New64a()
	_, _ = h.Write([]byte(token))
	sum := h.Sum64()
	sign := 1.0
	if sum&(1<<63) != 0 {
		sign = -1
	}
	vec[sum%Dims] += sign * weight
}

func normalize(vec []float64) []float64 {
	var norm float64
	for _, v := range vec {
		norm += v * v
	}
	if norm == 0 {
		return vec
	}
	norm = math.Sqrt(norm)
	for i := range vec {
		vec[i] /= norm
	}
	return vec
}

// score maps cosine similarity of unit vectors to [0, 1], the scale Atlas reports.
func score(a, b []float64) float64 {
	var dot float64
	for i := range a {
		if i < len(b) {
			dot += a[i] * b[i]
		}
	}
	return (1 + dot) / 2
}
