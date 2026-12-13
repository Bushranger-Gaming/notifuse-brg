package queue

import (
	"context"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
)

// What the tests outside the package (real_day_pg_test.go, which needs the real repositories, and
// they import this package) may do with a worker: run it round by round on a clock of their own.

// RunOnClock puts the worker, its pause and its windows on the clock given. A send that waits for its
// turn lets the time it waits for pass on it (advance), as it would on a clock that runs.
func (w *EmailQueueWorker) RunOnClock(now func() time.Time, advance func(time.Duration)) {
	w.initContexts(context.Background())
	w.now = now
	w.destThrottle.now = now
	w.destThrottle.jitter = func() float64 { return 0 }
	w.destThrottle.sleep = func(ctx context.Context, wait time.Duration) bool {
		advance(wait)
		return ctx.Err() == nil
	}
}

// RunRound is one round over the workspace: every lane's fetch and sends.
func (w *EmailQueueWorker) RunRound(workspace *domain.Workspace) { w.processWorkspace(workspace) }

// ClearBreakers forgets what the circuit breakers have seen: every integration starts closed again.
func (w *EmailQueueWorker) ClearBreakers() { w.circuitBreaker.Clear() }

// CircuitHolds says whether the circuit of the integration is open now, without taking its probe.
func (w *EmailQueueWorker) CircuitHolds(integrationID string) bool {
	held, _ := w.circuitBreaker.Holding(integrationID)
	return held
}
