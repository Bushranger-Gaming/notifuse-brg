package service_test

// What the status and the estimate say about the mail-server lane: its own pace in the estimate, the port-25 slot it
// shares, its brake shown while it is in use, and nothing of it while it is not.

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMailStatus_TheEstimateUsesTheMailServersOwnPace(t *testing.T) {
	finish := func(t *testing.T, settings domain.EmailValidationSettings, n int) (int, time.Duration) {
		t.Helper()
		b := newEvBed(t, "UTC", settings)
		res := b.upload("eta", mailFile("mmsafe", "hotmail.com", 1, n)...)
		status, err := b.svc.GetJob(b.ctx, evWS, res.JobID)
		require.NoError(t, err)
		eta := status.Job.ETA
		require.NotNil(t, eta)
		require.NotNil(t, eta.NextStartAt)
		require.NotNil(t, eta.FinishAt)
		group := eta.Groups[domain.EmailValidationGroupMicrosoft]
		assert.Equal(t, n, group.Pending)
		return group.PacePerMinute, eta.FinishAt.Sub(*eta.NextStartAt)
	}
	pace, took := finish(t, evMailSettings(true, true, 3), 30)
	assert.Equal(t, 3, pace, "the mail server's own pace")
	assert.Equal(t, 10*time.Minute, took, "30 people at 3 a minute")

	pace, took = finish(t, evMailSettings(true, true, 1), 30)
	assert.Equal(t, 1, pace)
	assert.Equal(t, 30*time.Minute, took)

	// All of them by the mail server at 4 a minute: the port-25 slot's 4 a minute is the ceiling, and it is no more.
	pace, took = finish(t, evMailSettings(true, true, 4), 40)
	assert.Equal(t, 4, pace)
	assert.Equal(t, 10*time.Minute, took)

	// By the browser, as before: the group's own pace of 2 a minute.
	pace, took = finish(t, evBrowserSettings(), 30)
	assert.Equal(t, 2, pace)
	assert.Equal(t, 15*time.Minute, took)
}

// The brake of the mail lane is in the status while the lane is in use (with both windows and their limits), apart
// from the browser's; while it is not in use and never stopped there is nothing. The special answer's trust is there
// while it is read.
func TestMailStatus_TheMailLanesBrakeAndTheSpecialAnswerAreShownWhileInUse(t *testing.T) {
	b := newEvBed(t, "UTC", evBrowserSettings())
	status, err := b.svc.Status(b.ctx, evWS)
	require.NoError(t, err)
	assert.Nil(t, status.MicrosoftMailLane, "not in use, never stopped")
	assert.Nil(t, status.SpecialAnswer)
	require.NotNil(t, status.MicrosoftLane, "the browser lane is in use")

	b = newEvBed(t, "UTC", evMailSettings(true, true, 2))
	status, err = b.svc.Status(b.ctx, evWS)
	require.NoError(t, err)
	require.NotNil(t, status.MicrosoftMailLane)
	assert.False(t, status.MicrosoftMailLane.Stopped)
	assert.Equal(t, &domain.EmailValidationLaneWindowCount{Max: 5}, status.MicrosoftMailLane.WindowA)
	assert.Equal(t, &domain.EmailValidationLaneWindowCount{Max: 15}, status.MicrosoftMailLane.WindowB)
	assert.Nil(t, status.MicrosoftLane, "nothing is asked by the browser now, and it never stopped")
	require.NotNil(t, status.SpecialAnswer)
	assert.Equal(t, domain.EmailValidationSpecialAnswerOK, status.SpecialAnswer.State)

	// Hotmail by the mail server alone does not read the special answer: it says nothing of it.
	b = newEvBed(t, "UTC", evMailSettings(true, false, 2))
	status, err = b.svc.Status(b.ctx, evWS)
	require.NoError(t, err)
	require.NotNil(t, status.MicrosoftMailLane)
	assert.Nil(t, status.SpecialAnswer)
}

// The first days hotmail.com goes by the mail server and every other Microsoft domain by the browser: two ways at once.
// The estimate then says how many of the job's Microsoft people are in each lane, gives each lane its own pace (the group's
// finish is the later of the two), and promises no end while a lane that has people of the job in it is stopped.
func TestMailStatus_MicrosoftByLaneAndAnEndThatIsTheLaterOfTheTwo(t *testing.T) {
	hotmail, outlook := mailFile("mmsafe", "hotmail.com", 1, 4), mailFile("msbrowser", "outlook.com", 1, 4)
	both := func(t *testing.T) (*evBed, string) {
		t.Helper()
		b := newEvBed(t, "UTC", evMailSettings(true, false, 4))
		res := b.upload("two ways", append(append([]string{}, hotmail...), outlook...)...)
		return b, res.JobID
	}
	etaOf := func(t *testing.T, b *evBed, jobID string) *domain.EmailValidationETA {
		t.Helper()
		status, err := b.svc.GetJob(b.ctx, evWS, jobID)
		require.NoError(t, err)
		require.NotNil(t, status.Job.ETA)
		return status.Job.ETA
	}

	t.Run("the counts and an end that is the browser's", func(t *testing.T) {
		b, jobID := both(t)
		eta := etaOf(t, b, jobID)
		assert.Equal(t, map[string]int{domain.EmailValidationLaneWeb: 4, domain.EmailValidationLaneMicrosoftMail: 4}, eta.MicrosoftByLane)
		assert.Equal(t, 8, eta.PendingByGroup[domain.EmailValidationGroupMicrosoft])
		require.NotNil(t, eta.NextStartAt)
		require.NotNil(t, eta.FinishAt)
		// The mail server does 4 in one minute (4 a minute); the browser's 4 at 2 a minute take two: the browser is later.
		assert.Equal(t, 2*time.Minute, eta.FinishAt.Sub(*eta.NextStartAt), "not the 4 minutes of 8 people at the browser's pace")
		group := eta.Groups[domain.EmailValidationGroupMicrosoft]
		require.NotNil(t, group.FinishAt)
		assert.Equal(t, eta.FinishAt.Unix(), group.FinishAt.Unix())
	})
	t.Run("the end is the mail server's when it is the later one", func(t *testing.T) {
		b := newEvBed(t, "UTC", evMailSettings(true, false, 1))
		res := b.upload("slow mail", append(append([]string{}, hotmail...), outlook...)...)
		eta := etaOf(t, b, res.JobID)
		require.NotNil(t, eta.FinishAt)
		assert.Equal(t, 4*time.Minute, eta.FinishAt.Sub(*eta.NextStartAt), "4 people at 1 a minute against 4 at 2 a minute")
	})
	t.Run("the browser lane is stopped: no end", func(t *testing.T) {
		b, jobID := both(t)
		_, err := b.repo.StopLane(b.ctx, evWS, domain.EmailValidationLaneWeb, b.clock.Now(), "", domain.EmailValidationLaneRests{})
		require.NoError(t, err)
		eta := etaOf(t, b, jobID)
		assert.Equal(t, map[string]int{domain.EmailValidationLaneWeb: 4, domain.EmailValidationLaneMicrosoftMail: 4}, eta.MicrosoftByLane)
		assert.Nil(t, eta.FinishAt)
		assert.Nil(t, eta.Groups[domain.EmailValidationGroupMicrosoft].FinishAt)
	})
	t.Run("the mail lane is stopped only: no end", func(t *testing.T) {
		b, jobID := both(t)
		_, err := b.repo.StopLane(b.ctx, evWS, domain.EmailValidationLaneMicrosoftMail, b.clock.Now(), "", domain.EmailValidationLaneRests{})
		require.NoError(t, err)
		eta := etaOf(t, b, jobID)
		assert.Nil(t, eta.FinishAt)
		assert.Nil(t, eta.Groups[domain.EmailValidationGroupMicrosoft].FinishAt)
	})
	t.Run("a stopped lane with nobody of the job in it promises nothing less", func(t *testing.T) {
		b := newEvBed(t, "UTC", evMailSettings(true, false, 4))
		res := b.upload("hotmail only", hotmail...)
		_, err := b.repo.StopLane(b.ctx, evWS, domain.EmailValidationLaneWeb, b.clock.Now(), "", domain.EmailValidationLaneRests{})
		require.NoError(t, err)
		eta := etaOf(t, b, res.JobID)
		assert.Equal(t, map[string]int{domain.EmailValidationLaneWeb: 0, domain.EmailValidationLaneMicrosoftMail: 4}, eta.MicrosoftByLane)
		require.NotNil(t, eta.FinishAt, "the browser's rest holds nobody of this job")
		assert.Equal(t, time.Minute, eta.FinishAt.Sub(*eta.NextStartAt))
	})
	t.Run("one lane in use: the count follows from the counters; no Microsoft person: absent", func(t *testing.T) {
		b := newEvBed(t, "UTC", evMailSettings(true, true, 2))
		res := b.upload("mail only", append(append([]string{}, hotmail...), "mmsafe1@outlook.com")...)
		assert.Equal(t, map[string]int{domain.EmailValidationLaneMicrosoftMail: 5}, etaOf(t, b, res.JobID).MicrosoftByLane)

		b = newEvBed(t, "UTC", evBrowserSettings())
		res = b.upload("browser only", outlook...)
		assert.Equal(t, map[string]int{domain.EmailValidationLaneWeb: 4}, etaOf(t, b, res.JobID).MicrosoftByLane)

		b = newEvBed(t, "UTC", evMailSettings(true, false, 4))
		res = b.upload("gmail only", mailFile("safe", "gmail.com", 1, 3)...)
		eta := etaOf(t, b, res.JobID)
		assert.Nil(t, eta.MicrosoftByLane)
		raw, err := json.Marshal(eta)
		require.NoError(t, err)
		assert.NotContains(t, string(raw), "microsoft_by_lane", "absent when the job has none")
	})
}
