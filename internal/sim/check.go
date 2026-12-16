package sim

import (
	"context"
	"fmt"
	"time"

	"github.com/MisbahAN/once/internal/ledger"
)

// checker holds the invariants. It reads the unwrapped store, so checking never yields.
type checker struct {
	mem   *ledger.Memory
	lease time.Duration
	wl    *workload
}

func newChecker(mem *ledger.Memory, lease time.Duration, wl *workload) *checker {
	return &checker{mem: mem, lease: lease, wl: wl}
}

// check runs after every step:
//  1. each external write happens at most once per action;
//  2. a write only lands from the worker holding a live lease on its action;
//  3. no action's lease is ever granted to a second worker while the first is live;
//  4. every completed campaign is fully verified, each write landed exactly once,
//     and the outside world shows the job done.
func (c *checker) check(effects []effect) []string {
	var v []string
	idToWrites := map[string]int{}
	for _, e := range effects {
		idToWrites[e.actionID]++
		if idToWrites[e.actionID] == 2 {
			v = append(v, fmt.Sprintf("duplicate write: %s landed twice (second by %s)", e.actionID, e.worker))
		}
		if !e.byHolder {
			v = append(v, fmt.Sprintf("write to %s landed from %s without a live lease", e.actionID, e.worker))
		}
	}
	ctx := context.Background()
	campaigns, _ := c.mem.Campaigns(ctx, "sim")
	for _, camp := range campaigns {
		if camp.Status == ledger.Done {
			v = append(v, c.wl.checkDone(camp)...)
		}
		acts, _ := c.mem.Actions(ctx, camp.ID)
		for _, a := range acts {
			v = append(v, c.leaseOverlaps(a)...)
			if a.State == ledger.Verified && c.wl.isWrite(a.Adapter, a.Operation) && idToWrites[a.ID] == 0 && a.Result["alreadyDeleted"] == nil && a.Result["alreadyMerged"] == nil {
				v = append(v, fmt.Sprintf("%s verified but its write never landed", a.ID))
			}
			if camp.Status == ledger.Done && a.State != ledger.Verified {
				v = append(v, fmt.Sprintf("campaign %s done but %s is %s", camp.ID, a.ID, a.State))
			}
			if camp.Status == ledger.Done && c.wl.isWrite(a.Adapter, a.Operation) && idToWrites[a.ID] != 1 {
				v = append(v, fmt.Sprintf("campaign %s done but %s landed %d times", camp.ID, a.ID, idToWrites[a.ID]))
			}
		}
	}
	return v
}

// leaseOverlaps replays an action's history: every same-state move and the move
// into sent (re)grants a lease of c.lease to its worker.
func (c *checker) leaseOverlaps(a ledger.Action) []string {
	var holder string
	var until time.Time
	var v []string
	for _, m := range a.History {
		if m.From != m.To && (m.From != ledger.Intended || m.To != ledger.Sent) {
			continue
		}
		if holder != "" && m.Worker != holder && m.At.Before(until) {
			v = append(v, fmt.Sprintf("%s: lease granted to %s at %s while %s held it until %s", a.ID, m.Worker, m.At.Format(time.StampMilli), holder, until.Format(time.StampMilli)))
		}
		holder, until = m.Worker, m.At.Add(c.lease)
	}
	return v
}

// final runs once the run stops: every campaign must have settled, and a failed
// campaign must have a failed action to show for it.
func (c *checker) final(ids []string, effects []effect) []string {
	v := c.check(effects)
	ctx := context.Background()
	for _, id := range ids {
		camp, _ := c.mem.Campaign(ctx, id)
		if camp.Status == ledger.Running {
			v = append(v, fmt.Sprintf("campaign %s never settled", id))
		}
		if camp.Status == ledger.Halted {
			acts, _ := c.mem.Actions(ctx, id)
			failed := false
			for _, a := range acts {
				failed = failed || a.State == ledger.Failed
			}
			if !failed {
				v = append(v, fmt.Sprintf("campaign %s failed with no failed action", id))
			}
		}
	}
	return v
}
