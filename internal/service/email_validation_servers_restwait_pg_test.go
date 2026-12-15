package service_test

// Round 6, F9: a job says it waits for a rest (port_25_stalls, with the time the rest ends) when no server that is switched on can ask and at least one of
// them rests, not only when every one of them does. A server that is blocked next to one at rest can not go on either, and "the checker is stopped" would
// hide the one wait that ends by itself. Real PostgreSQL, the real service and worker, a fake checker per server.

import (
	"testing"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRest_TheJobWaitsForTheRestWhenTheOtherServerIsBlocked(t *testing.T) {
	b := newMultiBed(t, 2, defaultEvSettings())
	b.controlsGood()
	until := b.restNow(1)
	require.NoError(t, b.repo.ForServer(2).SetBlocked(b.ctx, evWS, "the checker refused its token", b.clock.Now()), "server 2 is switched on, and blocked")
	res := b.upload("blocked", mixedPeople(4)...)
	for pass := 0; pass < 3; pass++ {
		b.worker.ProcessWorkspace(b.ctx, b.ws)
		b.clock.Advance(20 * time.Second)
	}
	assert.Zero(t, b.probes[1].count()+b.probes[2].count(), "nobody is asked: one rests, the other is blocked")
	view, err := b.svc.GetJob(b.ctx, evWS, res.JobID)
	require.NoError(t, err)
	assert.Equal(t, domain.EmailValidationWaitingPort25Stalls, view.Job.WaitingReason, "the job waits for the rest, which ends by itself")
	assert.Equal(t, domain.EmailValidationWaitingPort25Stalls, view.Validator.Hold)
	require.NotNil(t, view.Validator.HoldUntil)
	assert.True(t, view.Validator.HoldUntil.Equal(until), "and says when it is tried again: %s vs %s", view.Validator.HoldUntil, until)

	// With the other server able to ask, the job goes on and waits for nothing.
	b2 := newMultiBed(t, 2, defaultEvSettings())
	b2.controlsGood()
	b2.restNow(1)
	res2 := b2.upload("able", mixedPeople(4)...)
	b2.worker.ProcessWorkspace(b2.ctx, b2.ws)
	view2, err := b2.svc.GetJob(b2.ctx, evWS, res2.JobID)
	require.NoError(t, err)
	assert.NotEqual(t, domain.EmailValidationWaitingPort25Stalls, view2.Job.WaitingReason, "server 2 can ask: the job is not waiting for the rest of server 1")
	assert.NotEmpty(t, b2.probes[2].asked)
}
