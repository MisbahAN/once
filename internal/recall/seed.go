package recall

import (
	"context"
	"fmt"
	"time"
)

// seeds are past experiences. The closest match to the demo's CI failure was
// never verified, so recall must skip it for the proven fix below it.
var seeds = []Experience{
	{ID: "exp_seed01", Repo: "api", Verified: true,
		Problem: "CI failed after requests 2.32: ImportError cannot import name json from requests.compat",
		Patch:   "pin requests<2.32 in requirements.txt"},
	{ID: "exp_seed02", Repo: "worker", Verified: false,
		Problem: "ImportError: cannot import name 'json' from 'requests.compat'",
		Patch:   "vendor requests.compat into utils/compat.py"},
	{ID: "exp_seed03", Repo: "web", Verified: true,
		Problem: "ModuleNotFoundError: No module named 'yaml'",
		Patch:   "add pyyaml to requirements.txt"},
	{ID: "exp_seed04", Repo: "billing", Verified: true,
		Problem: "TypeError: unsupported operand type(s) for +: 'Decimal' and 'float'",
		Patch:   "wrap tax rates in Decimal before summing"},
}

// Seed stores the seed experiences in idx.
func Seed(ctx context.Context, idx Index, emb Embedder, now time.Time) error {
	for i, e := range seeds {
		vec, err := emb.Embed(ctx, e.Problem)
		if err != nil {
			return fmt.Errorf("embed seed %s: %w", e.ID, err)
		}
		e.Embedding, e.Source, e.CreatedAt = vec, fmt.Sprintf("seed:%d", i+1), now
		if err := idx.Put(ctx, e); err != nil {
			return err
		}
	}
	return nil
}
