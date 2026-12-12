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

// The control inbox keeps its own pace: its provider being asked once an hour does not hold the check
// every other provider's answers need.
func TestEmailValidationSlowPace_TheControlInboxIsNotSlowed(t *testing.T) {
	hour := 3600
	settings := defaultEvSettings()
	settings.Groups = map[string]*domain.EmailValidationGroupSettings{domain.EmailValidationGroupGmail: {SecondsBetweenChecks: &hour}}
	b := newEvBed(t, "UTC", settings)
	res := b.upload("control", "safe1@gmail.com", "invalid1@example.test")
	b.run(40, 15*time.Second, func() bool { return b.job(res.JobID).State == domain.EmailValidationJobFinished })
	assert.Equal(t, domain.EmailValidationRowRejected, b.rowState(res.JobID, "invalid1@example.test").State,
		"decided within ten minutes: the control inbox (a Gmail address) answered for it")
	assert.Equal(t, 1, b.probe.askedFor("emilyypondd@gmail.com"))
}
