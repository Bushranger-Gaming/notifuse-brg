package service

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/golang/mock/gomock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/domain/mocks"
	"github.com/Notifuse/notifuse/pkg/logger"
	pkgmocks "github.com/Notifuse/notifuse/pkg/mocks"
)

// fakeEnrolRepo is a list of addresses in the order a run takes them. Enrol removes the address,
// so NextBatch never brings it back, as the real selection does once a person is in the flow.
type fakeEnrolRepo struct {
	mu       sync.Mutex
	pending  []string
	declined map[string]bool
	enrolled []string
	counts   domain.EnrolMissedCounts
	enrolErr error
	// broken is the people whose own enrolment always fails.
	broken   map[string]bool
	lastSpec domain.EnrolMissedSpec
}

func (f *fakeEnrolRepo) Count(_ context.Context, _ string, spec domain.EnrolMissedSpec) (*domain.EnrolMissedCounts, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lastSpec = spec
	counts := f.counts
	return &counts, nil
}

func (f *fakeEnrolRepo) NextBatch(_ context.Context, _ string, spec domain.EnrolMissedSpec, limit int) ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lastSpec = spec
	if limit > len(f.pending) {
		limit = len(f.pending)
	}
	return append([]string(nil), f.pending[:limit]...), nil
}

func (f *fakeEnrolRepo) Enrol(_ context.Context, _ string, _ domain.EnrolMissedSpec, email string) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.enrolErr != nil {
		return false, f.enrolErr
	}
	if f.broken[email] {
		return false, errors.New("this one always fails")
	}
	if f.declined[email] {
		return false, nil
	}
	for i, pending := range f.pending {
		if pending == email {
			f.pending = append(f.pending[:i], f.pending[i+1:]...)
			break
		}
	}
	f.enrolled = append(f.enrolled, email)
	return true, nil
}

type fakeRunRepo struct {
	started  []*domain.Task
	existing *domain.Task
	latest   *domain.Task
	controls []string
	found    bool
}

func (f *fakeRunRepo) Start(_ context.Context, _ string, task *domain.Task) (*domain.Task, error) {
	if f.existing != nil {
		return f.existing, nil
	}
	task.ID = "task-1"
	f.started = append(f.started, task)
	return nil, nil
}

func (f *fakeRunRepo) Latest(context.Context, string, string) (*domain.Task, error) {
	return f.latest, nil
}

func (f *fakeRunRepo) SetControl(_ context.Context, _, _, control string) (bool, error) {
	f.controls = append(f.controls, control)
	return f.found, nil
}

func listTriggerAutomation(status domain.AutomationStatus) *domain.Automation {
	listID := "list-1"
	return &domain.Automation{
		ID:         "auto-1",
		Status:     status,
		RootNodeID: "root",
		Trigger: &domain.TimelineTriggerConfig{
			EventKind: "list.subscribed",
			ListID:    &listID,
			Frequency: domain.TriggerFrequencyOnce,
		},
	}
}

func TestEnrolMissedSpecFor(t *testing.T) {
	joined := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)

	t.Run("a list join trigger gives the spec, with the trigger's own conditions and frequency", func(t *testing.T) {
		automation := listTriggerAutomation(domain.AutomationStatusLive)
		automation.Trigger.Conditions = testTriggerConditionsService("country", "AU")
		spec, err := EnrolMissedSpecFor(automation, "", joined, domain.EnrolMissedOrderJoined)
		require.NoError(t, err)
		assert.Equal(t, "list-1", spec.ListID)
		assert.Equal(t, "once", spec.Frequency)
		assert.Equal(t, "root", spec.RootNodeID)
		assert.Same(t, automation.Trigger.Conditions, spec.Conditions)
		assert.Equal(t, joined, spec.JoinedAfter)
	})

	t.Run("an empty frequency is every_time, as the trigger generator reads it", func(t *testing.T) {
		automation := listTriggerAutomation(domain.AutomationStatusLive)
		automation.Trigger.Frequency = ""
		spec, err := EnrolMissedSpecFor(automation, "", joined, "")
		require.NoError(t, err)
		assert.Equal(t, "every_time", spec.Frequency)
	})

	for name, mutate := range map[string]func(*domain.Automation){
		"no trigger":        func(a *domain.Automation) { a.Trigger = nil },
		"no list":           func(a *domain.Automation) { a.Trigger.ListID = nil },
		"empty list":        func(a *domain.Automation) { empty := ""; a.Trigger.ListID = &empty },
		"an unsubscription": func(a *domain.Automation) { a.Trigger.EventKind = "list.unsubscribed" },
		"a custom event":    func(a *domain.Automation) { a.Trigger.EventKind = "custom_event" },
	} {
		t.Run("refused: "+name, func(t *testing.T) {
			automation := listTriggerAutomation(domain.AutomationStatusLive)
			mutate(automation)
			_, err := EnrolMissedSpecFor(automation, "", joined, "")
			var refused *domain.EnrolMissedRefusedError
			assert.True(t, errors.As(err, &refused))
		})
	}

	t.Run("refused: the trigger's list changed since the run started", func(t *testing.T) {
		_, err := EnrolMissedSpecFor(listTriggerAutomation(domain.AutomationStatusLive), "another-list", joined, "")
		var refused *domain.EnrolMissedRefusedError
		assert.True(t, errors.As(err, &refused))
	})
}

func newEnrolMissedService(t *testing.T) (*AutomationService, *mocks.MockAutomationRepository, *mocks.MockWorkspaceRepository, *fakeEnrolRepo, *fakeRunRepo) {
	t.Helper()
	ctrl := gomock.NewController(t)
	t.Cleanup(ctrl.Finish)
	repo := mocks.NewMockAutomationRepository(ctrl)
	auth := mocks.NewMockAuthService(ctrl)
	workspaces := mocks.NewMockWorkspaceRepository(ctrl)
	log := pkgmocks.NewMockLogger(ctrl)
	svc := NewAutomationService(repo, auth, workspaces, log, false)
	enrol := &fakeEnrolRepo{counts: domain.EnrolMissedCounts{WouldEnter: 7, AlreadyInFlow: 2}}
	runs := &fakeRunRepo{found: true}
	svc.SetEnrolMissed(enrol, runs)
	auth.EXPECT().AuthenticateUserForWorkspace(gomock.Any(), "ws").
		Return(context.Background(), &domain.User{}, automationTransitionUserWorkspace("ws"), nil).AnyTimes()
	return svc, repo, workspaces, enrol, runs
}

func startRequest(preview bool) *domain.EnrolMissedRequest {
	joined := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	req := &domain.EnrolMissedRequest{WorkspaceID: "ws", AutomationID: "auto-1", JoinedAfter: &joined, Preview: preview}
	_ = req.Validate()
	return req
}

func TestAutomationService_EnrolMissed_Permission(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()
	auth := mocks.NewMockAuthService(ctrl)
	svc := NewAutomationService(mocks.NewMockAutomationRepository(ctrl), auth, nil, pkgmocks.NewMockLogger(ctrl), false)
	svc.SetEnrolMissed(&fakeEnrolRepo{}, &fakeRunRepo{})
	readOnly := &domain.UserWorkspace{UserID: "u", WorkspaceID: "ws", Role: "member",
		Permissions: domain.UserPermissions{domain.PermissionResourceAutomations: {Read: true, Write: false}}}
	auth.EXPECT().AuthenticateUserForWorkspace(gomock.Any(), "ws").Return(context.Background(), &domain.User{}, readOnly, nil)

	_, err := svc.EnrolMissed(context.Background(), startRequest(false))
	var permissionErr *domain.PermissionError
	assert.True(t, errors.As(err, &permissionErr), "automations write is required")
}

func TestAutomationService_EnrolMissed_Start(t *testing.T) {
	ctx := context.Background()

	t.Run("preview counts and starts nothing", func(t *testing.T) {
		svc, repo, workspaces, enrol, runs := newEnrolMissedService(t)
		repo.EXPECT().GetByID(gomock.Any(), "ws", "auto-1").Return(listTriggerAutomation(domain.AutomationStatusLive), nil)
		workspaces.EXPECT().GetByID(gomock.Any(), "ws").Return(&domain.Workspace{}, nil)

		result, err := svc.EnrolMissed(ctx, startRequest(true))
		require.NoError(t, err)
		assert.True(t, result.Preview)
		assert.Equal(t, int64(7), result.Counts.WouldEnter)
		assert.Equal(t, int64(2), result.Counts.AlreadyInFlow)
		assert.Empty(t, runs.started, "a preview changes nothing")
		assert.Empty(t, enrol.enrolled)
		assert.Equal(t, domain.EnrolMissedOrderJoined, result.OrderField)
		assert.Equal(t, domain.DefaultEnrolMissedPerHour, result.PerHour)
	})

	t.Run("start queues a run with the state it needs to survive a restart", func(t *testing.T) {
		svc, repo, workspaces, _, runs := newEnrolMissedService(t)
		repo.EXPECT().GetByID(gomock.Any(), "ws", "auto-1").Return(listTriggerAutomation(domain.AutomationStatusLive), nil)
		workspaces.EXPECT().GetByID(gomock.Any(), "ws").Return(&domain.Workspace{}, nil)

		req := startRequest(false)
		req.PerHour = 100
		result, err := svc.EnrolMissed(ctx, req)
		require.NoError(t, err)
		assert.Equal(t, "task-1", result.TaskID)
		require.Len(t, runs.started, 1)
		task := runs.started[0]
		assert.Equal(t, domain.EnrolMissedTaskType, task.Type)
		assert.Equal(t, domain.TaskStatusPending, task.Status)
		state := task.State.EnrolMissed
		assert.Equal(t, "auto-1", state.AutomationID)
		assert.Equal(t, "list-1", state.ListID)
		assert.Equal(t, 100, state.PerHour)
		assert.Equal(t, int64(7), state.WouldEnterAtStart)
		assert.True(t, state.JoinedAfter.Equal(*req.JoinedAfter))
	})

	t.Run("a workspace that labels lifetime deposits orders by that field", func(t *testing.T) {
		svc, repo, workspaces, enrol, _ := newEnrolMissedService(t)
		repo.EXPECT().GetByID(gomock.Any(), "ws", "auto-1").Return(listTriggerAutomation(domain.AutomationStatusLive), nil)
		workspaces.EXPECT().GetByID(gomock.Any(), "ws").Return(&domain.Workspace{Settings: domain.WorkspaceSettings{
			CustomFieldLabels: map[string]string{"custom_number_3": "Lifetime deposits", "custom_number_1": "Age"},
		}}, nil)

		result, err := svc.EnrolMissed(ctx, startRequest(true))
		require.NoError(t, err)
		assert.Equal(t, "custom_number_3", result.OrderField)
		assert.Equal(t, "custom_number_3", enrol.lastSpec.OrderField)
	})

	t.Run("a flow that is not live is refused", func(t *testing.T) {
		svc, repo, _, _, runs := newEnrolMissedService(t)
		repo.EXPECT().GetByID(gomock.Any(), "ws", "auto-1").Return(listTriggerAutomation(domain.AutomationStatusPaused), nil)
		_, err := svc.EnrolMissed(ctx, startRequest(false))
		var refused *domain.EnrolMissedRefusedError
		assert.True(t, errors.As(err, &refused))
		assert.Empty(t, runs.started)
	})

	t.Run("a flow without a list trigger is refused", func(t *testing.T) {
		svc, repo, workspaces, _, _ := newEnrolMissedService(t)
		automation := listTriggerAutomation(domain.AutomationStatusLive)
		automation.Trigger.EventKind = "email.opened"
		repo.EXPECT().GetByID(gomock.Any(), "ws", "auto-1").Return(automation, nil)
		workspaces.EXPECT().GetByID(gomock.Any(), "ws").Return(&domain.Workspace{}, nil)
		_, err := svc.EnrolMissed(ctx, startRequest(false))
		var refused *domain.EnrolMissedRefusedError
		assert.True(t, errors.As(err, &refused))
	})

	t.Run("nobody to enrol starts no run", func(t *testing.T) {
		svc, repo, workspaces, enrol, runs := newEnrolMissedService(t)
		enrol.counts = domain.EnrolMissedCounts{AlreadyInFlow: 5}
		repo.EXPECT().GetByID(gomock.Any(), "ws", "auto-1").Return(listTriggerAutomation(domain.AutomationStatusLive), nil)
		workspaces.EXPECT().GetByID(gomock.Any(), "ws").Return(&domain.Workspace{}, nil)
		result, err := svc.EnrolMissed(ctx, startRequest(false))
		require.NoError(t, err)
		assert.Empty(t, result.TaskID)
		assert.Empty(t, runs.started)
	})

	t.Run("a run in progress answers with its id", func(t *testing.T) {
		svc, repo, workspaces, _, runs := newEnrolMissedService(t)
		runs.existing = &domain.Task{ID: "running-task"}
		repo.EXPECT().GetByID(gomock.Any(), "ws", "auto-1").Return(listTriggerAutomation(domain.AutomationStatusLive), nil)
		workspaces.EXPECT().GetByID(gomock.Any(), "ws").Return(&domain.Workspace{}, nil)
		_, err := svc.EnrolMissed(ctx, startRequest(false))
		var running *domain.EnrolMissedRunningError
		require.True(t, errors.As(err, &running))
		assert.Equal(t, "running-task", running.TaskID)
	})
}

func TestAutomationService_EnrolMissed_Steer(t *testing.T) {
	ctx := context.Background()
	steer := func(action string) *domain.EnrolMissedRequest {
		req := &domain.EnrolMissedRequest{WorkspaceID: "ws", AutomationID: "auto-1", Action: action}
		require.NoError(t, req.Validate())
		return req
	}
	active := &domain.Task{ID: "task-9", Status: domain.TaskStatusPending, State: &domain.TaskState{EnrolMissed: &domain.EnrolMissedState{PerHour: 250}}}

	for action, want := range map[string]string{
		domain.EnrolMissedActionPause:  domain.EnrolMissedControlPause,
		domain.EnrolMissedActionResume: domain.EnrolMissedControlRun,
		domain.EnrolMissedActionStop:   domain.EnrolMissedControlStop,
	} {
		t.Run(action, func(t *testing.T) {
			svc, repo, _, _, runs := newEnrolMissedService(t)
			runs.latest = active
			repo.EXPECT().GetByID(gomock.Any(), "ws", "auto-1").Return(listTriggerAutomation(domain.AutomationStatusLive), nil)
			result, err := svc.EnrolMissed(ctx, steer(action))
			require.NoError(t, err)
			assert.Equal(t, []string{want}, runs.controls)
			assert.Equal(t, want, result.Control)
		})
	}

	t.Run("no run, or a finished one, is refused", func(t *testing.T) {
		for _, latest := range []*domain.Task{nil, {ID: "t", Status: domain.TaskStatusCompleted}, {ID: "t", Status: domain.TaskStatusFailed}} {
			svc, repo, _, _, runs := newEnrolMissedService(t)
			runs.latest = latest
			repo.EXPECT().GetByID(gomock.Any(), "ws", "auto-1").Return(listTriggerAutomation(domain.AutomationStatusLive), nil)
			_, err := svc.EnrolMissed(ctx, steer(domain.EnrolMissedActionStop))
			var refused *domain.EnrolMissedRefusedError
			assert.True(t, errors.As(err, &refused))
			assert.Empty(t, runs.controls)
		}
	})

	t.Run("status reads the run and what is left", func(t *testing.T) {
		svc, repo, _, _, runs := newEnrolMissedService(t)
		runs.latest = &domain.Task{ID: "task-9", Status: domain.TaskStatusRunning, State: &domain.TaskState{
			Message:     "Enrolling: 3 enrolled, 0 declined",
			EnrolMissed: &domain.EnrolMissedState{ListID: "list-1", PerHour: 250, Enrolled: 3, OrderField: "joined_at"},
		}}
		repo.EXPECT().GetByID(gomock.Any(), "ws", "auto-1").Return(listTriggerAutomation(domain.AutomationStatusLive), nil)
		result, err := svc.EnrolMissed(ctx, steer(domain.EnrolMissedActionStatus))
		require.NoError(t, err)
		assert.Equal(t, "running", result.Status)
		assert.Equal(t, int64(3), result.Enrolled)
		require.NotNil(t, result.Counts)
		assert.Equal(t, int64(7), result.Counts.WouldEnter)
	})
}

// fakeTaskStore is the stored task a processor reads and saves.
type fakeTaskStore struct {
	domain.TaskRepository
	mu      sync.Mutex
	control string
	gone    bool
	getErr  error
	saves   int
}

func (f *fakeTaskStore) Get(context.Context, string, string) (*domain.Task, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.gone {
		return nil, errors.New("task not found")
	}
	if f.getErr != nil {
		return nil, f.getErr
	}
	return &domain.Task{State: &domain.TaskState{EnrolMissed: &domain.EnrolMissedState{Control: f.control}}}, nil
}

func (f *fakeTaskStore) SaveState(context.Context, string, string, float64, *domain.TaskState) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.saves++
	return nil
}

func newProcessorTest(t *testing.T, automation *domain.Automation, enrol *fakeEnrolRepo, store *fakeTaskStore, now *time.Time) *EnrolMissedProcessor {
	t.Helper()
	ctrl := gomock.NewController(t)
	t.Cleanup(ctrl.Finish)
	repo := mocks.NewMockAutomationRepository(ctrl)
	repo.EXPECT().GetByID(gomock.Any(), "ws", "auto-1").Return(automation, nil).AnyTimes()
	proc := NewEnrolMissedProcessor(enrol, repo, store, logger.NewLoggerWithLevel("disabled"))
	proc.SetClock(func() time.Time { return *now })
	return proc
}

func newRunTask(perHour int) *domain.Task {
	return &domain.Task{ID: "task-1", WorkspaceID: "ws", State: &domain.TaskState{EnrolMissed: &domain.EnrolMissedState{
		AutomationID: "auto-1", ListID: "list-1", PerHour: perHour, OrderField: domain.EnrolMissedOrderJoined,
		JoinedAfter: time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC), WouldEnterAtStart: 10,
	}}}
}

func TestEnrolMissedProcessor(t *testing.T) {
	ctx := context.Background()
	start := time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC)
	people := func(n int) []string {
		out := make([]string, n)
		for i := range out {
			out[i] = string(rune('a'+i)) + "@example.com"
		}
		return out
	}

	t.Run("paces by its own clock and tells the task system when the next person is due", func(t *testing.T) {
		now := start
		enrol := &fakeEnrolRepo{pending: people(10)}
		proc := newProcessorTest(t, listTriggerAutomation(domain.AutomationStatusLive), enrol, &fakeTaskStore{}, &now)
		task := newRunTask(250) // one every 14.4 s

		done, err := proc.Process(ctx, task, now.Add(time.Hour))
		require.NoError(t, err)
		assert.False(t, done)
		assert.Len(t, enrol.enrolled, 1)
		require.NotNil(t, task.NextRunAfter)
		assert.True(t, task.NextRunAfter.Equal(start.Add(14400*time.Millisecond)))

		now = start.Add(10 * time.Second)
		_, err = proc.Process(ctx, task, now.Add(time.Hour))
		require.NoError(t, err)
		assert.Len(t, enrol.enrolled, 1, "not due yet")

		now = start.Add(75 * time.Second)
		_, err = proc.Process(ctx, task, now.Add(time.Hour))
		require.NoError(t, err)
		assert.Len(t, enrol.enrolled, 6, "due at 14.4, 28.8, 43.2, 57.6 and 72.0 s")
		assert.Equal(t, int64(6), task.State.EnrolMissed.Enrolled)
	})

	t.Run("a long gap is not made up in a burst", func(t *testing.T) {
		now := start
		enrol := &fakeEnrolRepo{pending: people(10)}
		proc := newProcessorTest(t, listTriggerAutomation(domain.AutomationStatusLive), enrol, &fakeTaskStore{}, &now)
		task := newRunTask(250)
		_, err := proc.Process(ctx, task, now.Add(time.Hour))
		require.NoError(t, err)

		now = start.Add(8 * time.Hour)
		_, err = proc.Process(ctx, task, now.Add(time.Hour))
		require.NoError(t, err)
		assert.Len(t, enrol.enrolled, 2)
	})

	t.Run("finishes when nobody is left", func(t *testing.T) {
		now := start
		enrol := &fakeEnrolRepo{}
		proc := newProcessorTest(t, listTriggerAutomation(domain.AutomationStatusLive), enrol, &fakeTaskStore{}, &now)
		task := newRunTask(250)
		done, err := proc.Process(ctx, task, now.Add(time.Hour))
		require.NoError(t, err)
		assert.True(t, done)
		assert.Equal(t, float64(100), task.Progress)
	})

	t.Run("a control request that cannot be read enrols nobody, and the run tries again", func(t *testing.T) {
		now := start
		enrol := &fakeEnrolRepo{pending: people(5)}
		store := &fakeTaskStore{getErr: errors.New("connection refused")}
		proc := newProcessorTest(t, listTriggerAutomation(domain.AutomationStatusLive), enrol, store, &now)
		task := newRunTask(250)

		done, err := proc.Process(ctx, task, now.Add(time.Hour))
		require.NoError(t, err)
		assert.False(t, done)
		assert.Empty(t, enrol.enrolled, "a stop may be there, unseen")
		require.NotNil(t, task.NextRunAfter)
	})

	t.Run("pause defers, stop finishes, a deleted task stops", func(t *testing.T) {
		now := start
		enrol := &fakeEnrolRepo{pending: people(5)}
		store := &fakeTaskStore{control: domain.EnrolMissedControlPause}
		proc := newProcessorTest(t, listTriggerAutomation(domain.AutomationStatusLive), enrol, store, &now)
		task := newRunTask(250)

		done, err := proc.Process(ctx, task, now.Add(time.Hour))
		require.NoError(t, err)
		assert.False(t, done)
		assert.Empty(t, enrol.enrolled)
		require.NotNil(t, task.NextRunAfter)
		assert.True(t, task.NextRunAfter.After(now.Add(9 * time.Minute)))
		assert.Equal(t, domain.EnrolMissedControlPause, task.State.EnrolMissed.Control)

		store.control = domain.EnrolMissedControlStop
		done, err = proc.Process(ctx, task, now.Add(time.Hour))
		require.NoError(t, err)
		assert.True(t, done)
		assert.Empty(t, enrol.enrolled)

		store.control, store.gone = "", true
		done, err = proc.Process(ctx, newRunTask(250), now.Add(time.Hour))
		require.NoError(t, err)
		assert.True(t, done)
		assert.Empty(t, enrol.enrolled)
	})

	t.Run("waits for a flow that is not live", func(t *testing.T) {
		now := start
		enrol := &fakeEnrolRepo{pending: people(5)}
		proc := newProcessorTest(t, listTriggerAutomation(domain.AutomationStatusPaused), enrol, &fakeTaskStore{}, &now)
		task := newRunTask(250)
		done, err := proc.Process(ctx, task, now.Add(time.Hour))
		require.NoError(t, err)
		assert.False(t, done)
		assert.Empty(t, enrol.enrolled)
		require.NotNil(t, task.NextRunAfter)
		assert.True(t, task.NextRunAfter.After(now))
	})

	t.Run("a failed enrolment is retried later, not failed, and not logged with an address", func(t *testing.T) {
		now := start
		enrol := &fakeEnrolRepo{pending: people(3), enrolErr: errors.New("lock timeout")}
		proc := newProcessorTest(t, listTriggerAutomation(domain.AutomationStatusLive), enrol, &fakeTaskStore{}, &now)
		task := newRunTask(250)
		done, err := proc.Process(ctx, task, now.Add(time.Hour))
		require.NoError(t, err)
		assert.False(t, done)
		require.NotNil(t, task.NextRunAfter)
		assert.True(t, task.NextRunAfter.After(now))
	})

	t.Run("a person whose enrolment always fails does not hold up the ones behind", func(t *testing.T) {
		now := start
		list := people(3)
		enrol := &fakeEnrolRepo{pending: append([]string(nil), list...), broken: map[string]bool{list[0]: true}}
		proc := newProcessorTest(t, listTriggerAutomation(domain.AutomationStatusLive), enrol, &fakeTaskStore{}, &now)
		task := newRunTask(250)
		for pass := 0; pass < 2; pass++ {
			_, err := proc.Process(ctx, task, now.Add(time.Hour))
			require.NoError(t, err)
			now = now.Add(20 * time.Second)
		}
		assert.Equal(t, []string{list[1], list[2]}, enrol.enrolled)
	})

	t.Run("a declined person is counted and the next one is enrolled", func(t *testing.T) {
		now := start
		list := people(3)
		enrol := &fakeEnrolRepo{pending: append([]string(nil), list...), declined: map[string]bool{list[0]: true}}
		proc := newProcessorTest(t, listTriggerAutomation(domain.AutomationStatusLive), enrol, &fakeTaskStore{}, &now)
		task := newRunTask(250)
		_, err := proc.Process(ctx, task, now.Add(time.Hour))
		require.NoError(t, err)
		assert.Equal(t, []string{list[1]}, enrol.enrolled)
		assert.Equal(t, int64(1), task.State.EnrolMissed.Refused)
	})

	t.Run("a trigger that changed under the run stops it with an error", func(t *testing.T) {
		now := start
		automation := listTriggerAutomation(domain.AutomationStatusLive)
		other := "another-list"
		automation.Trigger.ListID = &other
		proc := newProcessorTest(t, automation, &fakeEnrolRepo{pending: people(3)}, &fakeTaskStore{}, &now)
		_, err := proc.Process(ctx, newRunTask(250), now.Add(time.Hour))
		assert.Error(t, err)
	})

	t.Run("without state it fails", func(t *testing.T) {
		now := start
		proc := newProcessorTest(t, listTriggerAutomation(domain.AutomationStatusLive), &fakeEnrolRepo{}, &fakeTaskStore{}, &now)
		_, err := proc.Process(ctx, &domain.Task{WorkspaceID: "ws", State: &domain.TaskState{}}, now.Add(time.Hour))
		assert.Error(t, err)
	})

	t.Run("only its own task type", func(t *testing.T) {
		proc := NewEnrolMissedProcessor(nil, nil, nil, logger.NewLoggerWithLevel("disabled"))
		assert.True(t, proc.CanProcess(domain.EnrolMissedTaskType))
		assert.False(t, proc.CanProcess("send_broadcast"))
	})
}
