package service

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/pkg/logger"
)

const (
	// enrolMissedMargin stops a slice a little before its time is up, so the state is saved
	// comfortably inside it.
	enrolMissedMargin = 5 * time.Second
	// enrolMissedBatch is how many candidates one look at the list brings back. A slice only ever
	// uses the first that is not declined; the rest cover declines.
	enrolMissedBatch = 10
	// enrolMissedMaxPerSlice bounds one execution, whatever the pace says.
	enrolMissedMaxPerSlice = 500
	// enrolMissedMaxCredit is how far behind the clock the pacing may fall before it is moved
	// up to now: after a long pause or an outage the run goes on at its pace, not in a burst.
	enrolMissedMaxCredit = 2 * time.Minute
	// enrolMissedPausedRecheck is how long a paused run waits before looking at its control
	// request again. Resuming makes the run due at once; this is the fallback for a resume that
	// arrived in the moment the paused execution was handing its task back.
	enrolMissedPausedRecheck = 10 * time.Minute
	// enrolMissedNotLiveWait is how long a run waits for a flow that is not live.
	enrolMissedNotLiveWait = time.Minute
	// enrolMissedErrorWait is how long a run waits after an enrolment failed for a reason that
	// is not the person's (a lock timeout, a dropped connection).
	enrolMissedErrorWait = 30 * time.Second
)

// EnrolMissedProcessor runs the task that enrols, at a set pace, the people who joined a paused
// automation's list while its trigger was dropped.
//
// Everything that matters survives in the database, not in the run: who is left to enrol is
// computed from the tables every time (a person already in the flow is never selected), so a run
// that is killed, restarted or started twice picks up where the data says it is. The task state
// holds only the settings, the counters and the pacing credit.
type EnrolMissedProcessor struct {
	repo           domain.EnrolMissedRepository
	automationRepo domain.AutomationRepository
	taskRepo       domain.TaskRepository
	logger         logger.Logger
	now            func() time.Time
}

// NewEnrolMissedProcessor creates the processor.
func NewEnrolMissedProcessor(
	repo domain.EnrolMissedRepository,
	automationRepo domain.AutomationRepository,
	taskRepo domain.TaskRepository,
	log logger.Logger,
) *EnrolMissedProcessor {
	return &EnrolMissedProcessor{
		repo:           repo,
		automationRepo: automationRepo,
		taskRepo:       taskRepo,
		logger:         log,
		now:            time.Now,
	}
}

// CanProcess implements domain.TaskProcessor.
func (p *EnrolMissedProcessor) CanProcess(taskType string) bool {
	return taskType == domain.EnrolMissedTaskType
}

func isNotFoundError(err error) bool {
	return errors.Is(err, domain.ErrTaskNotFound) || strings.Contains(err.Error(), "not found")
}

// EnrolMissedSpecFor builds what the repository needs from the automation as it is now, and
// refuses an automation whose trigger is not the join of the run's list. The conditions are the
// trigger's current ones, so an edit made during a run is honoured by the people still to come.
func EnrolMissedSpecFor(automation *domain.Automation, listID string, joinedAfter time.Time, orderField string) (domain.EnrolMissedSpec, error) {
	trigger := automation.Trigger
	if trigger == nil || trigger.ListID == nil || *trigger.ListID == "" {
		return domain.EnrolMissedSpec{}, &domain.EnrolMissedRefusedError{Message: "the automation has no list trigger"}
	}
	switch trigger.EventKind {
	case "list.subscribed", "list.confirmed", "list.resubscribed":
	default:
		return domain.EnrolMissedSpec{}, &domain.EnrolMissedRefusedError{Message: "the automation's trigger is not someone joining a list"}
	}
	if listID != "" && *trigger.ListID != listID {
		return domain.EnrolMissedSpec{}, &domain.EnrolMissedRefusedError{Message: "the automation's trigger list has changed"}
	}
	frequency := string(trigger.Frequency)
	if frequency == "" {
		frequency = string(domain.TriggerFrequencyEveryTime)
	}
	return domain.EnrolMissedSpec{
		AutomationID: automation.ID,
		RootNodeID:   automation.RootNodeID,
		Frequency:    frequency,
		ListID:       *trigger.ListID,
		JoinedAfter:  joinedAfter,
		Conditions:   trigger.Conditions,
		OrderField:   orderField,
	}, nil
}

// Process implements domain.TaskProcessor.
//
// One execution enrols whoever is due, then tells the task system when the next person is due
// (task.NextRunAfter) so that the run is paced by its own clock and not by the scheduler's tick.
// It returns true only when nobody is left to enrol or the run was stopped.
func (p *EnrolMissedProcessor) Process(ctx context.Context, task *domain.Task, timeoutAt time.Time) (bool, error) {
	if task.State == nil || task.State.EnrolMissed == nil {
		return false, fmt.Errorf("the run has no state")
	}
	state := task.State.EnrolMissed
	perHour := state.PerHour
	if perHour <= 0 {
		perHour = domain.DefaultEnrolMissedPerHour
	}
	interval := time.Hour / time.Duration(perHour)

	automation, err := p.automationRepo.GetByID(ctx, task.WorkspaceID, state.AutomationID)
	if err != nil {
		if isNotFoundError(err) {
			return p.finish(task, state, "The automation no longer exists"), nil
		}
		return false, fmt.Errorf("failed to load the automation: %w", err)
	}
	spec, err := EnrolMissedSpecFor(automation, state.ListID, state.JoinedAfter, state.OrderField)
	if err != nil {
		return false, err
	}

	now := p.now()
	if state.NextDueAt == nil || state.NextDueAt.Before(now.Add(-enrolMissedMaxCredit)) {
		due := now
		state.NextDueAt = &due
	}

	for step := 0; step < enrolMissedMaxPerSlice; step++ {
		if held, done := p.heldByControl(ctx, task, state); held {
			return done, nil
		}

		if automation.Status != domain.AutomationStatusLive {
			p.deferTo(task, state, p.now().Add(enrolMissedNotLiveWait), "Waiting: the automation is not live")
			return false, nil
		}

		batch, err := p.repo.NextBatch(ctx, task.WorkspaceID, spec, enrolMissedBatch)
		if err != nil {
			return false, err
		}
		if len(batch) == 0 {
			return p.finish(task, state, "Done, nobody is left to enrol"), nil
		}

		now = p.now()
		if state.NextDueAt.After(now) || timeoutAt.Sub(now) < enrolMissedMargin {
			break
		}

		entered, failed := false, 0
		for _, email := range batch {
			// Each failure can have waited for a lock, so the time left and the control request
			// are looked at again: a stop that came meanwhile holds for the next person too.
			if failed > 0 {
				if timeoutAt.Sub(p.now()) < enrolMissedMargin {
					break
				}
				if held, done := p.heldByControl(ctx, task, state); held {
					return done, nil
				}
			}
			ok, err := p.repo.Enrol(ctx, task.WorkspaceID, spec, email)
			if err != nil {
				if ctx.Err() != nil {
					return false, ctx.Err()
				}
				// No reason to fail the run, and none to hold up the people behind: the next in
				// the batch is tried, and this person is picked again later. An error that is
				// everybody's (a dropped connection) fails the whole batch, and the run waits. The
				// address is not logged.
				failed++
				p.logger.WithField("workspace_id", task.WorkspaceID).WithField("task_id", task.ID).
					Warn("Enrol missed: an enrolment failed, trying the next person")
				continue
			}
			if ok {
				state.Enrolled++
				entered = true
				break
			}
			// Declined at the last check: they got in by another route, or the flow is no longer
			// live. They are not selected again once they are in; count each decline once.
			state.Refused++
		}
		if !entered && failed > 0 {
			p.deferTo(task, state, p.now().Add(enrolMissedErrorWait), "Retrying after an error")
			return false, nil
		}
		if !entered {
			// The whole batch was declined, which only happens when the flow changed between the
			// look and the enrolment. Looking again at once would bring back the same people, so
			// leave it to the next execution.
			p.deferTo(task, state, p.now().Add(enrolMissedErrorWait), "Waiting: everyone picked was declined")
			return false, nil
		}

		due := state.NextDueAt.Add(interval)
		state.NextDueAt = &due
		p.saveProgress(ctx, task, state)
	}

	// A pause or a stop that arrived during the last enrolment is acted on now. One that arrives
	// after this is kept by the write that hands the state back (it never writes the control) and
	// is the first thing the next execution reads.
	if held, done := p.heldByControl(ctx, task, state); held {
		return done, nil
	}

	if state.NextDueAt.After(p.now()) {
		next := *state.NextDueAt
		task.NextRunAfter = &next
	}
	p.setProgress(task, state, "Enrolling")
	return false, nil
}

// heldByControl acts on the run's control request: held is true when nobody may be enrolled now,
// and done when the run is over. The request is read from the stored task: one written while this
// execution runs is in the row, not in the copy this execution was handed. If it cannot be read
// nobody is enrolled either: a stop that cannot be seen may be there.
func (p *EnrolMissedProcessor) heldByControl(ctx context.Context, task *domain.Task, state *domain.EnrolMissedState) (held, done bool) {
	gone, control, err := p.readControl(ctx, task)
	if err != nil {
		p.logger.WithField("workspace_id", task.WorkspaceID).WithField("task_id", task.ID).
			WithField("error", err.Error()).Warn("Enrol missed: the run's control request could not be read; nobody is enrolled until it can")
		p.deferTo(task, state, p.now().Add(enrolMissedErrorWait), "Retrying after an error")
		return true, false
	}
	if gone {
		return true, p.finish(task, state, "Stopped")
	}
	state.Control = control
	switch control {
	case domain.EnrolMissedControlStop:
		return true, p.finish(task, state, "Stopped")
	case domain.EnrolMissedControlPause:
		p.deferTo(task, state, p.now().Add(enrolMissedPausedRecheck), "Paused")
		return true, false
	}
	return false, false
}

// readControl reads the run's stored control request. gone is true when the task has been
// deleted, which is how a run is stopped from the task list.
func (p *EnrolMissedProcessor) readControl(ctx context.Context, task *domain.Task) (gone bool, control string, err error) {
	stored, err := p.taskRepo.Get(ctx, task.WorkspaceID, task.ID)
	if err != nil {
		if isNotFoundError(err) {
			return true, "", nil
		}
		return false, "", err
	}
	if stored.State == nil || stored.State.EnrolMissed == nil {
		return false, "", nil
	}
	return false, stored.State.EnrolMissed.Control, nil
}

func (p *EnrolMissedProcessor) finish(task *domain.Task, state *domain.EnrolMissedState, message string) bool {
	task.Progress = 100
	task.State.Message = fmt.Sprintf("%s: %d enrolled, %d declined", message, state.Enrolled, state.Refused)
	return true
}

// deferTo sets when the task system runs the next execution.
func (p *EnrolMissedProcessor) deferTo(task *domain.Task, state *domain.EnrolMissedState, at time.Time, message string) {
	task.NextRunAfter = &at
	p.setProgress(task, state, message)
}

func (p *EnrolMissedProcessor) setProgress(task *domain.Task, state *domain.EnrolMissedState, message string) {
	if state.WouldEnterAtStart > 0 {
		progress := float64(state.Enrolled) * 100 / float64(state.WouldEnterAtStart)
		if progress > 99 {
			progress = 99
		}
		task.Progress = progress
	}
	task.State.Message = fmt.Sprintf("%s: %d enrolled, %d declined", message, state.Enrolled, state.Refused)
}

func (p *EnrolMissedProcessor) saveProgress(ctx context.Context, task *domain.Task, state *domain.EnrolMissedState) {
	p.setProgress(task, state, "Enrolling")
	if err := p.taskRepo.SaveState(ctx, task.WorkspaceID, task.ID, task.Progress, task.State); err != nil {
		p.logger.WithField("workspace_id", task.WorkspaceID).WithField("task_id", task.ID).
			WithField("error", err.Error()).Error("Enrol missed: failed to save the run's state")
	}
}

// SetClock replaces the clock the pacing reads, so a test can move time by hand.
func (p *EnrolMissedProcessor) SetClock(now func() time.Time) {
	p.now = now
}
