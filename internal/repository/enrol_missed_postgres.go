package repository

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/service"
)

// EnrolMissedRepository implements domain.EnrolMissedRepository against the workspace database.
type EnrolMissedRepository struct {
	workspaceRepo    domain.WorkspaceRepository
	db               *sql.DB // set by NewEnrolMissedRepositoryWithDB, for tests
	triggerGenerator *service.AutomationTriggerGenerator
}

// NewEnrolMissedRepository creates the repository on the workspace connections.
func NewEnrolMissedRepository(workspaceRepo domain.WorkspaceRepository, triggerGenerator *service.AutomationTriggerGenerator) domain.EnrolMissedRepository {
	return &EnrolMissedRepository{workspaceRepo: workspaceRepo, triggerGenerator: triggerGenerator}
}

// NewEnrolMissedRepositoryWithDB creates the repository on one connection (for tests).
func NewEnrolMissedRepositoryWithDB(db *sql.DB, triggerGenerator *service.AutomationTriggerGenerator) domain.EnrolMissedRepository {
	return &EnrolMissedRepository{db: db, triggerGenerator: triggerGenerator}
}

func (r *EnrolMissedRepository) getDB(ctx context.Context, workspaceID string) (*sql.DB, error) {
	if r.db != nil {
		return r.db, nil
	}
	return r.workspaceRepo.GetConnection(ctx, workspaceID)
}

// enrolMissedLockTimeout bounds how long a single enrolment waits for a row another
// transaction holds. The run tries the same person again on its next pass.
const enrolMissedLockTimeout = "SET LOCAL lock_timeout = '10s'"

// candidatesCTE is the one place the "who" rules live. Every member of the trigger's list who
// joined after the cut-off, with a flag for each rule that can leave them out; Count, NextBatch
// and the re-check inside Enrol all read the same flags, so they cannot disagree.
//
//   - in_flow: a row in automation_trigger_log OR in contact_automations, whatever its status.
//   - suppressed: remembered in email_suppressions (bounced or complained).
//   - self_excluded / disabled: the two contact fields the queued-email cancellation uses,
//     matched case-insensitively; an empty or missing flag does not match.
//   - conditions_ok: the trigger's own conditions, compiled by the trigger generator, read now.
//     A NULL is a no, as in the trigger function's IF.
//
// Arguments: $1 list id, $2 joined after, $3 automation id, and $4 an address when one is wanted.
func (r *EnrolMissedRepository) candidatesCTE(spec domain.EnrolMissedSpec, oneAddress bool) (string, error) {
	guard := "TRUE"
	if spec.Conditions != nil {
		compiled, err := r.triggerGenerator.CompileConditions(spec.Conditions, "cl.email")
		if err != nil {
			return "", domain.NewTriggerConditionError(fmt.Sprintf("failed to compile trigger conditions: %v", err))
		}
		if compiled != "" {
			guard = compiled
		}
	}

	orderVal := "NULL::double precision"
	if spec.OrderField != "" && spec.OrderField != domain.EnrolMissedOrderJoined {
		// The column name is interpolated; only a numeric custom field passes.
		if !domain.ValidEnrolMissedOrderField(spec.OrderField) {
			return "", fmt.Errorf("invalid order field")
		}
		orderVal = "c." + spec.OrderField + "::double precision"
	}

	oneAddressFilter := ""
	if oneAddress {
		oneAddressFilter = " AND cl.email = $4"
	}

	return fmt.Sprintf(`WITH cand AS (
		SELECT cl.email AS email,
			cl.created_at AS joined_at,
			%s AS order_val,
			(EXISTS (SELECT 1 FROM automation_trigger_log l WHERE l.automation_id = $3 AND l.contact_email = cl.email)
			 OR EXISTS (SELECT 1 FROM contact_automations ca WHERE ca.automation_id = $3 AND ca.contact_email = cl.email)) AS in_flow,
			EXISTS (SELECT 1 FROM email_suppressions s WHERE s.email = lower(cl.email)) AS suppressed,
			lower(COALESCE(c.%s, '')) = 'true' AS self_excluded,
			lower(COALESCE(c.%s, '')) = 'true' AS disabled,
			COALESCE((%s), FALSE) AS conditions_ok
		FROM contact_lists cl
		JOIN contacts c ON c.email = cl.email
		WHERE cl.list_id = $1
		  AND cl.status = 'active'
		  AND cl.deleted_at IS NULL
		  AND cl.created_at > $2%s
	)`, orderVal, domain.EnrolMissedSelfExcludedField, domain.EnrolMissedDisabledField, guard, oneAddressFilter), nil
}

const enrolMissedEligible = "NOT in_flow AND NOT suppressed AND NOT self_excluded AND NOT disabled AND conditions_ok"

// Count implements domain.EnrolMissedRepository.
func (r *EnrolMissedRepository) Count(ctx context.Context, workspaceID string, spec domain.EnrolMissedSpec) (*domain.EnrolMissedCounts, error) {
	db, err := r.getDB(ctx, workspaceID)
	if err != nil {
		return nil, fmt.Errorf("failed to get database connection: %w", err)
	}
	cte, err := r.candidatesCTE(spec, false)
	if err != nil {
		return nil, err
	}

	query := cte + ` SELECT
		COUNT(*) FILTER (WHERE in_flow),
		COUNT(*) FILTER (WHERE NOT in_flow AND suppressed),
		COUNT(*) FILTER (WHERE NOT in_flow AND NOT suppressed AND self_excluded),
		COUNT(*) FILTER (WHERE NOT in_flow AND NOT suppressed AND NOT self_excluded AND disabled),
		COUNT(*) FILTER (WHERE NOT in_flow AND NOT suppressed AND NOT self_excluded AND NOT disabled AND NOT conditions_ok),
		COUNT(*) FILTER (WHERE ` + enrolMissedEligible + `)
	FROM cand`

	counts := &domain.EnrolMissedCounts{}
	err = db.QueryRowContext(ctx, query, spec.ListID, spec.JoinedAfter.UTC(), spec.AutomationID).Scan(
		&counts.AlreadyInFlow,
		&counts.LeftOut.Suppressed,
		&counts.LeftOut.SelfExcluded,
		&counts.LeftOut.Disabled,
		&counts.LeftOut.ConditionsNotMet,
		&counts.WouldEnter,
	)
	if err != nil {
		return nil, fmt.Errorf("failed to count the people to enrol: %w", err)
	}
	return counts, nil
}

// NextBatch implements domain.EnrolMissedRepository.
func (r *EnrolMissedRepository) NextBatch(ctx context.Context, workspaceID string, spec domain.EnrolMissedSpec, limit int) ([]string, error) {
	if limit <= 0 {
		return nil, nil
	}
	db, err := r.getDB(ctx, workspaceID)
	if err != nil {
		return nil, fmt.Errorf("failed to get database connection: %w", err)
	}
	cte, err := r.candidatesCTE(spec, false)
	if err != nil {
		return nil, err
	}

	order := "joined_at, email"
	if spec.OrderField != "" && spec.OrderField != domain.EnrolMissedOrderJoined {
		order = "order_val DESC NULLS LAST, joined_at, email"
	}
	query := cte + ` SELECT email FROM cand WHERE ` + enrolMissedEligible + ` ORDER BY ` + order + ` LIMIT $4`

	rows, err := db.QueryContext(ctx, query, spec.ListID, spec.JoinedAfter.UTC(), spec.AutomationID, limit)
	if err != nil {
		return nil, fmt.Errorf("failed to select the people to enrol: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var emails []string
	for rows.Next() {
		var email string
		if err := rows.Scan(&email); err != nil {
			return nil, fmt.Errorf("failed to scan an address: %w", err)
		}
		emails = append(emails, email)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("failed to read the people to enrol: %w", err)
	}
	return emails, nil
}

// Enrol implements domain.EnrolMissedRepository.
//
// Everything happens in one transaction, in this order, so that two runs, or a run and the live
// trigger, cannot both enrol one person:
//
//  1. an advisory lock on (automation, address) serialises runs among themselves;
//  2. the member's contact_lists row is locked FOR UPDATE: a write to it that fires the live
//     trigger holds the same row until it commits, and this waits for it, so the re-check in
//     step 3 sees what the trigger enrolled;
//  3. the "who" rules are read again, under the lock;
//  4. automation_enroll_contact is called, which also keeps the enrolled count, the timeline
//     and the once-log right.
//
// A person is reported as entered only if a journey row exists afterwards: the function returns
// silently when the automation is no longer live.
func (r *EnrolMissedRepository) Enrol(ctx context.Context, workspaceID string, spec domain.EnrolMissedSpec, email string) (bool, error) {
	db, err := r.getDB(ctx, workspaceID)
	if err != nil {
		return false, fmt.Errorf("failed to get database connection: %w", err)
	}
	cte, err := r.candidatesCTE(spec, true)
	if err != nil {
		return false, err
	}

	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return false, fmt.Errorf("failed to begin enrolment: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.ExecContext(ctx, enrolMissedLockTimeout); err != nil {
		return false, fmt.Errorf("failed to set lock_timeout: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`, "enrol_missed|"+spec.AutomationID+"|"+email); err != nil {
		return false, fmt.Errorf("failed to take the enrolment lock: %w", err)
	}

	var locked string
	err = tx.QueryRowContext(ctx,
		`SELECT email FROM contact_lists WHERE list_id = $1 AND email = $2 FOR UPDATE`,
		spec.ListID, email).Scan(&locked)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("failed to lock the membership: %w", err)
	}

	var eligible string
	err = tx.QueryRowContext(ctx,
		cte+` SELECT email FROM cand WHERE `+enrolMissedEligible,
		spec.ListID, spec.JoinedAfter.UTC(), spec.AutomationID, email).Scan(&eligible)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("failed to check the person again: %w", err)
	}

	if _, err := tx.ExecContext(ctx,
		`SELECT automation_enroll_contact($1, $2, $3, $4)`,
		spec.AutomationID, email, spec.RootNodeID, spec.Frequency); err != nil {
		return false, fmt.Errorf("failed to enrol: %w", err)
	}

	var entered bool
	if err := tx.QueryRowContext(ctx,
		`SELECT EXISTS (SELECT 1 FROM contact_automations WHERE automation_id = $1 AND contact_email = $2)`,
		spec.AutomationID, email).Scan(&entered); err != nil {
		return false, fmt.Errorf("failed to confirm the enrolment: %w", err)
	}
	if !entered {
		return false, nil
	}

	if err := tx.Commit(); err != nil {
		return false, fmt.Errorf("failed to commit the enrolment: %w", err)
	}
	return true, nil
}
