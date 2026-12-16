package engine

import "context"

// Reconcile drives up to limit in-flight actions whose lease expired, through the
// same Drive the runner uses. It returns how many it picked up.
func (e *Engine) Reconcile(ctx context.Context, worker string, limit int) (int, error) {
	due, err := e.Store.Due(ctx, e.Now(), limit)
	if err != nil {
		return 0, err
	}
	for i, a := range due {
		if _, err := e.Drive(ctx, worker, a.ID); err != nil {
			return i, err
		}
	}
	return len(due), nil
}
