package integration

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/repository"
)

// storedRun is a run in the real task table, driven one execution at a time the way the task
// system does it: marked running, processed, handed back.
type storedRun struct {
	h     *enrolMissedHarness
	tasks domain.TaskRepository
	runs  domain.EnrolMissedRunRepository
	id    string
	clock *fakeClock
}

// storeRun stores a run whose people are due all at once, so that nothing but its control request
// keeps it from enrolling them.
func (h *enrolMissedHarness) storeRun(automationID string, cutoff time.Time) *storedRun {
	tasks := repository.NewTaskRepository(h.suite.DBManager.GetDB())
	run := &storedRun{h: h, tasks: tasks, runs: repository.NewEnrolMissedRunRepository(tasks), id: uuid.New().String(),
		clock: &fakeClock{t: time.Now().UTC()}}
	due := run.clock.Now().Add(-time.Minute)
	existing, err := run.runs.Start(h.ctx, h.workspaceID, &domain.Task{
		ID: run.id, WorkspaceID: h.workspaceID, Type: domain.EnrolMissedTaskType, Status: domain.TaskStatusPending,
		MaxRuntime: 60, MaxRetries: 3, RetryInterval: 60,
		State: &domain.TaskState{EnrolMissed: &domain.EnrolMissedState{
			AutomationID: automationID, ListID: h.listID, JoinedAfter: cutoff, PerHour: domain.MaxEnrolMissedPerHour,
			OrderField: domain.EnrolMissedOrderJoined, NextDueAt: &due,
		}},
	})
	require.NoError(h.t, err)
	require.Nil(h.t, existing)
	return run
}

func (r *storedRun) request(control string) {
	found, err := r.runs.SetControl(r.h.ctx, r.h.workspaceID, r.id, control)
	require.NoError(r.h.t, err)
	require.True(r.h.t, found)
}

func (r *storedRun) control() string {
	task, err := r.tasks.Get(r.h.ctx, r.h.workspaceID, r.id)
	require.NoError(r.h.t, err)
	return task.State.EnrolMissed.Control
}

// execute runs one execution with the given repository and hands the task back, calling
// beforeHandBack (if any) after the processor has returned and before its state is written.
func (r *storedRun) execute(repo domain.EnrolMissedRepository, beforeHandBack func()) (done bool) {
	h := r.h
	require.NoError(h.t, r.tasks.MarkAsRunning(h.ctx, h.workspaceID, r.id, time.Now().Add(5*time.Minute)))
	task, err := r.tasks.Get(h.ctx, h.workspaceID, r.id)
	require.NoError(h.t, err)
	task.NextRunAfter = nil
	done, err = h.processor(repo, r.tasks, r.clock).Process(h.ctx, task, r.clock.Now().Add(time.Hour))
	require.NoError(h.t, err)
	if beforeHandBack != nil {
		beforeHandBack()
	}
	if done {
		require.NoError(h.t, r.tasks.MarkAsCompleted(h.ctx, h.workspaceID, r.id, task.State))
		return true
	}
	next := time.Now().UTC()
	if task.NextRunAfter != nil {
		next = *task.NextRunAfter
	}
	require.NoError(h.t, r.tasks.MarkAsPending(h.ctx, h.workspaceID, r.id, next, task.Progress, task.State))
	return false
}

// failingEnrols fails the first enrolments, calling during for each.
type failingEnrols struct {
	domain.EnrolMissedRepository
	fails  int
	during func()
	tried  int
}

func (f *failingEnrols) Enrol(ctx context.Context, workspaceID string, spec domain.EnrolMissedSpec, email string) (bool, error) {
	f.tried++
	if f.tried <= f.fails {
		f.during()
		return false, errors.New("canceling statement due to lock timeout")
	}
	return f.EnrolMissedRepository.Enrol(ctx, workspaceID, spec, email)
}

// A pause or a stop is never lost, whenever it arrives.
func TestEnrolMissedControlIsNeverLost(t *testing.T) {
	h := newEnrolMissedHarness(t)
	cutoff := time.Now().UTC().Add(-48 * time.Hour)

	for _, control := range []string{domain.EnrolMissedControlStop, domain.EnrolMissedControlPause} {
		t.Run(control+" while an enrolment waits for a lock", func(t *testing.T) {
			h.newList()
			id, _, emails := h.pausedFlow("once", 4, cutoff)
			run := h.storeRun(id, cutoff)

			// Another transaction holds the first person's list row, as a sign-up form would.
			tx, err := h.db.BeginTx(h.ctx, nil)
			require.NoError(t, err)
			defer func() { _ = tx.Rollback() }()
			_, err = tx.ExecContext(h.ctx, `SELECT 1 FROM contact_lists WHERE list_id = $1 AND email = $2 FOR UPDATE`, h.listID, emails[0])
			require.NoError(t, err)

			finished := make(chan bool, 1)
			go func() { finished <- run.execute(h.repo, nil) }()
			require.Eventually(t, func() bool {
				return h.count(`SELECT COUNT(*) FROM pg_stat_activity WHERE datname = current_database() AND wait_event_type = 'Lock'`) > 0
			}, 8*time.Second, 20*time.Millisecond, "the enrolment waits for the row")
			run.request(control)
			require.NoError(t, tx.Rollback())
			done := <-finished

			assert.Equal(t, control == domain.EnrolMissedControlStop, done)
			assert.Equal(t, control, run.control(), "the request is still there")
			assert.Equal(t, 1, h.journeys(id), "the person being enrolled got in, nobody after them")
			if !done {
				run.execute(h.repo, nil)
				assert.Equal(t, 1, h.journeys(id), "and nobody in the next execution")
			}
		})

		t.Run(control+" while the run hands its task back", func(t *testing.T) {
			h.newList()
			id, _, _ := h.pausedFlow("once", 400, cutoff)
			run := h.storeRun(id, cutoff)

			require.False(t, run.execute(h.repo, func() { run.request(control) }))
			assert.Equal(t, control, run.control(), "the hand-back does not write over the request")
			before := h.journeys(id)
			require.Greater(t, before, 0)
			run.clock.Advance(time.Minute)
			run.execute(h.repo, nil)
			assert.Equal(t, before, h.journeys(id), "the next execution enrols nobody")
		})
	}

	t.Run("a stop while an enrolment fails: the others of the batch are not tried", func(t *testing.T) {
		h.newList()
		id, _, _ := h.pausedFlow("once", 4, cutoff)
		run := h.storeRun(id, cutoff)
		repo := &failingEnrols{EnrolMissedRepository: h.repo, fails: 1}
		repo.during = func() { run.request(domain.EnrolMissedControlStop) }

		assert.True(t, run.execute(repo, nil))
		assert.Equal(t, 1, repo.tried)
		assert.Equal(t, 0, h.journeys(id))
		assert.Equal(t, domain.EnrolMissedControlStop, run.control())
	})

	t.Run("a resume is kept too, and the run's own numbers are saved beside it", func(t *testing.T) {
		h.newList()
		id, _, _ := h.pausedFlow("once", 3, cutoff)
		run := h.storeRun(id, cutoff)
		run.request(domain.EnrolMissedControlPause)
		require.False(t, run.execute(h.repo, func() { run.request(domain.EnrolMissedControlRun) }))
		assert.Equal(t, domain.EnrolMissedControlRun, run.control())
		run.execute(h.repo, nil)
		assert.Equal(t, 3, h.journeys(id))
		task, err := run.tasks.Get(h.ctx, h.workspaceID, run.id)
		require.NoError(t, err)
		assert.EqualValues(t, 3, task.State.EnrolMissed.Enrolled)
	})
}
