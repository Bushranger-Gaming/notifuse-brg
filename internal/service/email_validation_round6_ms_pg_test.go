package service_test

// D7 and D19: the Microsoft (web) lane stops like the box script's (brg-crm #94), in two windows:
// window A (every Microsoft domain except outlook.com) stops it when more than web_stop_max (5)
// of its last 30 checks got no answer, window B (outlook.com only) when more than
// web_stop_outlook_max (15) did. It stays stopped across passes, jobs and restarts until its rest
// is over (email_validation_lane_rest_pg_test.go) or a workspace owner starts it by hand, and port 25 goes on. The six tests of D7 run on each
// window.

import (
	"context"
	"fmt"
	"math/rand"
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

// evWindow is one of the two windows under test: its name, the limit that stops the lane (the
// defaults), the domain its addresses are on and what the tests call it.
type evWindow struct {
	name, domain string
	limit        int
}

var evWindows = []evWindow{
	{domain.EmailValidationLaneWindowA, "hotmail.com", domain.EmailValidationDefaultWebStopMax},
	{domain.EmailValidationLaneWindowB, "outlook.com", domain.EmailValidationDefaultWebStopOutlookMax},
}

// laneChecks records a string of checks of the web lane in one window: "s" is a check without an
// answer, "a" one that was answered. It answers the position (1-based) the lane stopped at, 0 when
// it did not, and the count it stopped with.
func laneChecks(t *testing.T, b *evBed, window, pattern string) (stoppedAt, silent, of int) {
	t.Helper()
	limits := (&domain.EmailValidationSettings{}).WebStopLimits()
	for i, c := range pattern {
		res, err := b.repo.RecordLaneCheck(b.ctx, evWS, domain.EmailValidationLaneWeb, window, b.clock.Now(), c == 'a', false, limits)
		require.NoError(t, err)
		if res.Stopped && stoppedAt == 0 {
			count := res.A
			if window == domain.EmailValidationLaneWindowB {
				count = res.B
			}
			assert.Equal(t, window, res.StoppedBy)
			stoppedAt, silent, of = i+1, count.Silent, count.Of
		}
	}
	return stoppedAt, silent, of
}

// spread is limit+1 checks without an answer with the answered checks spread between them, the
// whole of it at most 30 checks long.
func spread(silent int) string {
	answered := 30 - silent
	if answered > 16 {
		answered = 16
	}
	gaps := silent - 1
	out := ""
	for i := 0; i < silent; i++ {
		out += "s"
		if i < gaps {
			n := answered / gaps
			if i < answered%gaps {
				n++
			}
			out += strings.Repeat("a", n)
		}
	}
	return out
}

func TestEmailValidationD7_TheLaneStopsWhenAWindowPassesItsLimitOfTheLast30(t *testing.T) {
	for _, w := range evWindows {
		w := w
		t.Run("window "+w.name+"/the one over the limit stops it, whatever lies between", func(t *testing.T) {
			b := newEvBed(t, "UTC", evBrowserSettings())
			pattern := spread(w.limit + 1)
			at, silent, of := laneChecks(t, b, w.name, pattern)
			assert.Equal(t, len(pattern), at, "stopped at the last one without an answer, not before")
			assert.Equal(t, w.limit+1, silent)
			assert.Equal(t, len(pattern), of, "all of them are within the last 30")
			gate, err := b.repo.GateState(b.ctx, evWS, "2026-12-12")
			require.NoError(t, err)
			assert.True(t, gate.WebStopped)
			assert.Equal(t, w.name, gate.WebStoppedWindow, "and which window stopped it")
		})
		t.Run("window "+w.name+"/the limit itself does not", func(t *testing.T) {
			b := newEvBed(t, "UTC", evBrowserSettings())
			at, _, _ := laneChecks(t, b, w.name, spread(w.limit)+strings.Repeat("a", 20))
			assert.Zero(t, at)
			gate, err := b.repo.GateState(b.ctx, evWS, "2026-12-12")
			require.NoError(t, err)
			assert.False(t, gate.WebStopped)
		})
		t.Run("window "+w.name+"/only the last 30 count", func(t *testing.T) {
			b := newEvBed(t, "UTC", evBrowserSettings())
			// One without an answer first, 29 answered, then the limit's worth without an answer: the
			// first is past the last 30 when the limit is reached, so it does not count.
			at, _, _ := laneChecks(t, b, w.name, "s"+strings.Repeat("a", 29)+strings.Repeat("s", w.limit))
			assert.Zero(t, at, "the first one is past the last 30")
			at, silent, of := laneChecks(t, b, w.name, "s")
			assert.Equal(t, 1, at, "the next one without an answer passes the limit")
			assert.Equal(t, w.limit+1, silent)
			assert.Equal(t, 30, of)
		})
		t.Run("window "+w.name+"/it stays stopped, in a new server too, whatever the checks say", func(t *testing.T) {
			b := newEvBed(t, "UTC", evBrowserSettings())
			laneChecks(t, b, w.name, strings.Repeat("s", w.limit+1))
			laneChecks(t, b, w.name, strings.Repeat("a", 40))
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
	t.Run("the windows are apart: each one's checks count only in it", func(t *testing.T) {
		b := newEvBed(t, "UTC", evBrowserSettings())
		// Five without an answer in window A and fifteen in window B: neither window is over its own
		// limit, though together they are twenty.
		at, _, _ := laneChecks(t, b, domain.EmailValidationLaneWindowA, strings.Repeat("s", 5))
		assert.Zero(t, at)
		at, _, _ = laneChecks(t, b, domain.EmailValidationLaneWindowB, strings.Repeat("s", 15))
		assert.Zero(t, at)
		gate, err := b.repo.GateState(b.ctx, evWS, "2026-12-12")
		require.NoError(t, err)
		assert.False(t, gate.WebStopped)
		assert.Equal(t, [4]int{5, 5, 15, 15}, [4]int{gate.WebASilent, gate.WebAOf, gate.WebBSilent, gate.WebBOf})
		// Either one over its limit stops the whole lane.
		at, _, _ = laneChecks(t, b, domain.EmailValidationLaneWindowB, "s")
		assert.Equal(t, 1, at, "window B's sixteenth stops the lane, window A's five do not hold it up")
	})
	t.Run("window A's sixth stops it with window B quiet", func(t *testing.T) {
		b := newEvBed(t, "UTC", evBrowserSettings())
		laneChecks(t, b, domain.EmailValidationLaneWindowB, strings.Repeat("a", 30))
		at, _, _ := laneChecks(t, b, domain.EmailValidationLaneWindowA, strings.Repeat("s", 6))
		assert.Equal(t, 6, at)
	})
	t.Run("the limits are settings", func(t *testing.T) {
		b := newEvBed(t, "UTC", evBrowserSettings())
		limits := domain.EmailValidationLaneLimits{A: 2, B: 3}
		for i := 0; i < 2; i++ {
			res, err := b.repo.RecordLaneCheck(b.ctx, evWS, domain.EmailValidationLaneWeb, domain.EmailValidationLaneWindowA, b.clock.Now(), false, false, limits)
			require.NoError(t, err)
			assert.False(t, res.Stopped)
		}
		res, err := b.repo.RecordLaneCheck(b.ctx, evWS, domain.EmailValidationLaneWeb, domain.EmailValidationLaneWindowA, b.clock.Now(), false, false, limits)
		require.NoError(t, err)
		assert.True(t, res.Stopped)
		assert.Equal(t, 2, res.A.Max)
		assert.Equal(t, 3, res.B.Max)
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
	for _, w := range evWindows {
		w := w
		t.Run("window "+w.name, func(t *testing.T) { workerStopsTheLaneAndAnOwnerStartsItAgain(t, w) })
	}
}

// workerStopsTheLaneAndAnOwnerStartsItAgain: limit+1 addresses of the window's domain never answer
// (the checker is cut by Cloudflare each time), the others are fine. The worker stops the lane at the
// one over the limit, and nothing about the Microsoft rows is decided. File: all of it on the
// window's domain, plus one fine Microsoft address of the other window and one on port 25.
func workerStopsTheLaneAndAnOwnerStartsItAgain(t *testing.T, w evWindow) {
	n := w.limit + 1
	b := newEvBed(t, "UTC", evBrowserSettings())
	silentAddress := func(i int) string { return fmt.Sprintf("msnoanswer%d@%s", i, w.domain) }
	emails := make([]string, 0, n+2)
	for i := 1; i <= n; i++ {
		emails = append(emails, silentAddress(i))
	}
	waiting := "msbrowser5@hotmail.com"
	emails = append(emails, waiting, "safe1@gmail.com")
	// The control inbox has just answered. Both lanes start at once: without it the first check's proof
	// and the Gmail address want the port-25 lane in the same moment, and when Gmail wins the first
	// Microsoft address keeps its place and is asked once more, which is right but not this test's subject.
	require.NoError(t, b.repo.RecordCanary(b.ctx, evWS, b.clock.Now(), true))
	res := b.upload("microsoft", emails...)
	stopped := func() bool {
		gate, err := b.repo.GateState(b.ctx, evWS, "2026-12-12")
		require.NoError(t, err)
		return gate.WebStopped
	}
	b.run(4*n+40, 31*time.Second, stopped)
	require.True(t, stopped(), "the fourth check without an answer stopped the lane")

	// Nothing about the Microsoft rows is decided; the other lane goes on.
	assert.Equal(t, 0, b.probe.askedFor(waiting), "nothing more is asked of Microsoft")
	b.run(10, 31*time.Second, func() bool { return b.rowState(res.JobID, "safe1@gmail.com").State == domain.EmailValidationRowPassed })
	assert.Equal(t, domain.EmailValidationRowPassed, b.rowState(res.JobID, "safe1@gmail.com").State, "port 25 goes on")
	for i := 1; i <= n; i++ {
		state, _, _, _, _ := b.rowRaw(res.JobID, silentAddress(i))
		assert.Equal(t, domain.EmailValidationRowRetry, state, "no answer: the row's try, never a verdict")
	}
	assert.Equal(t, domain.EmailValidationRowWaiting, b.rowState(res.JobID, waiting).State, "the others of the lane wait too")
	assert.Equal(t, domain.EmailValidationJobRunning, b.job(res.JobID).State, "the job stays open")

	status, err := b.svc.GetJob(b.ctx, evWS, res.JobID)
	require.NoError(t, err)
	assert.Equal(t, domain.EmailValidationWaitingMicrosoftStopped, status.Job.WaitingReason)
	require.NotNil(t, status.Validator.MicrosoftLane)
	assert.True(t, status.Validator.MicrosoftLane.Stopped)
	require.NotNil(t, status.Validator.MicrosoftLane.Since)
	assert.Equal(t, fmt.Sprintf("%d of the last %d checks got no answer", n, n), status.Validator.MicrosoftLane.Text)
	assert.Equal(t, "window_"+w.name, status.Validator.MicrosoftLane.StoppedBy)
	require.NotNil(t, status.Validator.MicrosoftLane.WindowA)
	require.NotNil(t, status.Validator.MicrosoftLane.WindowB)
	stoppedWindow, otherWindow := status.Validator.MicrosoftLane.WindowA, status.Validator.MicrosoftLane.WindowB
	if w.name == domain.EmailValidationLaneWindowB {
		stoppedWindow, otherWindow = otherWindow, stoppedWindow
	}
	assert.Equal(t, domain.EmailValidationLaneWindowCount{Silent: n, Of: n, Max: w.limit}, *stoppedWindow, "both windows are shown, with their limits")
	assert.Equal(t, 0, otherWindow.Silent)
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
	assert.Equal(t, 1, b.probe.askedFor(silentAddress(1)), "stopped: not asked, though its retry is due")

	// An API key cannot, nor can a member; a reason must have ten characters.
	require.Error(t, evOwnerOnly(t, b, domain.UserTypeAPIKey, "owner").RestartMicrosoftLane(b.ctx, evWS, "the checks were fine again", "", 0))
	require.Error(t, evOwnerOnly(t, b, domain.UserTypeUser, "member").RestartMicrosoftLane(b.ctx, evWS, "the checks were fine again", "", 0))
	require.Error(t, b.svc.RestartMicrosoftLane(b.ctx, evWS, "too short", "", 0))
	assert.True(t, stopped())
	require.NoError(t, b.svc.RestartMicrosoftLane(b.ctx, evWS, "  Microsoft answers again  ", "", 0))
	assert.False(t, stopped())
	assert.ErrorIs(t, b.svc.RestartMicrosoftLane(b.ctx, evWS, "Microsoft answers again", "", 0), domain.ErrEmailValidationLaneNotStopped)
	status, err = b.svc.GetJob(b.ctx, evWS, res.JobID)
	require.NoError(t, err)
	lane := status.Validator.MicrosoftLane
	require.NotNil(t, lane)
	assert.False(t, lane.Stopped)
	assert.Equal(t, "owner@example.test", lane.RestartedBy)
	assert.Equal(t, "Microsoft answers again", lane.RestartReason)
	require.NotNil(t, lane.RestartedAt)

	// The same addresses are asked their second time 12 hours later. None of them answers again, and that
	// stops the lane like a first check would (13 Dec 2026): the one over the limit, since the start.
	b.clock.Advance(domain.EmailValidationLaneRetryWait)
	b.run(6*n+20, 31*time.Second, stopped)
	require.True(t, stopped(), "second checks without an answer stop the lane too: %s", b.log.text())
	for i := 1; i <= n; i++ {
		assert.Equal(t, 2, b.probe.askedFor(silentAddress(i)), "one second check each")
	}
	b.run(3, 31*time.Second, nil)
	assert.Equal(t, domain.EmailValidationJobFinished, b.job(res.JobID).State, "everybody's second check is used: nobody is left")
	require.NoError(t, b.svc.RestartMicrosoftLane(b.ctx, evWS, "Microsoft answers again, a second time", "", 0))

	// Only the checks after the start count: the ones before are forgotten.
	fresh := make([]string, n)
	for i := range fresh {
		fresh[i] = silentAddress(100 + i)
	}
	b.upload("more of them", fresh...)
	silent := func() int {
		total := 0
		for _, email := range fresh {
			total += b.probe.askedFor(email)
		}
		return total
	}
	for i := 0; i < 6*n+20 && !stopped(); i++ {
		b.worker.ProcessWorkspace(b.ctx, b.ws)
		if silent() < n {
			assert.False(t, stopped(), "after %d checks without an answer since the restart", silent())
		}
		b.clock.Advance(31 * time.Second)
	}
	assert.True(t, stopped(), "the one over the limit since the restart stops it again")
	assert.Equal(t, n, silent(), "exactly limit+1 checks since the restart, not one fewer for the ones before")
}

// webAsks is how many checks the web lane was asked (the control inbox is asked over port 25).
func webAsks(b *evBed) int {
	b.probe.mu.Lock()
	defer b.probe.mu.Unlock()
	n := 0
	for _, a := range b.probe.asked {
		if a.lane == "web" {
			n++
		}
	}
	return n
}

// D19, through the real worker and database: 22% of the checks are outlook.com.
func microsoftFile(rng *rand.Rand, n int) []string {
	emails := make([]string, n)
	for i := range emails {
		domainName := "hotmail.com"
		switch r := rng.Float64(); {
		case r < 0.22:
			domainName = "outlook.com"
		case r < 0.30:
			domainName = "live.com"
		case r < 0.34:
			domainName = "outlook.com.au"
		}
		emails[i] = fmt.Sprintf("msbrowser%03d@%s", i, domainName)
	}
	return emails
}

// One run of 300 checks of the normal mix (outlook.com 20% without an answer, the others 2%) without
// a stop.
func TestEmailValidationD19_ANormalMixOf300ChecksDoesNotStopTheLane(t *testing.T) {
	b := newEvBed(t, "UTC", evBrowserSettings())
	rng := rand.New(rand.NewSource(20261212))
	b.probe.kind = func(email string) string {
		if !strings.HasPrefix(email, "msbrowser") {
			return "" // the control inbox is fine: the checker is proven good
		}
		rate := 0.02
		if domain.EmailValidationLaneWindowOf(email) == domain.EmailValidationLaneWindowB {
			rate = 0.20
		}
		if rng.Float64() >= rate {
			return ""
		}
		if rng.Intn(2) == 0 {
			return "mspage"
		}
		return "msnoanswer"
	}
	res := b.upload("normal", microsoftFile(rng, 300)...)
	b.run(1500, 31*time.Second, func() bool {
		return b.job(res.JobID).State == domain.EmailValidationJobFinished || webAsks(b) >= 300
	})
	gate, err := b.repo.GateState(b.ctx, evWS, "2026-12-12")
	require.NoError(t, err)
	assert.GreaterOrEqual(t, webAsks(b), 300, "300 checks of the web lane were made")
	assert.False(t, gate.WebStopped, "A %d of %d (limit 5), B %d of %d (limit 15)", gate.WebASilent, gate.WebAOf, gate.WebBSilent, gate.WebBOf)
}

// One run of a full block (every check without an answer) stops within 15 checks, and the whole lane
// with it: the file is nearly all outlook.com, so window B's limit of 15 is what stops it, the few
// others wait too, and nobody is added or rejected because of the stop.
func TestEmailValidationD19_AFullBlockStopsWithin15Checks(t *testing.T) {
	t.Run("the normal mix: window A stops it", func(t *testing.T) {
		b := newEvBed(t, "UTC", evBrowserSettings())
		b.probe.kind = func(email string) string {
			if !strings.HasPrefix(email, "msbrowser") {
				return ""
			}
			return "mspage"
		}
		rng := rand.New(rand.NewSource(7))
		res := b.upload("block", microsoftFile(rng, 60)...)
		b.run(120, 31*time.Second, func() bool {
			gate, _ := b.repo.GateState(b.ctx, evWS, "2026-12-12")
			return gate.WebStopped
		})
		gate, err := b.repo.GateState(b.ctx, evWS, "2026-12-12")
		require.NoError(t, err)
		require.True(t, gate.WebStopped)
		assert.LessOrEqual(t, webAsks(b), 15, "within 15 checks")
		assert.Equal(t, 0, b.job(res.JobID).Counts().Rejected, "nobody is rejected because of a stop")
		assert.Equal(t, 0, b.job(res.JobID).Counts().Inserted, "nor added")
	})
	t.Run("nearly all outlook.com: window B stops it and the few others wait too", func(t *testing.T) {
		b := newEvBed(t, "UTC", evBrowserSettings())
		b.probe.kind = func(email string) string {
			if !strings.HasPrefix(email, "msbrowser") {
				return ""
			}
			return "mspage"
		}
		var emails []string
		for i := 0; i < 40; i++ {
			emails = append(emails, fmt.Sprintf("msbrowser%02d@outlook.com", i))
		}
		emails = append(emails, "msbrowser90@hotmail.com", "msbrowser91@hotmail.com", "msbrowser92@live.com")
		res := b.upload("block b", emails...)
		b.run(120, 31*time.Second, func() bool {
			gate, _ := b.repo.GateState(b.ctx, evWS, "2026-12-12")
			return gate.WebStopped
		})
		gate, err := b.repo.GateState(b.ctx, evWS, "2026-12-12")
		require.NoError(t, err)
		require.True(t, gate.WebStopped)
		assert.Equal(t, domain.EmailValidationLaneWindowB, gate.WebStoppedWindow)
		assert.Equal(t, 16, gate.WebBSilent, "the sixteenth of window B")
		assert.Equal(t, 16, webAsks(b))
		before := webAsks(b)
		b.run(10, 31*time.Second, nil)
		assert.Equal(t, before, webAsks(b), "stopped: the others of the lane wait too")
		assert.Equal(t, 0, b.job(res.JobID).Counts().Rejected)
		assert.Equal(t, domain.EmailValidationRowWaiting, b.rowState(res.JobID, "msbrowser90@hotmail.com").State)
		status, err := b.svc.GetJob(b.ctx, evWS, res.JobID)
		require.NoError(t, err)
		assert.Equal(t, domain.EmailValidationWaitingMicrosoftStopped, status.Job.WaitingReason)
		assert.Equal(t, "window_b", status.Validator.MicrosoftLane.StoppedBy)
	})
}

// A 429 (the checker's own gate is full) and a checker that refuses us say nothing about the
// Microsoft mailboxes: neither is a check in the lane's windows.
func TestEmailValidationD7_A429AndACheckerThatIsDownAreNotInTheWindows(t *testing.T) {
	for _, local := range []string{"ratelong1", "forbidden1"} {
		t.Run(local, func(t *testing.T) {
			b := newEvBed(t, "UTC", evBrowserSettings())
			b.upload("web", local+"@hotmail.com")
			b.worker.ProcessWorkspace(b.ctx, b.ws)
			require.Equal(t, 1, b.probe.askedFor(local+"@hotmail.com"))
			var recorded int
			require.NoError(t, b.db.QueryRow(`SELECT COUNT(*) FROM email_validation_lane_checks`).Scan(&recorded))
			assert.Zero(t, recorded)
		})
	}
}
