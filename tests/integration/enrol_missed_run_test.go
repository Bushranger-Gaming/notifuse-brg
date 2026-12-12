package integration

import (
	"context"
	"encoding/json"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/repository"
	"github.com/Notifuse/notifuse/internal/service"
	"github.com/Notifuse/notifuse/pkg/logger"
)

// fakeRunTasks stands in for the task table, for the parts of the processor that only read the
// stored run and save its state. The selection and the enrolment it drives are the real ones.
type fakeRunTasks struct {
	domain.TaskRepository
	mu      sync.Mutex
	stored  []byte // JSON of the stored task
	control string
	deleted bool
}

func newFakeRunTasks(task *domain.Task) *fakeRunTasks {
	f := &fakeRunTasks{}
	f.store(task)
	return f
}

func (f *fakeRunTasks) store(task *domain.Task) {
	raw, err := json.Marshal(task)
	if err != nil {
		panic(err)
	}
	f.stored = raw
}

func (f *fakeRunTasks) Get(ctx context.Context, workspace, id string) (*domain.Task, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.deleted {
		return nil, domain.ErrTaskNotFound
	}
	var task domain.Task
	if err := json.Unmarshal(f.stored, &task); err != nil {
		return nil, err
	}
	if task.State != nil && task.State.EnrolMissed != nil {
		task.State.EnrolMissed.Control = f.control
	}
	return &task, nil
}

func (f *fakeRunTasks) SaveState(ctx context.Context, workspace, id string, progress float64, state *domain.TaskState) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	var task domain.Task
	if err := json.Unmarshal(f.stored, &task); err != nil {
		return err
	}
	task.Progress = progress
	task.State = state
	f.store(&task)
	return nil
}

func (f *fakeRunTasks) setControl(control string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.control = control
}

// fakeClock is the processor's clock, moved by hand.
type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

// cancelAfterEnrolments cancels a context once n people have been enrolled through it, which is
// how the test kills a run halfway.
type cancelAfterEnrolments struct {
	domain.EnrolMissedRepository
	mu     sync.Mutex
	left   int
	cancel context.CancelFunc
}

func (c *cancelAfterEnrolments) Enrol(ctx context.Context, workspaceID string, spec domain.EnrolMissedSpec, email string) (bool, error) {
	c.mu.Lock()
	if c.left <= 0 {
		c.mu.Unlock()
		c.cancel()
		return false, ctx.Err()
	}
	c.left--
	c.mu.Unlock()
	return c.EnrolMissedRepository.Enrol(ctx, workspaceID, spec, email)
}

type enrolRun struct {
	h     *enrolMissedHarness
	task  *domain.Task
	tasks *fakeRunTasks
	clock *fakeClock
	proc  *service.EnrolMissedProcessor
}

func (h *enrolMissedHarness) newRun(automationID string, joinedAfter time.Time, perHour int, clock *fakeClock) *enrolRun {
	state := &domain.EnrolMissedState{
		AutomationID: automationID,
		ListID:       h.listID,
		JoinedAfter:  joinedAfter,
		PerHour:      perHour,
		OrderField:   domain.EnrolMissedOrderJoined,
	}
	task := &domain.Task{
		ID:          uuid.New().String(),
		WorkspaceID: h.workspaceID,
		Type:        domain.EnrolMissedTaskType,
		State:       &domain.TaskState{EnrolMissed: state},
	}
	tasks := newFakeRunTasks(task)
	run := &enrolRun{h: h, task: task, tasks: tasks, clock: clock}
	run.proc = h.processor(h.repo, tasks, clock)
	return run
}

func (h *enrolMissedHarness) processor(repo domain.EnrolMissedRepository, tasks domain.TaskRepository, clock *fakeClock) *service.EnrolMissedProcessor {
	automations := repository.NewAutomationRepositoryWithDB(h.db, service.NewAutomationTriggerGenerator(service.NewQueryBuilder()))
	proc := service.NewEnrolMissedProcessor(repo, automations, tasks, logger.NewLoggerWithLevel("disabled"))
	proc.SetClock(clock.Now)
	return proc
}

// step is one execution of the run, as the task system would give it: a task read back from the
// store, a time budget from the fake clock, and then whatever the processor leaves in the task.
func (r *enrolRun) step(t *testing.T) (done bool, task *domain.Task) {
	t.Helper()
	stored, err := r.tasks.Get(context.Background(), r.h.workspaceID, r.task.ID)
	require.NoError(t, err)
	stored.NextRunAfter = nil
	done, err = r.proc.Process(context.Background(), stored, r.clock.Now().Add(time.Hour))
	require.NoError(t, err)
	// What ExecuteTask does with a processor that is not done: the state is written back.
	r.tasks.mu.Lock()
	r.tasks.store(stored)
	r.tasks.mu.Unlock()
	return done, stored
}

func (r *enrolRun) state(t *testing.T) *domain.EnrolMissedState {
	stored, err := r.tasks.Get(context.Background(), r.h.workspaceID, r.task.ID)
	require.NoError(t, err)
	return stored.State.EnrolMissed
}

// pausedFlow is a flow that was live, was paused and is live again, with n people who joined its
// list in between.
func (h *enrolMissedHarness) pausedFlow(frequency string, n int, cutoff time.Time) (id, root string, emails []string) {
	id, root = h.newFlow(frequency, nil)
	h.activate(id)
	h.pause(id)
	for i := 0; i < n; i++ {
		email := uniqueEmail("m")
		h.member(email, "active", cutoff.Add(time.Duration(i+1)*time.Minute), nil)
		emails = append(emails, email)
	}
	h.activate(id)
	return id, root, emails
}

func TestEnrolMissedRunPace(t *testing.T) {
	h := newEnrolMissedHarness(t)
	cutoff := time.Now().UTC().Add(-48 * time.Hour)
	id, _, _ := h.pausedFlow("once", 12, cutoff)
	clock := &fakeClock{t: time.Now().UTC()}
	run := h.newRun(id, cutoff, 250, clock) // one every 14.4 s

	done, task := run.step(t)
	assert.False(t, done)
	assert.Equal(t, 1, h.journeys(id), "the first person is due at once")
	require.NotNil(t, task.NextRunAfter, "the run says when the next person is due")
	assert.WithinDuration(t, clock.Now().Add(14400*time.Millisecond), *task.NextRunAfter, time.Millisecond)

	clock.Advance(10 * time.Second)
	run.step(t)
	assert.Equal(t, 1, h.journeys(id), "not due yet")

	clock.Advance(5 * time.Second) // 15 s after the start
	run.step(t)
	assert.Equal(t, 2, h.journeys(id), "due after 14.4 s")

	clock.Advance(60 * time.Second) // credit for 4 more: due at 28.8, 43.2, 57.6, 72.0 (<= 75)
	run.step(t)
	assert.Equal(t, 6, h.journeys(id), "a late tick is made up for, at the pace and not in a burst")

	// After a long stop the credit is capped: no burst of hundreds.
	clock.Advance(6 * time.Hour)
	run.step(t)
	assert.Equal(t, 7, h.journeys(id), "after a long gap the run restarts at its pace")

	state := run.state(t)
	assert.Equal(t, int64(7), state.Enrolled)
	assert.Equal(t, 7, h.enrolledStat(id), "the enrolled count is the flow's own")
	assert.Equal(t, 7, h.startEvents(id), "each person has a timeline event")
}

func TestEnrolMissedRunFinishes(t *testing.T) {
	h := newEnrolMissedHarness(t)
	cutoff := time.Now().UTC().Add(-48 * time.Hour)
	id, _, _ := h.pausedFlow("once", 3, cutoff)
	clock := &fakeClock{t: time.Now().UTC()}
	run := h.newRun(id, cutoff, domain.MaxEnrolMissedPerHour, clock)

	finished := false
	for i := 0; i < 10 && !finished; i++ {
		finished, _ = run.step(t)
		clock.Advance(2 * time.Second)
	}
	assert.True(t, finished, "nobody is left")
	assert.Equal(t, 3, h.journeys(id))

	// Running it again, even as a brand-new run, enrols nobody twice.
	again := h.newRun(id, cutoff, domain.MaxEnrolMissedPerHour, clock)
	done, _ := again.step(t)
	assert.True(t, done)
	assert.Equal(t, 3, h.journeys(id))
	assert.Equal(t, 3, h.enrolledStat(id))
}

func TestEnrolMissedRunKilledAndResumed(t *testing.T) {
	h := newEnrolMissedHarness(t)
	cutoff := time.Now().UTC().Add(-48 * time.Hour)
	id, _, emails := h.pausedFlow("every_time", 10, cutoff)
	clock := &fakeClock{t: time.Now().UTC()}

	// First execution: killed after four people. The context is cancelled under it, as a restart does.
	run := h.newRun(id, cutoff, domain.MaxEnrolMissedPerHour, clock)
	ctx, cancel := context.WithCancel(context.Background())
	killer := &cancelAfterEnrolments{EnrolMissedRepository: h.repo, left: 4, cancel: cancel}
	proc := h.processor(killer, run.tasks, clock)
	run.credit(30 * time.Second) // credit for all of them, so only the kill stops the run
	stored, err := run.tasks.Get(ctx, h.workspaceID, run.task.ID)
	require.NoError(t, err)
	_, err = proc.Process(ctx, stored, clock.Now().Add(time.Hour))
	require.Error(t, err, "the run was cut short")
	assert.Equal(t, 4, h.journeys(id))

	// A new process picks the run up from what is stored and from the data.
	for i := 0; i < 20; i++ {
		clock.Advance(2 * time.Second)
		if done, _ := run.step(t); done {
			break
		}
	}
	assert.Equal(t, 10, h.journeys(id), "everyone entered")
	for _, email := range emails {
		assert.Equal(t, 1, h.count(`SELECT COUNT(*) FROM contact_automations WHERE automation_id = $1 AND contact_email = $2`, id, email),
			"nobody twice, also under every_time")
	}
	assert.Equal(t, 10, h.enrolledStat(id))
}

func TestEnrolMissedTwoRunsAtOnce(t *testing.T) {
	h := newEnrolMissedHarness(t)
	cutoff := time.Now().UTC().Add(-48 * time.Hour)
	id, _, _ := h.pausedFlow("every_time", 30, cutoff)
	clock := &fakeClock{t: time.Now().UTC()}
	first := h.newRun(id, cutoff, domain.MaxEnrolMissedPerHour, clock)
	second := h.newRun(id, cutoff, domain.MaxEnrolMissedPerHour, clock)

	first.credit(40 * time.Second)
	second.credit(40 * time.Second)
	var wg sync.WaitGroup
	for _, run := range []*enrolRun{first, second} {
		wg.Add(1)
		go func(run *enrolRun) {
			defer wg.Done()
			for i := 0; i < 10; i++ {
				stored, err := run.tasks.Get(context.Background(), h.workspaceID, run.task.ID)
				if err != nil {
					return
				}
				stored.NextRunAfter = nil
				if done, err := run.proc.Process(context.Background(), stored, clock.Now().Add(time.Hour)); err != nil || done {
					return
				}
				run.tasks.mu.Lock()
				run.tasks.store(stored)
				run.tasks.mu.Unlock()
			}
		}(run)
	}
	wg.Wait()

	assert.Equal(t, 30, h.journeys(id), "30 people, 30 journeys: nobody twice")
	assert.Equal(t, 30, h.count(`SELECT COUNT(DISTINCT contact_email) FROM contact_automations WHERE automation_id = $1`, id))
	assert.Equal(t, 30, h.enrolledStat(id))
	assert.Equal(t, 30, h.startEvents(id))
}

func TestEnrolMissedRunJoinedLiveDuringRun(t *testing.T) {
	for _, frequency := range []string{"once", "every_time"} {
		t.Run(frequency, func(t *testing.T) {
			h := newEnrolMissedHarness(t)
			cutoff := time.Now().UTC().Add(-48 * time.Hour)
			id, _, _ := h.pausedFlow(frequency, 5, cutoff)
			clock := &fakeClock{t: time.Now().UTC()}
			run := h.newRun(id, cutoff, domain.MaxEnrolMissedPerHour, clock)

			run.step(t)
			require.Equal(t, 1, h.journeys(id))

			// Someone joins now, through the live trigger, in the middle of the run.
			late := uniqueEmail("late")
			h.member(late, "active", time.Now().UTC(), nil)
			require.True(t, h.inFlow(id, late), "the live trigger enrolled them")

			for i := 0; i < 20; i++ {
				clock.Advance(2 * time.Second)
				if done, _ := run.step(t); done {
					break
				}
			}
			assert.Equal(t, 6, h.journeys(id), "five from the pause and the one who joined live, each once")
			assert.Equal(t, 1, h.count(`SELECT COUNT(*) FROM contact_automations WHERE automation_id = $1 AND contact_email = $2`, id, late))
			assert.Equal(t, 6, h.enrolledStat(id))
		})
	}
}

func TestEnrolMissedRunControl(t *testing.T) {
	h := newEnrolMissedHarness(t)
	cutoff := time.Now().UTC().Add(-48 * time.Hour)
	id, _, _ := h.pausedFlow("once", 6, cutoff)
	clock := &fakeClock{t: time.Now().UTC()}
	run := h.newRun(id, cutoff, domain.MaxEnrolMissedPerHour, clock)

	run.step(t)
	require.Equal(t, 1, h.journeys(id))

	run.tasks.setControl(domain.EnrolMissedControlPause)
	clock.Advance(10 * time.Second)
	done, task := run.step(t)
	assert.False(t, done)
	assert.Equal(t, 1, h.journeys(id), "a paused run enrols nobody")
	require.NotNil(t, task.NextRunAfter)
	assert.True(t, task.NextRunAfter.After(clock.Now().Add(9*time.Minute)), "and is not asked for again soon")
	assert.Equal(t, domain.EnrolMissedControlPause, task.State.EnrolMissed.Control, "the request is kept when the state is written back")

	run.tasks.setControl(domain.EnrolMissedControlRun)
	clock.Advance(10 * time.Second)
	run.step(t)
	assert.Greater(t, h.journeys(id), 1, "resumed")

	// A flow that is paused again is waited for, not failed and not enrolled into.
	h.pause(id)
	before := h.journeys(id)
	clock.Advance(10 * time.Second)
	done, task = run.step(t)
	assert.False(t, done)
	assert.Equal(t, before, h.journeys(id))
	require.NotNil(t, task.NextRunAfter)
	h.activate(id)

	run.tasks.setControl(domain.EnrolMissedControlStop)
	done, _ = run.step(t)
	assert.True(t, done, "stopped")
	assert.Equal(t, before, h.journeys(id))

	// Deleting the task from the task list stops it too.
	other := h.newRun(id, cutoff, domain.MaxEnrolMissedPerHour, clock)
	other.tasks.deleted = true
	stored := &domain.Task{ID: other.task.ID, WorkspaceID: h.workspaceID, State: other.task.State}
	done, err := other.proc.Process(context.Background(), stored, clock.Now().Add(time.Hour))
	require.NoError(t, err)
	assert.True(t, done)
	assert.Equal(t, before, h.journeys(id))
}

// credit gives the run the pacing credit of d: its next person was due d ago.
func (r *enrolRun) credit(d time.Duration) {
	due := r.clock.Now().Add(-d)
	r.task.State.EnrolMissed.NextDueAt = &due
	r.tasks.mu.Lock()
	defer r.tasks.mu.Unlock()
	r.tasks.store(r.task)
}
