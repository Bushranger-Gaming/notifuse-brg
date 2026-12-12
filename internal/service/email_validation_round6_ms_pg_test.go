package service_test

// D7: the Microsoft (web) lane stops like the box script's (brg-crm #94): more than 3 of the
// lane's last 30 checks without an answer stops it, it stays stopped across passes, jobs and
// restarts until a workspace owner starts it again by hand, and port 25 goes on.

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/domain/mocks"
	"github.com/Notifuse/notifuse/internal/repository"
	"github.com/Notifuse/notifuse/internal/service"
	"github.com/golang/mock/gomock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// laneChecks records a string of checks of the web lane: "s" is a check without an answer, "a" one
// that was answered. It answers the position (1-based) the lane stopped at, 0 when it did not.
func laneChecks(t *testing.T, b *evBed, pattern string) (stoppedAt, silent, of int) {
	t.Helper()
	for i, c := range pattern {
		stopped, s, o, err := b.repo.RecordLaneCheck(b.ctx, evWS, domain.EmailValidationLaneWeb, b.clock.Now(), c == 'a')
		require.NoError(t, err)
		if stopped && stoppedAt == 0 {
			stoppedAt, silent, of = i+1, s, o
		}
	}
	return stoppedAt, silent, of
}

func TestEmailValidationD7_TheLaneStopsOnTheFourthWithoutAnAnswerOfTheLast30(t *testing.T) {
	t.Run("the fourth stops it, whatever lies between", func(t *testing.T) {
		b := newEvBed(t, "UTC", evBrowserSettings())
		// Four checks without an answer, good ones in between (22 checks): the fourth stops it.
		pattern := "s" + strings.Repeat("a", 8) + "s" + strings.Repeat("a", 5) + "s" + strings.Repeat("a", 5) + "s"
		at, silent, of := laneChecks(t, b, pattern)
		assert.Equal(t, 22, at, "stopped at the fourth, not before")
		assert.Equal(t, 4, silent)
		assert.Equal(t, 22, of, "4 of the last 22")
		gate, err := b.repo.GateState(b.ctx, evWS, "2026-12-12")
		require.NoError(t, err)
		assert.True(t, gate.WebStopped)
	})
	t.Run("three do not", func(t *testing.T) {
		b := newEvBed(t, "UTC", evBrowserSettings())
		at, _, _ := laneChecks(t, b, "s"+strings.Repeat("a", 9)+"s"+strings.Repeat("a", 5)+"s"+strings.Repeat("a", 14))
		assert.Zero(t, at)
		gate, err := b.repo.GateState(b.ctx, evWS, "2026-12-12")
		require.NoError(t, err)
		assert.False(t, gate.WebStopped)
	})
	t.Run("only the last 30 count", func(t *testing.T) {
		b := newEvBed(t, "UTC", evBrowserSettings())
		// Without an answer at 1, 12, 25 and 31: when the fourth comes the first is past the 30.
		pattern := "s" + strings.Repeat("a", 10) + "s" + strings.Repeat("a", 12) + "s" + strings.Repeat("a", 5) + "s"
		at, _, _ := laneChecks(t, b, pattern)
		assert.Zero(t, at, "the first of the four is past the last 30")
		at, silent, of := laneChecks(t, b, "s")
		assert.Equal(t, 1, at, "the next one without an answer is the fourth of the last 30")
		assert.Equal(t, 4, silent)
		assert.Equal(t, 30, of)
	})
	t.Run("it stays stopped, in a new server too, whatever the checks say", func(t *testing.T) {
		b := newEvBed(t, "UTC", evBrowserSettings())
		laneChecks(t, b, "ssss")
		laneChecks(t, b, strings.Repeat("a", 40))
		fresh := repository.NewEmailValidationRepository(b.wsRepo)
		gate, err := fresh.GateState(b.ctx, evWS, "2026-12-12")
		require.NoError(t, err)
		assert.True(t, gate.WebStopped, "good answers after the stop do not start the lane again")
		require.NotNil(t, gate.WebStoppedAt)
		slot, err := fresh.AcquireProbeSlot(b.ctx, evWS, domain.EmailValidationSlotRequest{
			Now: b.clock.Now(), Lane: domain.EmailValidationLaneWeb, Group: domain.EmailValidationGroupMicrosoft, GroupPace: 60,
			Lease: time.Minute, Day: "2026-12-12", Token: "t"})
		require.NoError(t, err)
		assert.False(t, slot.Acquired, "no slot of the web lane is given while it is stopped")
	})
}

func evOwnerOnly(t *testing.T, b *evBed, userType domain.UserType, role string) *service.EmailValidationService {
	t.Helper()
	ctrl := gomock.NewController(t)
	auth := mocks.NewMockAuthService(ctrl)
	auth.EXPECT().AuthenticateUserForWorkspace(gomock.Any(), evWS).
		Return(context.Background(), &domain.User{ID: "u2", Email: "who@example.test", Type: userType}, &domain.UserWorkspace{UserID: "u2", WorkspaceID: evWS, Role: role}, nil).AnyTimes()
	svc := service.NewEmailValidationService(auth, b.wsRepo, b.repo, nil, b.log)
	svc.SetClock(b.clock.Now)
	return svc
}

func TestEmailValidationD7_TheWorkerStopsTheLaneAndAnOwnerStartsItAgain(t *testing.T) {
	b := newEvBed(t, "UTC", evBrowserSettings())
	res := b.upload("microsoft", "msnoanswer1@hotmail.com", "msnoanswer2@hotmail.com", "msnoanswer3@hotmail.com", "msnoanswer4@hotmail.com", "msbrowser5@hotmail.com", "safe1@gmail.com")
	stopped := func() bool {
		gate, err := b.repo.GateState(b.ctx, evWS, "2026-12-12")
		require.NoError(t, err)
		return gate.WebStopped
	}
	b.run(40, 31*time.Second, stopped)
	require.True(t, stopped(), "the fourth check without an answer stopped the lane")

	// Nothing about the Microsoft rows is decided; the other lane goes on.
	assert.Equal(t, 0, b.probe.askedFor("msbrowser5@hotmail.com"), "nothing more is asked of Microsoft")
	b.run(10, 31*time.Second, func() bool { return b.rowState(res.JobID, "safe1@gmail.com").State == domain.EmailValidationRowPassed })
	assert.Equal(t, domain.EmailValidationRowPassed, b.rowState(res.JobID, "safe1@gmail.com").State, "port 25 goes on")
	for _, e := range []string{"msnoanswer1@hotmail.com", "msnoanswer2@hotmail.com", "msnoanswer3@hotmail.com", "msnoanswer4@hotmail.com"} {
		state, _, _, _, _ := b.rowRaw(res.JobID, e)
		assert.Equal(t, domain.EmailValidationRowRetry, state, "no answer: the row's try, never a verdict")
	}
	assert.Equal(t, domain.EmailValidationRowWaiting, b.rowState(res.JobID, "msbrowser5@hotmail.com").State)
	assert.Equal(t, domain.EmailValidationJobRunning, b.job(res.JobID).State, "the job stays open")

	status, err := b.svc.GetJob(b.ctx, evWS, res.JobID)
	require.NoError(t, err)
	assert.Equal(t, domain.EmailValidationWaitingMicrosoftStopped, status.Job.WaitingReason)
	require.NotNil(t, status.Validator.MicrosoftLane)
	assert.True(t, status.Validator.MicrosoftLane.Stopped)
	require.NotNil(t, status.Validator.MicrosoftLane.Since)
	assert.Equal(t, "4 of the last 4 checks got no answer", status.Validator.MicrosoftLane.Text)
	assert.Nil(t, status.Job.ETA.NextStartAt, "no start is promised for rows of a stopped lane")
	whole, err := b.svc.Status(b.ctx, evWS)
	require.NoError(t, err)
	require.NotNil(t, whole.MicrosoftLane)
	assert.True(t, whole.MicrosoftLane.Stopped)

	// Time passing, a successful Test connection and a new worker do not start it again.
	b.clock.Advance(2 * time.Hour)
	require.NoError(t, b.repo.RecordTest(b.ctx, evWS, domain.EmailValidationLastTest{At: b.clock.Now(), OK: true, Status: "safe"}))
	again := service.NewEmailValidationWorker(b.svc, b.checker, b.importer, b.log)
	again.SetClock(b.clock.Now)
	for i := 0; i < 5; i++ {
		again.ProcessWorkspace(b.ctx, b.ws)
		b.clock.Advance(31 * time.Second)
	}
	assert.True(t, stopped(), "a successful Test connection does not start it")
	assert.Equal(t, 1, b.probe.askedFor("msnoanswer1@hotmail.com"), "stopped: not asked, though its retry is due")

	// An API key cannot, nor can a member; a reason must have ten characters.
	require.Error(t, evOwnerOnly(t, b, domain.UserTypeAPIKey, "owner").RestartMicrosoftLane(b.ctx, evWS, "the checks were fine again"))
	require.Error(t, evOwnerOnly(t, b, domain.UserTypeUser, "member").RestartMicrosoftLane(b.ctx, evWS, "the checks were fine again"))
	require.Error(t, b.svc.RestartMicrosoftLane(b.ctx, evWS, "too short"))
	assert.True(t, stopped())
	require.NoError(t, b.svc.RestartMicrosoftLane(b.ctx, evWS, "  Microsoft answers again  "))
	assert.False(t, stopped())
	assert.ErrorIs(t, b.svc.RestartMicrosoftLane(b.ctx, evWS, "Microsoft answers again"), domain.ErrEmailValidationLaneNotStopped)
	status, err = b.svc.GetJob(b.ctx, evWS, res.JobID)
	require.NoError(t, err)
	lane := status.Validator.MicrosoftLane
	require.NotNil(t, lane)
	assert.False(t, lane.Stopped)
	assert.Equal(t, "owner@example.test", lane.RestartedBy)
	assert.Equal(t, "Microsoft answers again", lane.RestartReason)
	require.NotNil(t, lane.RestartedAt)

	// Only the checks after it count: the four before are forgotten, so three without an answer
	// do not stop it and the fourth after the restart does.
	silent := func() int {
		n := 0
		for i := 1; i <= 4; i++ {
			n += b.probe.askedFor(fmt.Sprintf("msnoanswer%d@hotmail.com", i)) - 1
		}
		return n
	}
	for i := 0; i < 20 && !stopped(); i++ {
		b.worker.ProcessWorkspace(b.ctx, b.ws)
		if silent() < 4 {
			assert.False(t, stopped(), "after %d checks without an answer since the restart", silent())
		}
		b.clock.Advance(31 * time.Second)
	}
	assert.True(t, stopped(), "the fourth since the restart stops it again")
	assert.Equal(t, 4, silent(), "exactly four checks since the restart, not one fewer for the four before")
}
