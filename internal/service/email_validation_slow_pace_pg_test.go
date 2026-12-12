package service_test

// A provider asked less than once a minute, on real PostgreSQL with the fixture checker.

import (
	"fmt"
	"testing"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/service"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func evSlowMicrosoft(seconds int) domain.EmailValidationSettings {
	settings := evBrowserSettings()
	settings.Groups[domain.EmailValidationGroupMicrosoft].PacePerMinute = 5
	settings.Groups[domain.EmailValidationGroupMicrosoft].SecondsBetweenChecks = &seconds
	return settings
}

// One Microsoft check every 180 seconds, whatever its pace per minute says: never two closer
// together, also over a restart of the worker, while the other providers go on at their own pace; and
// the finish time the job shows is the one it really has.
func TestEmailValidationSlowPace_OneCheckEvery180Seconds(t *testing.T) {
	b := newEvBed(t, "UTC", evSlowMicrosoft(180))
	var emails []string
	for i := 0; i < 5; i++ {
		emails = append(emails, fmt.Sprintf("msbrowser%d@hotmail.com", i), fmt.Sprintf("safe%d@gmail.com", i))
	}
	res := b.upload("slow", emails...)
	b.worker.ProcessWorkspace(b.ctx, b.ws) // the rules, and the first check of each lane
	began := b.clock.Now()

	status, err := b.svc.GetJob(b.ctx, evWS, res.JobID)
	require.NoError(t, err)
	eta := status.Job.ETA
	require.NotNil(t, eta)
	assert.Equal(t, map[string]int{domain.EmailValidationGroupMicrosoft: 180}, eta.SecondsBetweenChecks)
	assert.Equal(t, 1, eta.PacePerGroup[domain.EmailValidationGroupMicrosoft], "not 0: it is asked")
	require.NotNil(t, eta.FinishAt)
	promised := *eta.FinishAt

	b.run(90, 10*time.Second, nil) // 15 minutes, the worker restarted on the way
	b.worker = service.NewEmailValidationWorker(b.svc, b.checker, b.importer, b.log)
	b.worker.SetClock(b.clock.Now)
	b.run(90, 10*time.Second, func() bool { return b.job(res.JobID).State == domain.EmailValidationJobFinished })
	require.Equal(t, domain.EmailValidationJobFinished, b.job(res.JobID).State, "%s", b.log.text())

	var microsoft, gmail []time.Time
	b.probe.mu.Lock()
	for _, ask := range b.probe.asked {
		if ask.lane == domain.EmailValidationLaneWeb {
			microsoft = append(microsoft, ask.at)
		} else {
			gmail = append(gmail, ask.at)
		}
	}
	b.probe.mu.Unlock()
	require.Len(t, microsoft, 5, "each asked once: a pass that finds the window closed asks nobody")
	for i := 1; i < len(microsoft); i++ {
		gap := microsoft[i].Sub(microsoft[i-1])
		assert.GreaterOrEqual(t, gap, 180*time.Second)
		assert.Less(t, gap, 200*time.Second, "and no slower than it has to be")
	}
	require.Len(t, gmail, 5)
	assert.Less(t, gmail[4].Sub(gmail[0]), 4*time.Minute, "Gmail does not wait for Microsoft")
	assert.WithinDuration(t, microsoft[4], promised, 3*time.Minute+30*time.Second, "promised when the first had just started")
	assert.True(t, promised.After(began.Add(9*time.Minute)), "not the two a minute of the default")
}

// Our own checks keep their own pace: the control inbox's provider being asked once an hour does not hold
// the check every other provider's answers need, and neither that check nor a Test connection uses up
// the hour, or the provider's own addresses would never be asked.
func TestEmailValidationSlowPace_OurOwnChecksNeitherWaitForItNorUseItUp(t *testing.T) {
	hour := 3600
	settings := defaultEvSettings()
	settings.Groups = map[string]*domain.EmailValidationGroupSettings{domain.EmailValidationGroupGmail: {SecondsBetweenChecks: &hour}}
	b := newEvBed(t, "UTC", settings)
	res := b.upload("control", "invalid1@example.test")
	b.run(40, 15*time.Second, func() bool { return b.job(res.JobID).State == domain.EmailValidationJobFinished })
	require.Equal(t, domain.EmailValidationRowRejected, b.rowState(res.JobID, "invalid1@example.test").State,
		"decided within ten minutes: the control inbox (a Gmail address) answered for it")
	require.Equal(t, 1, b.probe.askedFor("emilyypondd@gmail.com"))
	b.clock.Advance(time.Minute)
	_, err := b.svc.TestConnection(b.ctx, domain.TestEmailValidationRequest{WorkspaceID: evWS, IntegrationID: "ev1"})
	require.NoError(t, err)

	b.clock.Advance(time.Minute)
	res = b.upload("right after them", "safe1@gmail.com", "safe2@gmail.com")
	b.run(4, 30*time.Second, nil)
	assert.Equal(t, 1, b.probe.askedFor("safe1@gmail.com"), "the first Gmail address is asked at once")
	assert.Equal(t, 0, b.probe.askedFor("safe2@gmail.com"), "the second an hour later")
}

// A slow provider shares its lane with others: while its next address waits for its time, the people of
// the other providers behind it in the file go on. The worker looks at the same window the gate counts
// in; looking at the last minute only, it would claim the waiting address on every pass, be refused, and
// nobody behind it would ever be asked.
func TestEmailValidationSlowPace_TheOthersInTheLaneGoOn(t *testing.T) {
	hour := 3600
	settings := defaultEvSettings()
	settings.Groups = map[string]*domain.EmailValidationGroupSettings{domain.EmailValidationGroupGmail: {SecondsBetweenChecks: &hour}}
	b := newEvBed(t, "UTC", settings)
	res := b.upload("shared lane", "safe1@gmail.com", "safe2@gmail.com", "other1@example.test", "other2@example.test", "other3@example.test",
		"other4@example.test", "other5@example.test", "other6@example.test", "other7@example.test", "other8@example.test")
	b.run(24, 15*time.Second, nil) // six minutes: the others go at two a minute
	assert.Equal(t, 1, b.probe.askedFor("safe1@gmail.com"))
	assert.Equal(t, 0, b.probe.askedFor("safe2@gmail.com"))
	for i := 1; i <= 8; i++ {
		assert.Equal(t, 1, b.probe.askedFor(fmt.Sprintf("other%d@example.test", i)), "number %d", i)
	}
	// The others' starts of that hour are no reason to leave the slow one out when its time has come.
	b.clock.Advance(55 * time.Minute)
	b.run(4, 15*time.Second, nil)
	assert.Equal(t, 1, b.probe.askedFor("safe2@gmail.com"), "asked after its hour")
	assert.Equal(t, domain.EmailValidationJobFinished, b.job(res.JobID).State)
}

// An earlier upload that has only slow Microsoft people left holds no later one: its other people are asked
// right away, and the later upload neither says it is queued nor counts the Microsoft people as ahead of
// it. Where it really waits behind the same provider it says so.
func TestEmailValidationSlowPace_ALaterUploadIsNotHeldByAnEarlierOnesSlowProvider(t *testing.T) {
	b := newEvBed(t, "UTC", evSlowMicrosoft(180))
	var microsoft []string
	for i := 0; i < 200; i++ {
		microsoft = append(microsoft, fmt.Sprintf("msbrowser%03d@hotmail.com", i))
	}
	b.upload("only Microsoft", microsoft...)
	b.run(2, 10*time.Second, nil)
	second := b.upload("Gmail", "safe1@gmail.com", "safe2@gmail.com", "safe3@gmail.com", "safe4@gmail.com", "safe5@gmail.com", "safe6@gmail.com")
	third := b.upload("Microsoft too", "msbrowserlast@hotmail.com")
	b.worker.ProcessWorkspace(b.ctx, b.ws)

	gmail, err := b.svc.GetJob(b.ctx, evWS, second.JobID)
	require.NoError(t, err)
	assert.Empty(t, gmail.Job.WaitingReason, "it is not queued: its people are being asked")
	assert.Equal(t, 0, gmail.Job.ETA.RowsAhead)
	assert.WithinDuration(t, b.clock.Now(), *gmail.Job.ETA.FinishAt, 5*time.Minute)

	behind, err := b.svc.GetJob(b.ctx, evWS, third.JobID)
	require.NoError(t, err)
	assert.Equal(t, domain.EmailValidationWaitingQueued, behind.Job.WaitingReason)
	assert.Equal(t, 199, behind.Job.ETA.RowsAhead)
	assert.WithinDuration(t, b.clock.Now().Add(200*3*time.Minute), *behind.Job.ETA.FinishAt, 5*time.Minute, "ten hours, at one every three minutes")

	b.run(40, 10*time.Second, func() bool { return b.job(second.JobID).State == domain.EmailValidationJobFinished })
	assert.Equal(t, domain.EmailValidationJobFinished, b.job(second.JobID).State, "done within minutes, in the middle of the first one")
	assert.Equal(t, 0, b.probe.askedFor("msbrowserlast@hotmail.com"), "the same provider keeps its order")
}

// A daily cap spreads a long upload over days: the finish time counts a cap's worth a day, not all of the
// rest on the day after.
func TestEmailValidationETA_ADailyCapSpreadsTheFinishOverDays(t *testing.T) {
	settings := defaultEvSettings()
	settings.DailyCap = 10
	b := newEvBed(t, "UTC", settings) // 01:00 UTC
	var emails []string
	for i := 0; i < 35; i++ {
		emails = append(emails, fmt.Sprintf("safe%02d@gmail.com", i))
	}
	res := b.upload("capped", emails...)
	status, err := b.svc.GetJob(b.ctx, evWS, res.JobID)
	require.NoError(t, err)
	day := time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC)
	assert.WithinDuration(t, day, *status.Job.ETA.FinishAt, 10*time.Minute, "10 today, 10 on the 13th, 10 on the 14th, the last 5 on the 15th")
}
