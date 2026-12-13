package service_test

// What the status and the estimate say about the mail-server lane: its own pace in the estimate, the port-25 slot it
// shares, its brake shown while it is in use, and nothing of it while it is not.

import (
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
