package repository

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
)

// EnrolMissedRunRepository implements domain.EnrolMissedRunRepository on the task table.
type EnrolMissedRunRepository struct {
	tasks domain.TaskRepository
}

// NewEnrolMissedRunRepository creates the repository on the task repository.
func NewEnrolMissedRunRepository(tasks domain.TaskRepository) domain.EnrolMissedRunRepository {
	return &EnrolMissedRunRepository{tasks: tasks}
}

// activeRunSQL finds the run of one automation that is not finished. The automation id lives in
// the task's state, so the run needs no column of its own and no migration.
const activeRunSQL = `SELECT id FROM tasks
	WHERE workspace_id = $1 AND type = $2
	  AND status IN ('pending', 'running', 'paused')
	  AND state->'enrol_missed'->>'automation_id' = $3
	ORDER BY created_at DESC
	LIMIT 1`

// Start implements domain.EnrolMissedRunRepository. The check and the insert happen under one
// advisory lock, so two starts at once cannot both find the automation free.
func (r *EnrolMissedRunRepository) Start(ctx context.Context, workspaceID string, task *domain.Task) (*domain.Task, error) {
	if task.State == nil || task.State.EnrolMissed == nil {
		return nil, fmt.Errorf("the run has no state")
	}
	automationID := task.State.EnrolMissed.AutomationID

	var existing *domain.Task
	err := r.tasks.WithTransaction(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`,
			"enrol_missed_run|"+workspaceID+"|"+automationID); err != nil {
			return fmt.Errorf("failed to take the start lock: %w", err)
		}

		var activeID string
		err := tx.QueryRowContext(ctx, activeRunSQL, workspaceID, domain.EnrolMissedTaskType, automationID).Scan(&activeID)
		switch {
		case err == nil:
			existing, err = r.tasks.GetTx(ctx, tx, workspaceID, activeID)
			return err
		case errors.Is(err, sql.ErrNoRows):
			return r.tasks.CreateTx(ctx, tx, workspaceID, task)
		default:
			return fmt.Errorf("failed to look for a run: %w", err)
		}
	})
	if err != nil {
		return nil, err
	}
	return existing, nil
}

// Latest implements domain.EnrolMissedRunRepository.
func (r *EnrolMissedRunRepository) Latest(ctx context.Context, workspaceID, automationID string) (*domain.Task, error) {
	var id string
	err := r.tasks.WithTransaction(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `SELECT id FROM tasks
			WHERE workspace_id = $1 AND type = $2 AND state->'enrol_missed'->>'automation_id' = $3
			ORDER BY (status IN ('pending', 'running', 'paused')) DESC, created_at DESC
			LIMIT 1`, workspaceID, domain.EnrolMissedTaskType, automationID).Scan(&id)
	})
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("failed to look for a run: %w", err)
	}
	return r.tasks.Get(ctx, workspaceID, id)
}

// SetControl implements domain.EnrolMissedRunRepository. It writes one key of the stored state
// with jsonb_set instead of saving the whole state, so it cannot undo the counters an execution
// saved a moment ago. The execution, for its part, reads the key before every enrolment and never
// writes it: its own writes keep the stored one (taskStateValue).
func (r *EnrolMissedRunRepository) SetControl(ctx context.Context, workspaceID, taskID, control string) (bool, error) {
	// UTC is mandatory: tasks.next_run_after is TIMESTAMP WITHOUT TIME ZONE.
	now := time.Now().UTC()
	found := false
	err := r.tasks.WithTransaction(ctx, func(tx *sql.Tx) error {
		result, err := tx.ExecContext(ctx, `UPDATE tasks SET
				state = jsonb_set(COALESCE(state, '{}'::jsonb), '{enrol_missed,control}', to_jsonb($3::text), true),
				next_run_after = CASE
					WHEN status IN ('pending', 'paused') AND (timeout_after IS NULL OR timeout_after <= $4) THEN $4
					ELSE next_run_after
				END,
				updated_at = $4
			WHERE id = $1::uuid AND workspace_id = $2 AND type = 'enrol_missed'
			  AND status NOT IN ('completed', 'failed')`,
			taskID, workspaceID, control, now)
		if err != nil {
			return fmt.Errorf("failed to write the control request: %w", err)
		}
		n, err := result.RowsAffected()
		if err != nil {
			return fmt.Errorf("failed to read the control request result: %w", err)
		}
		found = n > 0
		return nil
	})
	if err != nil {
		return false, err
	}
	return found, nil
}
