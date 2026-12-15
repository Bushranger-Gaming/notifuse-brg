package service_test

// Round 6 of the verified upload on real PostgreSQL: what the worker does when one address does
// not answer, when the checker itself is down, when its own gate is full, and what it does with
// the control inbox. The probe is the fixture server of email_validation_pg_test.go.

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/domain/mocks"
	"github.com/Notifuse/notifuse/internal/service"
	"github.com/golang/mock/gomock"
	"github.com/lib/pq"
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
	aRateLimitHoldsTheLane(t)
}

// D4, the clock half: the two passes that meet the 429 take less than two real seconds, so the 429's three
// seconds are not slept in the pass. A wall-clock bound, so it runs alone on request (the cost-tests switch). That
// the lane is held, the count given back and the same address asked again is checked, on the test bed's own
// clock, in TestEmailValidationD4_ARateLimitHoldsTheLaneAndSleepsNowhere.
func TestEmailValidationD4_ARateLimitHoldsTheLaneAndSleepsNowhere_Timing(t *testing.T) {
	requireCostTests(t)
	passes := aRateLimitHoldsTheLane(t)
	t.Logf("the two passes that meet a 429 naming a wait of three seconds took %s of real time (bound: under 2s)", passes)
	require.Less(t, passes, 2*time.Second, "no sleep: the 429's three seconds are not waited in the pass")
}

// aRateLimitHoldsTheLane is the whole of D4: it checks everything D4 pins that is not a real-time bound, and
// returns the real time the two passes that meet the 429 took.
func aRateLimitHoldsTheLane(t *testing.T) time.Duration {
	t.Helper()
	settings := defaultEvSettings()
	settings.DailyCap = 10
	b := newEvBed(t, "UTC", settings)
	second := service.NewEmailValidationWorker(b.svc, b.checker, b.importer, b.log)
	second.SetClock(b.clock.Now)

	res := b.upload("rate limited", "ratelong1@example.test", "safe2@example.test")
	started := time.Now()
	b.worker.ProcessWorkspace(b.ctx, b.ws) // rules stage, then the first probe: answered 429
	b.worker.ProcessWorkspace(b.ctx, b.ws)
	passes := time.Since(started)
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
	return passes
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

func (b *evBed) rowRaw(jobID, email string) (state string, attempts, doubts int, retryAt *time.Time, code string) {
	b.t.Helper()
	var at sql.NullTime
	var reason sql.NullString
	require.NoError(b.t, b.db.QueryRow(`SELECT state, attempts, doubts, retry_at, reason_code FROM email_validation_rows WHERE job_id = $1 AND email = $2`, jobID, email).
		Scan(&state, &attempts, &doubts, &at, &reason))
	if at.Valid {
		t := at.Time
		retryAt = &t
	}
	return state, attempts, doubts, retryAt, reason.String
}

// evAllGroupsSettings asks every group that can be asked. Yahoo cannot be asked at all any more
// (over SMTP it says "exists" to made-up addresses, and a stored smtp of the old settings reads as
// off): its people are added as not checked.
func evAllGroupsSettings() domain.EmailValidationSettings {
	return evBrowserSettings()
}

// D1: ONE address that never gets an answer, first in the file, with people of every provider
// group behind it. Everyone else is reached; that one is asked, goes to retry after the
// integration's wait, is asked once more and ends by its group's unknown policy as "no answer".
func TestEmailValidationD1_OneAddressWithoutAnAnswerStopsNobodyBehindIt(t *testing.T) {
	b := newEvBed(t, "UTC", evAllGroupsSettings())
	others := []string{"safe1@gmail.com", "safe1@icloud.com", "msbrowser1@hotmail.com", "safe1@yahoo.com", "safe1@example.test"}
	res := b.upload("no answer", append([]string{"noanswer1@gmail.com"}, others...)...)
	passed := func() bool {
		n := 0
		for _, e := range others {
			// The Yahoo person is ready at once and joins with the last of the checked ones.
			if state := b.rowState(res.JobID, e).State; state == domain.EmailValidationRowPassed || state == domain.EmailValidationRowApproved {
				n++
			}
		}
		return n == len(others)
	}
	b.run(80, 20*time.Second, passed)
	require.True(t, passed(), "everyone behind the address was reached: %+v", b.job(res.JobID).Counts())
	state, attempts, _, retryAt, _ := b.rowRaw(res.JobID, "noanswer1@gmail.com")
	assert.Equal(t, domain.EmailValidationRowRetry, state, "the first no answer is the row's try: it goes to retry")
	assert.Equal(t, 1, attempts)
	require.NotNil(t, retryAt)
	assert.Equal(t, 1, b.probe.askedFor("noanswer1@gmail.com"), "asked once, not at every slot")
	assert.Equal(t, domain.EmailValidationJobRunning, b.job(res.JobID).State, "a job with a row waiting on a time is not finished")

	// After the integration's wait it is asked once more, and then it ends: no answer.
	b.clock.Advance(31 * time.Minute)
	b.run(20, 20*time.Second, func() bool { return b.job(res.JobID).State == domain.EmailValidationJobFinished })
	state, attempts, _, _, code := b.rowRaw(res.JobID, "noanswer1@gmail.com")
	assert.Equal(t, domain.EmailValidationRowRejected, state)
	assert.Equal(t, domain.EmailValidationReasonNoAnswer, code)
	assert.Equal(t, 2, attempts)
	assert.Equal(t, 2, b.probe.askedFor("noanswer1@gmail.com"), "one try and one retry, no more")
	assert.Equal(t, domain.EmailValidationJobFinished, b.job(res.JobID).State)
	assert.Equal(t, 1, b.job(res.JobID).Counts().Rejected)
}

// D1: an address the checker answered nothing for ends by its group's policy: added as not
// checked where the policy says so.
func TestEmailValidationD1_NoAnswerEndsByTheGroupsPolicy(t *testing.T) {
	settings := defaultEvSettings()
	settings.Groups = map[string]*domain.EmailValidationGroupSettings{
		domain.EmailValidationGroupOther: {UnknownPolicy: domain.EmailValidationUnknownNotChecked},
	}
	b := newEvBed(t, "UTC", settings)
	res := b.upload("policy", "noanswer1@example.test")
	b.run(10, 20*time.Second, nil)
	b.clock.Advance(31 * time.Minute)
	b.run(10, 20*time.Second, func() bool { return b.job(res.JobID).State == domain.EmailValidationJobFinished })
	row := b.rowState(res.JobID, "noanswer1@example.test")
	assert.Equal(t, domain.EmailValidationRowPassed, row.State)
	assert.Equal(t, domain.EmailValidationResultNotChecked, row.Result)
	assert.Equal(t, 2, b.probe.askedFor("noanswer1@example.test"))
}

// D1: a checker that is down or refuses us uses up no row's try and ends no row; the row keeps
// its place and everything goes on by itself when the checker is back.
func TestEmailValidationD1_ADownCheckerUsesNoTryAndEndsNothing(t *testing.T) {
	b, flaky, jobID := evFlakyBed(t)
	for i := 0; i < 20; i++ {
		b.clock.Advance(40 * time.Second)
		b.worker.ProcessWorkspace(b.ctx, b.ws)
	}
	for _, e := range []string{"safe1@example.test", "safe2@example.test", "safe3@example.test", "safe4@example.test"} {
		state, attempts, _, retryAt, _ := b.rowRaw(jobID, e)
		assert.Equal(t, domain.EmailValidationRowWaiting, state)
		assert.Zero(t, attempts, "no try used while the checker is down")
		assert.Nil(t, retryAt)
	}
	flaky.setUp(true)
	b.run(40, 40*time.Second, func() bool { return b.job(jobID).State == domain.EmailValidationJobFinished })
	assert.Equal(t, domain.EmailValidationJobFinished, b.job(jobID).State, "when the checker is back everything goes on by itself")
	assert.Equal(t, 4, b.job(jobID).Counts().Passed)
}

// D1: when the control inbox does not answer safe the checker is not proven good: a check without
// an answer is not the row's try, nothing ends, and when the control inbox is good again it is.
func TestEmailValidationD1_NoAnswerWithoutAProvenCheckerIsNoTry(t *testing.T) {
	settings := defaultEvSettings()
	settings.ControlAddress = "invalid9@example.test"
	b := newEvBed(t, "UTC", settings)
	res := b.upload("unproven", "noanswer1@example.test")
	for i := 0; i < 4; i++ {
		b.run(2, 20*time.Second, nil)
		b.clock.Advance(6 * time.Minute)
	}
	state, attempts, _, _, _ := b.rowRaw(res.JobID, "noanswer1@example.test")
	assert.Equal(t, domain.EmailValidationRowWaiting, state)
	assert.Zero(t, attempts, "the control inbox did not answer safe: no try used, nothing ended")
	assert.GreaterOrEqual(t, b.probe.askedFor("noanswer1@example.test"), 2)

	b.ws.Integrations[0].EmailValidationSettings.ControlAddress = "safe9@example.test"
	b.run(4, 20*time.Second, nil)
	state, attempts, _, _, _ = b.rowRaw(res.JobID, "noanswer1@example.test")
	assert.Equal(t, domain.EmailValidationRowRetry, state, "the checker is proven good: now it is the row's try")
	assert.Equal(t, 1, attempts)
}

// D1: an "invalid" in doubt keeps the row's state and tries, gets a time it is not asked before
// (15 minutes, doubling to at most 6 hours), is never a reject, and the next row of its group goes.
func TestEmailValidationD1_ADoubtedInvalidWaitsOnATimeAndLetsTheNextRowGo(t *testing.T) {
	b := newEvBed(t, "UTC", defaultEvSettings())
	// The block list gives no usable answer: every invalid is in doubt.
	b.svc.SetDNSBLResolver(evResolver{})
	res := b.upload("doubt", "invalid1@example.test", "safe1@example.test")
	b.run(8, 20*time.Second, func() bool {
		return b.rowState(res.JobID, "safe1@example.test").State == domain.EmailValidationRowPassed
	})
	assert.Equal(t, domain.EmailValidationRowPassed, b.rowState(res.JobID, "safe1@example.test").State, "the next row of its group was reached")
	state, attempts, doubts, retryAt, _ := b.rowRaw(res.JobID, "invalid1@example.test")
	assert.Equal(t, domain.EmailValidationRowWaiting, state, "its state is kept")
	assert.Zero(t, attempts, "its tries are kept")
	assert.Equal(t, 1, doubts)
	require.NotNil(t, retryAt)
	assert.WithinDuration(t, b.clock.Now().Add(15*time.Minute), *retryAt, time.Minute)
	assert.Equal(t, 1, b.probe.askedFor("invalid1@example.test"), "not asked at every slot")
	assert.Equal(t, domain.EmailValidationJobRunning, b.job(res.JobID).State, "a row waiting on a time keeps the job open")

	status, err := b.svc.GetJob(b.ctx, evWS, res.JobID)
	require.NoError(t, err)
	assert.Equal(t, domain.EmailValidationWaitingRetry, status.Job.WaitingReason)
	require.NotNil(t, status.Job.ETA)
	require.NotNil(t, status.Job.ETA.NextStartAt)
	assert.WithinDuration(t, *retryAt, *status.Job.ETA.NextStartAt, time.Second, "the next start honours the time")

	// The wait doubles each time, to at most six hours.
	waits := []time.Duration{}
	for i := 0; i < 7; i++ {
		_, _, _, at, _ := b.rowRaw(res.JobID, "invalid1@example.test")
		b.clock.Advance(at.Sub(b.clock.Now()) + time.Second)
		b.run(3, 20*time.Second, nil)
		_, _, d, next, _ := b.rowRaw(res.JobID, "invalid1@example.test")
		require.Equal(t, i+2, d)
		waits = append(waits, next.Sub(b.clock.Now()).Round(10*time.Minute))
	}
	for i, want := range []time.Duration{30, 60, 120, 240, 360, 360, 360} {
		assert.InDelta(t, (want * time.Minute).Minutes(), waits[i].Minutes(), 61, "doubling: wait %d", i+2)
	}
	state, attempts, _, _, _ = b.rowRaw(res.JobID, "invalid1@example.test")
	assert.Equal(t, domain.EmailValidationRowWaiting, state, "never a reject on a doubted answer")
	assert.Zero(t, attempts)

	// The block list answers again: the invalid is acted on.
	b.svc.SetDNSBLResolver(&evDNSBL{})
	b.clock.Advance(7 * time.Hour)
	b.run(6, 20*time.Second, func() bool { return b.job(res.JobID).State == domain.EmailValidationJobFinished })
	assert.Equal(t, domain.EmailValidationRowRejected, b.rowState(res.JobID, "invalid1@example.test").State)
}

// D6: one contact of 500 that the database refuses (a field longer than its column, which
// contact.Validate() lets through) must not hold the other 499. The batch is written again row by
// row under savepoints: the bad one ends rejected with reason code insert_failed, the rest go in,
// every one of them on every list of the job.
func TestEmailValidationD6_OneContactTheDatabaseRefusesDoesNotHoldTheBatch(t *testing.T) {
	b := newEvBed(t, "UTC", defaultEvSettings())
	b.realContacts()
	contacts := make([]*domain.Contact, 500)
	for i := range contacts {
		contacts[i] = &domain.Contact{Email: fmt.Sprintf("delivered-%03d@example.test", i), FirstName: &domain.NullableString{String: "Fine"}}
	}
	long := strings.Repeat("x", 300)
	contacts[137].FirstName = &domain.NullableString{String: long}
	probe := *contacts[137]
	require.NoError(t, probe.Validate(), "contact.Validate() lets the long name through")

	res := b.stage(service.VerifiedStageInput{Name: "one bad", ListIDs: []string{"newsletter", "crosssell"}, Contacts: contacts})
	b.run(30, 10*time.Second, func() bool { return b.job(res.JobID).State == domain.EmailValidationJobFinished })
	job := b.job(res.JobID)
	require.Equal(t, domain.EmailValidationJobFinished, job.State, "the batch is not held by the bad contact: %+v", job.Counts())
	counts := job.Counts()
	assert.Equal(t, 499, counts.Inserted)
	assert.Equal(t, 1, counts.Rejected)
	assert.Equal(t, 500, counts.Total)
	bad := b.rowState(res.JobID, "delivered-137@example.test")
	assert.Equal(t, domain.EmailValidationRowRejected, bad.State)
	assert.Equal(t, domain.EmailValidationReasonInsertFailed, bad.ReasonCode)
	assert.NotContains(t, bad.Reason, long)
	assert.Equal(t, 499, b.count(`SELECT COUNT(*) FROM contacts`))
	assert.Equal(t, 0, b.count(`SELECT COUNT(*) FROM contacts WHERE email = 'delivered-137@example.test'`))
	assert.Equal(t, 499*2, b.count(`SELECT COUNT(*) FROM contact_lists WHERE list_id IN ('newsletter', 'crosssell')`), "everyone inserted is on every list")
	assert.Equal(t, 0, b.count(`SELECT COUNT(*) FROM contact_lists WHERE email = 'delivered-137@example.test'`))
	logs := b.log.text()
	assert.NotContains(t, logs, "delivered-")
	assert.NotContains(t, logs, long)
}

// D6: a fault that is not about a row (a lost connection, or a refusal of every row) still leaves
// the whole batch approved, to be written again.
func TestEmailValidationD6_AFaultThatIsNotAboutTheRowLeavesTheWholeBatchApproved(t *testing.T) {
	for name, fault := range map[string]error{
		"a lost connection":          &pq.Error{Code: "08006"},
		"a plain error":              errors.New("the worker was killed"),
		"every row refused the same": &pq.Error{Code: "22001"},
	} {
		t.Run(name, func(t *testing.T) {
			b := newEvBed(t, "UTC", defaultEvSettings())
			hook := b.realContacts()
			hook.before = func(call int) {}
			hook.fault = fault
			emails := make([]string, 12)
			for i := range emails {
				emails[i] = fmt.Sprintf("delivered-a%02d@example.test", i)
			}
			res := b.stage(service.VerifiedStageInput{Name: "fault", ListIDs: []string{"newsletter"}, Contacts: evContacts("Fine", emails...)})
			b.run(6, 10*time.Second, nil)
			job := b.job(res.JobID)
			assert.Equal(t, 12, job.Approved, "the whole batch stays approved")
			assert.Equal(t, 0, job.Counts().Rejected)
			assert.Equal(t, 0, b.count(`SELECT COUNT(*) FROM contacts`))
			hook.fault = nil
			b.finish(res.JobID)
			assert.Equal(t, 12, b.count(`SELECT COUNT(*) FROM contacts`), "and goes in once the fault is over")
		})
	}
}

// D13: a batch in which every row is refused stays approved only from 10 rows (a fault that hits
// everyone is the batch's). A last batch of two or three, all refused, would stay approved for
// ever and the job would never end: each refused row ends as insert_failed.
func TestEmailValidationD13_AllRefusedKeepsTheBatchApprovedOnlyFromTenRows(t *testing.T) {
	refuse := &pq.Error{Code: "22001"}
	for _, n := range []int{1, 3, 9, 10, 25} {
		t.Run(fmt.Sprintf("%d rows", n), func(t *testing.T) {
			b := newEvBed(t, "UTC", defaultEvSettings())
			hook := b.realContacts()
			hook.fault = refuse
			emails := make([]string, n)
			for i := range emails {
				emails[i] = fmt.Sprintf("delivered-b%02d@example.test", i)
			}
			res := b.stage(service.VerifiedStageInput{Name: "all refused", ListIDs: []string{"newsletter"}, Contacts: evContacts("Fine", emails...)})
			b.run(8, 10*time.Second, nil)
			job := b.job(res.JobID)
			if n < 10 {
				require.Equal(t, domain.EmailValidationJobFinished, job.State, "the job ends: %+v", job.Counts())
				assert.Equal(t, n, job.Counts().Rejected)
				assert.Equal(t, n, job.RejectReasons[domain.EmailValidationReasonInsertFailed])
				assert.Equal(t, 0, job.Approved)
				for _, e := range emails {
					row := b.rowState(res.JobID, e)
					assert.Equal(t, domain.EmailValidationRowRejected, row.State)
					assert.Equal(t, domain.EmailValidationReasonInsertFailed, row.ReasonCode)
				}
				return
			}
			assert.Equal(t, n, job.Approved, "ten rows or more: the batch is the one at fault, every row stays approved")
			assert.Equal(t, 0, job.Counts().Rejected)
			assert.NotEqual(t, domain.EmailValidationJobFinished, job.State)
		})
	}
}

// D14: a control inbox whose provider is switched off or has a pace of 0 (Yahoo ships off, pace 0)
// must still be asked: it gets at least one check a minute and is asked by SMTP over port 25,
// whatever its group's own settings say. Before, it never got a slot, the owed check stayed owed
// and no lane asked anyone: "other" and Microsoft people waited for ever.
func TestEmailValidationD14_ASwitchedOffControlInboxStillGetsItsCheck(t *testing.T) {
	settings := evBrowserSettings()
	settings.ControlAddress = "control1@yahoo.com"
	require.Zero(t, settings.GroupPaceOf(domain.EmailValidationGroupYahoo), "Yahoo's own pace is 0")
	require.Equal(t, domain.EmailValidationMethodOff, settings.MethodOf(domain.EmailValidationGroupYahoo))
	b := newEvBed(t, "UTC", settings)
	res := b.upload("control off", "invalid1@example.test", "safe1@example.test", "msnoanswer1@hotmail.com", "msbrowser1@hotmail.com")
	b.run(900, time.Minute, func() bool { return b.job(res.JobID).State == domain.EmailValidationJobFinished })
	job := b.job(res.JobID)
	require.Equal(t, domain.EmailValidationJobFinished, job.State, "the job ends: %+v", job.Counts())
	assert.Equal(t, domain.EmailValidationRowRejected, b.rowState(res.JobID, "invalid1@example.test").State)
	assert.Equal(t, domain.EmailValidationReasonInvalid, b.rowState(res.JobID, "invalid1@example.test").ReasonCode)
	assert.Equal(t, domain.EmailValidationRowPassed, b.rowState(res.JobID, "msbrowser1@hotmail.com").State)
	noAnswer := b.rowState(res.JobID, "msnoanswer1@hotmail.com")
	assert.Equal(t, domain.EmailValidationRowPassed, noAnswer.State, "Microsoft's policy adds it as not checked after its retry")
	assert.Equal(t, domain.EmailValidationReasonNotChecked, noAnswer.ReasonCode)
	ask, asked := b.probe.ask("control1@yahoo.com")
	require.True(t, asked, "the control inbox was asked")
	assert.Empty(t, ask.lane, "by port 25, never the browser lane")
	assert.Equal(t, "Smtp", ask.hotmail)
}

// D15: when the last people of a group are all really invalid the brake's window never changes
// again, and they were asked every 6 hours for ever. After 6 doubts (about 14 hours) the row ends:
// rejected as in_doubt, never invalid and never added as not checked.
func TestEmailValidationD15_ADoubtedInvalidEndsAfterSixDoubts(t *testing.T) {
	b := newEvBed(t, "UTC", defaultEvSettings())
	emails := make([]string, 60)
	for i := range emails {
		emails[i] = fmt.Sprintf("invalid%02d@gmail.com", i)
	}
	res := b.upload("tail of invalid", emails...)
	b.run(1500, time.Minute, func() bool { return b.job(res.JobID).State == domain.EmailValidationJobFinished })
	job := b.job(res.JobID)
	require.Equal(t, domain.EmailValidationJobFinished, job.State, "the job ends: %+v", job.Counts())
	invalid, inDoubt := 0, 0
	for _, e := range emails {
		state, _, doubts, _, code := b.rowRaw(res.JobID, e)
		assert.Equal(t, domain.EmailValidationRowRejected, state)
		switch code {
		case domain.EmailValidationReasonInvalid:
			invalid++
			assert.Zero(t, doubts, "an invalid acted on was never doubted")
		case domain.EmailValidationReasonInDoubt:
			inDoubt++
			assert.Equal(t, domain.EmailValidationDoubtLimit, doubts)
			assert.Equal(t, domain.EmailValidationInDoubtReason, b.rowState(res.JobID, e).Reason)
			assert.Equal(t, 1+domain.EmailValidationDoubtLimit, b.probe.askedFor(e), "asked once, doubted six times, ended at the seventh asking")
		default:
			t.Errorf("a row ended as %q", code)
		}
	}
	assert.Equal(t, 5, invalid, "the first five fill the window, and each was acted on")
	assert.Equal(t, 55, inDoubt, "the rest could not be confirmed")
	assert.Equal(t, 55, job.RejectReasons[domain.EmailValidationReasonInDoubt])
	assert.Equal(t, 5, job.RejectReasons[domain.EmailValidationReasonInvalid])
	assert.Equal(t, 60, job.Counts().Rejected)
	assert.Empty(t, b.importer.emails(), "nobody is added, as not checked or otherwise")
	// An invalid in doubt is no answer: counted as one, the rows the brake ended would hold it for ever.
	answers, counted, err := b.repo.GroupAnswerWindow(b.ctx, evWS, domain.EmailValidationGroupGmail, domain.EmailValidationBrakeWindow)
	require.NoError(t, err)
	assert.Equal(t, 5, answers, "the window holds the five answers that were acted on")
	assert.Equal(t, 5, counted)
}

// D16: the brake is seen on day one. Status and a job's validator carry `brakes`, one entry per
// provider group whose brake holds right now ({provider_group, invalid, of, since}); the numbers
// are the window's, `since` is when it began to hold and does not move while it holds, and the
// entry goes away when the window recovers. The window is written by the worker alone.
func TestEmailValidationD16_TheBrakeIsSeenWhileItHoldsAndGoesWhenTheWindowRecovers(t *testing.T) {
	b := newEvBed(t, "UTC", defaultEvSettings())
	status := func() *domain.EmailValidationStatus {
		st, err := b.svc.Status(b.ctx, evWS)
		require.NoError(t, err)
		return st
	}
	require.NotNil(t, status().Brakes, "an empty list, never absent")
	assert.Empty(t, status().Brakes)

	res := b.upload("wave", "invalid1@example.test", "invalid2@example.test", "invalid3@example.test", "invalid4@example.test")
	b.run(20, 30*time.Second, func() bool { return b.job(res.JobID).State == domain.EmailValidationJobFinished })
	assert.Empty(t, status().Brakes, "four invalid answers do not hold the brake yet")

	res = b.upload("wave 2", "invalid5@example.test", "invalid6@example.test")
	b.run(20, 30*time.Second, nil)
	require.Equal(t, domain.EmailValidationRowRejected, b.rowState(res.JobID, "invalid5@example.test").State)
	require.Equal(t, domain.EmailValidationRowWaiting, b.rowState(res.JobID, "invalid6@example.test").State, "the sixth is doubted")
	brakes := status().Brakes
	require.Len(t, brakes, 1)
	assert.Equal(t, domain.EmailValidationGroupOther, brakes[0].ProviderGroup)
	assert.Equal(t, 5, brakes[0].Invalid)
	assert.Equal(t, 5, brakes[0].Of)
	began := brakes[0].Since
	assert.False(t, began.IsZero())
	assert.False(t, began.After(b.clock.Now()))
	answers, invalid, err := b.repo.GroupAnswerWindow(b.ctx, evWS, domain.EmailValidationGroupOther, domain.EmailValidationBrakeWindow)
	require.NoError(t, err)
	assert.Equal(t, []int{answers, invalid}, []int{brakes[0].Of, brakes[0].Invalid}, "the numbers are the window's")
	job, err := b.svc.GetJob(b.ctx, evWS, res.JobID)
	require.NoError(t, err)
	assert.Equal(t, brakes, job.Validator.Brakes, "a job's answer carries it too")

	// Good answers come in: the window moves, the brake still holds (5 of 9), `since` stays.
	b.upload("fine 1", "safe1@example.test", "safe2@example.test", "safe3@example.test", "safe4@example.test")
	b.run(40, 30*time.Second, nil)
	brakes = status().Brakes
	require.Len(t, brakes, 1)
	assert.Equal(t, 5, brakes[0].Invalid)
	assert.Equal(t, 9, brakes[0].Of)
	assert.True(t, brakes[0].Since.Equal(began), "since is when it began to hold")

	// More of them: the window recovers and the entry goes away.
	more := make([]string, 12)
	for i := range more {
		more[i] = fmt.Sprintf("safe%d@example.test", 5+i)
	}
	b.upload("fine 2", more...)
	b.run(80, 30*time.Second, nil)
	assert.Empty(t, status().Brakes, "it goes away when the window recovers")
	assert.Equal(t, domain.EmailValidationRowRejected, b.rowState(res.JobID, "invalid6@example.test").State, "and the doubted one is then asked again and ended")
	job, err = b.svc.GetJob(b.ctx, evWS, res.JobID)
	require.NoError(t, err)
	assert.Empty(t, job.Validator.Brakes)
}

// D17: a row that ended as in_doubt does not hold its address: the same person in a second file is
// staged as a new row and checked afresh (an invalid acted on still holds its address). The count
// of such rows is its own line in the job's reject reasons, inside `rejected`.
func TestEmailValidationD17_AnInDoubtPersonCanBeUploadedAgain(t *testing.T) {
	b := newEvBed(t, "UTC", defaultEvSettings())
	first := b.upload("first", "invalid1@example.test", "invalid2@example.test", "invalid3@example.test", "invalid4@example.test",
		"invalid5@example.test", "invalid6@example.test")
	b.run(1500, time.Minute, func() bool { return b.job(first.JobID).State == domain.EmailValidationJobFinished })
	require.Equal(t, domain.EmailValidationJobFinished, b.job(first.JobID).State)
	require.Equal(t, domain.EmailValidationReasonInvalid, b.rowState(first.JobID, "invalid5@example.test").ReasonCode)
	require.Equal(t, domain.EmailValidationReasonInDoubt, b.rowState(first.JobID, "invalid6@example.test").ReasonCode)
	status, err := b.svc.GetJob(b.ctx, evWS, first.JobID)
	require.NoError(t, err)
	assert.Equal(t, 1, status.Job.Rejects[domain.EmailValidationReasonInDoubt], "its own line in the reject reasons")
	assert.Equal(t, 5, status.Job.Rejects[domain.EmailValidationReasonInvalid])
	assert.Equal(t, 6, status.Job.Counts.Rejected, "inside rejected")

	second := b.upload("second", "invalid5@example.test", "invalid6@example.test")
	assert.Equal(t, 1, second.AlreadyInJob, "an invalid that was acted on still holds its address")
	assert.Equal(t, 1, second.NewRows, "an in_doubt person is staged as a new row")
	assert.Equal(t, domain.EmailValidationRowStaged, b.rowState(second.JobID, "invalid6@example.test").State, "and is checked afresh")
	existing, err := b.repo.ExistingUploadAddresses(b.ctx, evWS, []string{"invalid5@example.test", "invalid6@example.test"})
	require.NoError(t, err)
	assert.Contains(t, existing, "invalid5@example.test")
	assert.Contains(t, existing, "invalid6@example.test", "the new row holds it now")
}

// D18: an unknown page is a setting per provider group. no_answer (the default) = one retry, then
// the group's unknown policy as "no answer"; not_checked = one retry, then added as not checked with
// the provider's page named. It covers only the probe's headless trouble: a timeout still follows the
// unknown policy.
func TestEmailValidationD18_TheUnknownPagePolicyDecidesHowAPageTheCheckerDoesNotKnowEnds(t *testing.T) {
	run := func(t *testing.T, policy string) (page, timeout domain.EmailValidationRowView) {
		settings := evBrowserSettings()
		// The group's unknown policy rejects after the retry: what each value does shows.
		settings.Groups[domain.EmailValidationGroupMicrosoft].UnknownPolicy = domain.EmailValidationUnknownRejectAfterRetry
		settings.Groups[domain.EmailValidationGroupMicrosoft].UnknownPagePolicy = policy
		b := newEvBed(t, "UTC", settings)
		res := b.upload("page", "mspage1@hotmail.com", "msnoanswer1@hotmail.com", "msbrowser1@hotmail.com")
		b.run(200, 5*time.Minute, func() bool { return b.job(res.JobID).State == domain.EmailValidationJobFinished })
		require.Equal(t, domain.EmailValidationJobFinished, b.job(res.JobID).State, "%+v", b.job(res.JobID).Counts())
		assert.Equal(t, 2, b.probe.askedFor("mspage1@hotmail.com"), "the try and the one retry")
		assert.Equal(t, domain.EmailValidationRowPassed, b.rowState(res.JobID, "msbrowser1@hotmail.com").State)
		return b.rowState(res.JobID, "mspage1@hotmail.com"), b.rowState(res.JobID, "msnoanswer1@hotmail.com")
	}

	t.Run("no_answer: the group's unknown policy ends it, as no answer", func(t *testing.T) {
		page, timeout := run(t, domain.EmailValidationUnknownPageNoAnswer)
		assert.Equal(t, domain.EmailValidationRowRejected, page.State)
		assert.Equal(t, domain.EmailValidationReasonNoAnswer, page.ReasonCode)
		assert.Equal(t, domain.EmailValidationRowRejected, timeout.State)
		assert.Equal(t, domain.EmailValidationReasonNoAnswer, timeout.ReasonCode)
	})
	t.Run("not_checked: added as not checked, with the page named; a timeout still follows the unknown policy", func(t *testing.T) {
		page, timeout := run(t, domain.EmailValidationUnknownPageNotChecked)
		assert.Equal(t, domain.EmailValidationRowPassed, page.State)
		assert.Equal(t, domain.EmailValidationResultNotChecked, page.Result)
		assert.Equal(t, domain.EmailValidationReasonNotChecked, page.ReasonCode)
		assert.Equal(t, "The provider showed the checker a page it doesn't know", page.Reason)
		assert.Equal(t, domain.EmailValidationRowRejected, timeout.State, "a timeout is not touched by the setting")
		assert.Equal(t, domain.EmailValidationReasonNoAnswer, timeout.ReasonCode)
	})
	t.Run("settings saved before the field behave as no_answer", func(t *testing.T) {
		page, _ := run(t, "")
		assert.Equal(t, domain.EmailValidationRowRejected, page.State)
		assert.Equal(t, domain.EmailValidationReasonNoAnswer, page.ReasonCode)
	})
}

// D21 (a): a row that passed on Monday and turns out on Tuesday to be a contact already takes its -1
// from Monday, the day of its checked_at, not from Tuesday, the day of the insert.
func TestEmailValidationD21a_TheRollUpTakesItsMinusFromTheDayTheRowPassed(t *testing.T) {
	b := newEvBed(t, "UTC", defaultEvSettings())
	hook := b.realContacts()
	hook.fault = errors.New("the database is away") // the row stays approved over the night
	res := b.stage(service.VerifiedStageInput{Name: "overnight", ListIDs: []string{"newsletter"}, Contacts: evContacts("Fine", "safe1@gmail.com")})
	b.run(10, 10*time.Second, nil)
	require.Equal(t, 1, b.job(res.JobID).Approved, "passed on Monday, waiting to be inserted")
	monday := "2026-12-12"
	sum := func(day, outcome string) int {
		return b.count(`SELECT COALESCE(SUM(n), 0) FROM email_validation_daily WHERE day = $1::date AND outcome = $2`, day, outcome)
	}
	require.Equal(t, 1, sum(monday, "safe"))

	b.clock.Advance(34 * time.Hour) // Tuesday afternoon
	b.seedContact("safe1@gmail.com", "Already", "oldlist")
	hook.fault = nil
	b.run(10, 10*time.Second, nil)
	require.Equal(t, domain.EmailValidationRowSkipped, b.rowState(res.JobID, "safe1@gmail.com").State)
	tuesday := "2026-12-13"
	assert.Equal(t, 0, sum(monday, "safe"), "Monday's pass is taken back on Monday")
	assert.Equal(t, 0, sum(tuesday, "safe"), "and Tuesday has no -1 for a pass it never had")
	assert.Equal(t, 1, sum(tuesday, "already_in_crm"))
}

// D21 (b): Test connection holds the lane for a 429's Retry-After like the worker does, and gives the
// call back to the day's count.
func TestEmailValidationD21b_TestConnectionHoldsTheLaneForARateLimit(t *testing.T) {
	b := newEvBed(t, "UTC", defaultEvSettings())
	b.svc.SetTestAddress("ratelong1@example.test") // the stand-in answers 429, Retry-After 3, once
	b.svc.SetClock(func() time.Time { return time.Now() })
	result, err := b.svc.TestConnection(b.ctx, domain.TestEmailValidationRequest{WorkspaceID: evWS, IntegrationID: "ev1"})
	require.NoError(t, err)
	assert.False(t, result.Reachable)
	day := time.Now().UTC().Format("2006-01-02")
	gate, err := b.repo.GateState(b.ctx, evWS, day)
	require.NoError(t, err)
	assert.Equal(t, 0, gate.ProbesToday, "the call is given back")
	require.NotNil(t, gate.InFlightUntil, "the lane is held")
	assert.WithinDuration(t, time.Now().Add(3*time.Second), *gate.InFlightUntil, 2*time.Second, "until the wait the checker named")

	acquire := func(at time.Time, token string) bool {
		slot, err := b.repo.AcquireProbeSlot(b.ctx, evWS, domain.EmailValidationSlotRequest{Now: at, Lane: domain.EmailValidationLanePort25,
			Group: domain.EmailValidationGroupOther, GroupPace: 60, Lease: time.Second, Day: day, Token: token})
		require.NoError(t, err)
		return slot.Acquired
	}
	assert.False(t, acquire(time.Now(), "early"), "nothing starts in the lane before the wait is over")
	assert.True(t, acquire(time.Now().Add(5*time.Second), "after"), "and the lane is free after it")
}

// D21 (c): the day's purge is marked done only after it succeeded: one that failed is tried again by
// the next pass, one that succeeded is not repeated the same day.
func TestEmailValidationD21c_APurgeThatFailedIsTriedAgain(t *testing.T) {
	b := newEvBed(t, "UTC", defaultEvSettings())
	repo := &purgeCountingRepo{EmailValidationRepository: b.repo, failFirst: true}
	svc := service.NewEmailValidationService(evAuth(t), b.wsRepo, repo, nil, b.log)
	svc.SetClock(b.clock.Now)
	svc.SetDNSBLResolver(&evDNSBL{})
	worker := service.NewEmailValidationWorker(svc, b.checker, b.importer, b.log)
	worker.SetClock(b.clock.Now)
	worker.ProcessWorkspace(b.ctx, b.ws)
	assert.EqualValues(t, 1, atomic.LoadInt32(&repo.calls))
	worker.ProcessWorkspace(b.ctx, b.ws)
	assert.EqualValues(t, 2, atomic.LoadInt32(&repo.calls), "the failed purge is tried again by the next pass")
	worker.ProcessWorkspace(b.ctx, b.ws)
	assert.EqualValues(t, 2, atomic.LoadInt32(&repo.calls), "a purge that worked is done for the day")
}

type purgeCountingRepo struct {
	domain.EmailValidationRepository
	failFirst bool
	calls     int32
}

func (r *purgeCountingRepo) Purge(ctx context.Context, workspaceID string, jobsBefore time.Time, rollupBefore string) (int, error) {
	if atomic.AddInt32(&r.calls, 1) == 1 && r.failFirst {
		return 0, errors.New("the purge failed")
	}
	return r.EmailValidationRepository.Purge(ctx, workspaceID, jobsBefore, rollupBefore)
}

func evAuth(t *testing.T) *mocks.MockAuthService {
	t.Helper()
	auth := mocks.NewMockAuthService(gomock.NewController(t))
	auth.EXPECT().AuthenticateUserForWorkspace(gomock.Any(), evWS).
		Return(context.Background(), &domain.User{ID: "u1", Email: "owner@example.test"}, &domain.UserWorkspace{UserID: "u1", WorkspaceID: evWS, Role: "owner"}, nil).AnyTimes()
	return auth
}

// D21 (f): a contact that cannot be turned into JSON is refused at staging as invalid_contact, with no
// value of it in the reason, and does not stage as a row that could never be inserted.
func TestEmailValidationD21f_AContactThatCannotBeWrittenOutIsRefusedAtStaging(t *testing.T) {
	b := newEvBed(t, "UTC", defaultEvSettings())
	bad := &domain.Contact{Email: "unwritable@example.test", CustomJSON1: &domain.NullableJSON{Data: math.NaN()}}
	good := &domain.Contact{Email: "fine1@example.test"}
	res := b.stage(service.VerifiedStageInput{Name: "unwritable", ListIDs: []string{"newsletter"}, Contacts: []*domain.Contact{bad, good}})
	row := b.rowState(res.JobID, "unwritable@example.test")
	assert.Equal(t, domain.EmailValidationRowRejected, row.State)
	assert.Equal(t, domain.EmailValidationReasonInvalidContact, row.ReasonCode)
	assert.NotContains(t, row.Reason, "NaN")
	assert.Equal(t, domain.EmailValidationRowStaged, b.rowState(res.JobID, "fine1@example.test").State)
}

// D22 (a): in a job of kind check an address of a provider the checker does not ask (Yahoo ships
// off) has outcome "not checked" in the feed, the job's rows and the report; in an upload it stays
// "added, not checked".
func TestEmailValidationD22a_ACheckSaysNotCheckedAndAnUploadSaysAddedNotChecked(t *testing.T) {
	b := newEvBed(t, "UTC", defaultEvSettings())
	check := b.check("yahoo check", "someone@yahoo.com", "safe1@gmail.com")
	upload := b.upload("yahoo upload", "someone@yahoo.com")
	b.run(20, 30*time.Second, func() bool {
		return b.job(check.JobID).State == domain.EmailValidationJobFinished && b.job(upload.JobID).State == domain.EmailValidationJobFinished
	})
	outcomeOf := func(rows []domain.EmailValidationRowView, email string) string {
		for _, r := range rows {
			if r.Email == email {
				return r.Outcome
			}
		}
		return "no such row"
	}
	feed, err := b.repo.Feed(b.ctx, evWS, check.JobID, 50)
	require.NoError(t, err)
	assert.Equal(t, "not checked", outcomeOf(feed, "someone@yahoo.com"))
	rows, err := b.svc.JobRows(b.ctx, evWS, check.JobID, 0, 100, nil, nil)
	require.NoError(t, err)
	assert.Equal(t, "not checked", outcomeOf(rows, "someone@yahoo.com"))
	assert.Equal(t, "passed", outcomeOf(rows, "safe1@gmail.com"))
	var report strings.Builder
	_, err = b.svc.Report(b.ctx, evWS, check.JobID, &report)
	require.NoError(t, err)
	assert.Contains(t, report.String(), `someone@yahoo.com,not checked,`)
	assert.NotContains(t, report.String(), "added, not checked")

	uploadRows, err := b.svc.JobRows(b.ctx, evWS, upload.JobID, 0, 100, nil, nil)
	require.NoError(t, err)
	assert.Equal(t, "added, not checked", outcomeOf(uploadRows, "someone@yahoo.com"))
}

// D22 (b): the dry run of a check counts suppressed people too (its staging asks the suppression
// list like an upload's), and the real check leaves the same people alone, counted apart.
func TestEmailValidationD22b_ACheckCountsSuppressedPeopleInItsDryRunAndItsJob(t *testing.T) {
	b := newEvBed(t, "UTC", defaultEvSettings())
	b.exec(`INSERT INTO email_suppressions (email, cause, source) VALUES ('gone1@example.test', 'bounced', 'test')`)
	emails := []string{"gone1@example.test", "safe1@gmail.com", "safe2@gmail.com"}
	dry, err := b.svc.Check(b.ctx, domain.EmailValidationStageRequest{WorkspaceID: evWS, Name: "dry", Emails: emails, DryRun: true})
	require.NoError(t, err)
	assert.Equal(t, 1, dry.Suppressed, "the dry run counts the suppressed person")
	assert.Equal(t, 2, dry.NewRows)
	real := b.check("real", emails...)
	assert.Equal(t, 1, real.Suppressed)
	assert.Equal(t, 2, real.NewRows)
	b.run(20, 30*time.Second, func() bool { return b.job(real.JobID).State == domain.EmailValidationJobFinished })
	counts := b.job(real.JobID).Counts()
	assert.Equal(t, 1, counts.Suppressed)
	assert.Equal(t, 3, counts.Total)
	assert.Equal(t, 2, counts.Passed)
	assert.Equal(t, 0, b.probe.askedFor("gone1@example.test"), "a suppressed person is not asked about")
	row := b.rowState(real.JobID, "gone1@example.test")
	assert.Equal(t, domain.EmailValidationRowSkipped, row.State)
	assert.Equal(t, domain.EmailValidationReasonSuppressed, row.ReasonCode)
	assertJobIdentity(t, b, real.JobID)
}

// D22 (e): daily_cap is null in BOTH answers (the status and a job's validator) when there is none,
// the number when there is one.
func TestEmailValidationD22e_DailyCapIsNullInBothAnswersWhenThereIsNone(t *testing.T) {
	b := newEvBed(t, "UTC", defaultEvSettings())
	res := b.upload("cap", "safe1@gmail.com")
	capOf := func() (status, job string) {
		st, err := b.svc.Status(b.ctx, evWS)
		require.NoError(t, err)
		raw, err := json.Marshal(st)
		require.NoError(t, err)
		js, err := b.svc.GetJob(b.ctx, evWS, res.JobID)
		require.NoError(t, err)
		rawJob, err := json.Marshal(js.Validator)
		require.NoError(t, err)
		pick := func(raw []byte) string {
			var m map[string]json.RawMessage
			require.NoError(t, json.Unmarshal(raw, &m))
			v, present := m["daily_cap"]
			require.True(t, present, "daily_cap is always there")
			return string(v)
		}
		return pick(raw), pick(rawJob)
	}
	status, job := capOf()
	assert.Equal(t, "null", status)
	assert.Equal(t, "null", job)
	b.ws.Integrations[0].EmailValidationSettings.DailyCap = 500
	status, job = capOf()
	assert.Equal(t, "500", status)
	assert.Equal(t, "500", job)
}

// D22 (f): every reason a row carries starts with a capital.
func TestEmailValidationD22f_ReasonsStartWithACapital(t *testing.T) {
	b := newEvBed(t, "UTC", defaultEvSettings())
	b.seedContact("known1@example.test", "Known", "oldlist")
	b.exec(`INSERT INTO email_suppressions (email, cause, source) VALUES ('gone1@example.test', 'bounced', 'test')`)
	bad := &domain.Contact{Email: "unwritable@example.test", CustomJSON1: &domain.NullableJSON{Data: math.NaN()}}
	contacts := []*domain.Contact{bad}
	for _, e := range []string{"someone@yahoo.com", "known1@example.test", "gone1@example.test", "invalid1@example.test", "risky1@example.test", "unknown1@example.test", "noanswer1@gmail.com", "nonsense"} {
		contacts = append(contacts, &domain.Contact{Email: e})
	}
	res := b.stage(service.VerifiedStageInput{Name: "reasons", ListIDs: []string{"newsletter"}, Contacts: contacts})
	b.run(60, time.Hour, func() bool { return b.job(res.JobID).State == domain.EmailValidationJobFinished })
	rows, err := b.repo.ListRows(b.ctx, evWS, res.JobID, 0, 100, nil, nil)
	require.NoError(t, err)
	seen := 0
	for _, row := range rows {
		if row.Reason == "" {
			continue
		}
		seen++
		first, _ := utf8.DecodeRuneInString(row.Reason)
		assert.True(t, unicode.IsUpper(first), "the reason of %s starts with a capital: %q", row.ReasonCode, row.Reason)
	}
	assert.GreaterOrEqual(t, seen, 6, "the mix produced reasons of several kinds")
}
