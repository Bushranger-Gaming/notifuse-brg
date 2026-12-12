package service_test

// Round 6 of the verified upload on real PostgreSQL: what the worker does when one address does
// not answer, when the checker itself is down, when its own gate is full, and what it does with
// the control inbox. The probe is the fixture server of email_validation_pg_test.go.

import (
	"testing"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/service"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func evBrowserSettings() domain.EmailValidationSettings {
	settings := defaultEvSettings()
	settings.Groups = map[string]*domain.EmailValidationGroupSettings{
		domain.EmailValidationGroupMicrosoft: {Method: domain.EmailValidationMethodBrowser},
	}
	return settings
}

// D2: the web lane can ask the control inbox. A Microsoft "invalid" is decided once the port-25
// lane has nothing to do, the inbox is asked in ITS lane's slot, and within its fresh minutes it
// is not asked again.
func TestEmailValidationD2_TheWebLaneAsksTheControlInboxInItsOwnLane(t *testing.T) {
	b := newEvBed(t, "UTC", evBrowserSettings())
	res := b.upload("web invalids", "msinvalid1@hotmail.com", "msinvalid2@hotmail.com")
	b.run(40, 30*time.Second, func() bool { return b.job(res.JobID).State == domain.EmailValidationJobFinished })
	require.Equal(t, domain.EmailValidationJobFinished, b.job(res.JobID).State, "%s", b.log.text())
	for _, email := range []string{"msinvalid1@hotmail.com", "msinvalid2@hotmail.com"} {
		row := b.rowState(res.JobID, email)
		assert.Equal(t, domain.EmailValidationRowRejected, row.State)
		assert.Equal(t, domain.EmailValidationReasonInvalid, row.ReasonCode)
	}
	ask, ok := b.probe.ask("emilyypondd@gmail.com")
	require.True(t, ok, "the control inbox was asked")
	assert.Empty(t, ask.lane, "in the lane of its own group (port 25), not the web lane's")
	assert.Equal(t, 1, b.probe.askedFor("emilyypondd@gmail.com"), "a good answer within its 15 minutes is not asked again")
}

// D2: no slot to ask the control inbox is "could not ask now": it is no answer, it is recorded
// nowhere (not as canary_ok = false) and it counts as no no-answer.
func TestEmailValidationD2_NoSlotForTheControlInboxIsNotAFailedControl(t *testing.T) {
	b := newEvBed(t, "UTC", evBrowserSettings())
	res := b.upload("busy", "msinvalid1@hotmail.com")
	// Another worker's check holds the port-25 lane for ten minutes.
	slot, err := b.repo.AcquireProbeSlot(b.ctx, evWS, domain.EmailValidationSlotRequest{
		Now: b.clock.Now(), Lane: domain.EmailValidationLanePort25, Group: domain.EmailValidationGroupGmail, GroupPace: 60,
		Lease: 10 * time.Minute, Day: "2026-12-12", Token: "other-worker", DontCount: true})
	require.NoError(t, err)
	require.True(t, slot.Acquired)

	b.run(8, 30*time.Second, nil)
	row := b.rowState(res.JobID, "msinvalid1@hotmail.com")
	assert.Equal(t, domain.EmailValidationRowWaiting, row.State, "nothing is decided")
	gate, err := b.repo.GateState(b.ctx, evWS, "2026-12-12")
	require.NoError(t, err)
	assert.Nil(t, gate.CanaryOK, "not asked: nothing recorded")
	assert.Equal(t, 0, gate.NoAnswerStreak, "not asked: not a no-answer")
	assert.Equal(t, 0, b.probe.askedFor("emilyypondd@gmail.com"))

	b.clock.Advance(10 * time.Minute)
	b.run(20, 30*time.Second, func() bool { return b.job(res.JobID).State == domain.EmailValidationJobFinished })
	assert.Equal(t, domain.EmailValidationRowRejected, b.rowState(res.JobID, "msinvalid1@hotmail.com").State)
}

// D3: a safe answer of the control inbox ends the streak of checks without an answer, so after it
// the next address does not cost another control check first.
func TestEmailValidationD3_ASafeControlAnswerResetsTheStreak(t *testing.T) {
	b := newEvBed(t, "UTC", defaultEvSettings())
	for i := 0; i < 5; i++ {
		_, err := b.repo.NoteNoAnswer(b.ctx, evWS, b.clock.Now())
		require.NoError(t, err)
	}
	// An address the checker refuses to answer for (403): the row itself ends no streak.
	b.upload("streak", "forbidden1@example.test")
	b.run(1, 30*time.Second, nil)
	require.Equal(t, 1, b.probe.askedFor("emilyypondd@gmail.com"), "five without an answer: the control inbox first")
	gate, err := b.repo.GateState(b.ctx, evWS, "2026-12-12")
	require.NoError(t, err)
	require.NotNil(t, gate.CanaryOK)
	assert.True(t, *gate.CanaryOK)
	assert.Less(t, gate.NoAnswerStreak, 5, "the control inbox said safe: the streak is over")
}

// D4: a 429 sleeps nowhere. The lane's lease is held until the wait the checker named is over, the
// day's count is given back, the row keeps its place, and a second worker starts no second check
// in the lane before then: the SAME address is the next one asked.
func TestEmailValidationD4_ARateLimitHoldsTheLaneAndSleepsNowhere(t *testing.T) {
	settings := defaultEvSettings()
	settings.DailyCap = 10
	b := newEvBed(t, "UTC", settings)
	second := service.NewEmailValidationWorker(b.svc, b.checker, b.importer, b.log)
	second.SetClock(b.clock.Now)

	res := b.upload("rate limited", "ratelong1@example.test", "safe2@example.test")
	started := time.Now()
	b.worker.ProcessWorkspace(b.ctx, b.ws) // rules stage, then the first probe: answered 429
	b.worker.ProcessWorkspace(b.ctx, b.ws)
	require.Less(t, time.Since(started), 2*time.Second, "no sleep: the 429's three seconds are not waited in the pass")
	require.Equal(t, 1, b.probe.count(), "asked once, answered 429")
	gate, err := b.repo.GateState(b.ctx, evWS, "2026-12-12")
	require.NoError(t, err)
	assert.Equal(t, 0, gate.ProbesToday, "the day's count is given back")
	require.NotNil(t, gate.InFlightUntil)
	assert.WithinDuration(t, b.clock.Now().Add(3*time.Second), *gate.InFlightUntil, time.Second, "the lane is held until the wait is over")
	row := b.rowState(res.JobID, "ratelong1@example.test")
	assert.Equal(t, domain.EmailValidationRowWaiting, row.State)
	assert.Equal(t, 0, row.Attempts, "no try used")

	// Inside the wait neither worker starts a check in the lane.
	b.clock.Advance(1 * time.Second)
	second.ProcessWorkspace(b.ctx, b.ws)
	b.worker.ProcessWorkspace(b.ctx, b.ws)
	assert.Equal(t, 1, b.probe.count(), "no second check in the lane before the wait is over")

	// After it the same address is the next one asked (the second worker takes it, the row of
	// the file that comes later waits behind it).
	b.clock.Advance(3 * time.Second)
	second.ProcessWorkspace(b.ctx, b.ws)
	require.Equal(t, 2, b.probe.count())
	assert.Equal(t, 2, b.probe.askedFor("ratelong1@example.test"), "the same address, not the next of the file")
	assert.Equal(t, 0, b.probe.askedFor("safe2@example.test"))
}

// D5: while zen.spamhaus.org lists the probe's IP no new address is asked, and the status and
// waiting_reason say why; when the list lets go the rows go on.
func TestEmailValidationD5_AListedProbeIPIsNotAskedFrom(t *testing.T) {
	b := newEvBed(t, "UTC", defaultEvSettings())
	b.svc.SetDNSBLResolver(evResolver{
		"2.0.0.127.zen.spamhaus.org":    {"127.0.0.2"},
		"238.64.7.187.zen.spamhaus.org": {"127.0.0.4"}, // the probe's own IP, listed
	})
	res := b.upload("listed", "safe1@gmail.com", "safe2@example.test")
	b.run(10, 20*time.Second, nil)
	assert.Zero(t, b.probe.count(), "not one address was asked while the IP is listed")
	status, err := b.svc.GetJob(b.ctx, evWS, res.JobID)
	require.NoError(t, err)
	assert.Equal(t, domain.EmailValidationWaitingProbeIPListed, status.Job.WaitingReason)
	assert.Equal(t, domain.EmailValidationWaitingProbeIPListed, status.Validator.Hold)
	assert.Nil(t, status.Job.ETA.NextStartAt, "no start is promised while it is listed")

	// The list lets go (its answers are kept for five minutes): the rows go on.
	b.svc.SetDNSBLResolver(&evDNSBL{})
	b.clock.Advance(6 * time.Minute)
	b.run(40, 20*time.Second, func() bool { return b.job(res.JobID).State == domain.EmailValidationJobFinished })
	assert.Equal(t, domain.EmailValidationJobFinished, b.job(res.JobID).State)
	status, err = b.svc.GetJob(b.ctx, evWS, res.JobID)
	require.NoError(t, err)
	assert.Empty(t, status.Validator.Hold)
}

// D5: a control check that failed less than five minutes ago holds every new address back (an
// "invalid" could not be acted on), and after the five minutes the asking goes on.
func TestEmailValidationD5_AFailedControlCheckHoldsFiveMinutes(t *testing.T) {
	settings := defaultEvSettings()
	settings.ControlAddress = "invalid9@example.test" // the control inbox answers invalid
	b := newEvBed(t, "UTC", settings)
	res := b.upload("control", "invalid1@example.test", "safe1@gmail.com", "safe2@example.test")

	b.run(2, 20*time.Second, nil) // the invalid is asked, the control inbox does not answer safe
	require.Equal(t, 1, b.probe.askedFor("invalid1@example.test"))
	require.Equal(t, 1, b.probe.askedFor("invalid9@example.test"))
	failedAt := b.clock.Now()
	asked := b.probe.count()

	for b.clock.Now().Sub(failedAt) < 4*time.Minute {
		b.run(1, 20*time.Second, nil)
	}
	assert.Equal(t, asked, b.probe.count(), "nothing new is asked within the five minutes")
	status, err := b.svc.GetJob(b.ctx, evWS, res.JobID)
	require.NoError(t, err)
	assert.Equal(t, domain.EmailValidationWaitingControlInbox, status.Job.WaitingReason)
	assert.Equal(t, domain.EmailValidationWaitingControlInbox, status.Validator.Hold)
	require.NotNil(t, status.Validator.HoldUntil)
	assert.Nil(t, status.Job.ETA.NextStartAt)

	b.clock.Advance(2 * time.Minute)
	b.run(2, 20*time.Second, nil)
	assert.Greater(t, b.probe.count(), asked, "after the five minutes it asks again")
}
