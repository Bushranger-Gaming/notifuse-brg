package repository

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/lib/pq"
)

// emailSuppressionRepository reads and lifts the workspace's email_suppressions. Writing one is
// ContactListRepository.SuppressEmails, the guarded path, in the transaction that updates the
// list statuses.
type emailSuppressionRepository struct {
	workspaceRepo domain.WorkspaceRepository
}

// NewEmailSuppressionRepository creates the PostgreSQL email suppression repository.
func NewEmailSuppressionRepository(workspaceRepo domain.WorkspaceRepository) domain.EmailSuppressionRepository {
	return &emailSuppressionRepository{workspaceRepo: workspaceRepo}
}

// Get is one primary-key lookup, with no scan and no join: the send path asks it for every
// queued email.
func (r *emailSuppressionRepository) Get(ctx context.Context, workspaceID, email string) (*domain.EmailSuppression, error) {
	db, err := r.workspaceRepo.GetConnection(ctx, workspaceID)
	if err != nil {
		return nil, fmt.Errorf("failed to get workspace connection: %w", err)
	}

	var suppression domain.EmailSuppression
	err = db.QueryRowContext(ctx,
		`SELECT email, cause, source, first_seen, last_seen FROM email_suppressions WHERE email = $1`,
		domain.NormalizeEmail(email)).
		Scan(&suppression.Email, &suppression.Cause, &suppression.Source, &suppression.FirstSeen, &suppression.LastSeen)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, domain.ErrEmailSuppressionNotFound
		}
		return nil, fmt.Errorf("failed to read email suppression: %w", err)
	}
	return &suppression, nil
}

// GetMany maps each suppressed address among the given ones to its cause.
func (r *emailSuppressionRepository) GetMany(ctx context.Context, workspaceID string, emails []string) (map[string]string, error) {
	causes := make(map[string]string)
	if len(emails) == 0 {
		return causes, nil
	}
	db, err := r.workspaceRepo.GetConnection(ctx, workspaceID)
	if err != nil {
		return nil, fmt.Errorf("failed to get workspace connection: %w", err)
	}

	rows, err := db.QueryContext(ctx, `SELECT email, cause FROM email_suppressions WHERE email = ANY($1)`, pq.Array(emails))
	if err != nil {
		return nil, fmt.Errorf("failed to read email suppressions: %w", err)
	}
	defer func() { _ = rows.Close() }()

	for rows.Next() {
		var email, cause string
		if err := rows.Scan(&email, &cause); err != nil {
			return nil, fmt.Errorf("failed to scan email suppression: %w", err)
		}
		causes[email] = cause
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("error iterating email suppressions: %w", err)
	}
	return causes, nil
}

// liftEmailSuppressionQuery deletes the suppression and writes the audit row from what it
// deleted, in one statement: an address lifted twice at once is audited once, and a lift with
// nothing to lift writes nothing.
const liftEmailSuppressionQuery = `
WITH removed AS (
	DELETE FROM email_suppressions WHERE email = $1 RETURNING email, cause, source
)
INSERT INTO email_suppression_lifts (email, prior_cause, prior_source, reason, lifted_by)
SELECT email, cause, source, $2, $3 FROM removed
RETURNING id, email, prior_cause, prior_source, reason, lifted_by, lifted_at`

// Lift removes the suppression and records who lifted it and why. The audit is a row of its
// own (email_suppression_lifts), because there may be no contact to hang a timeline entry on;
// when a contact does have the address it also gets a timeline entry, and a check result that
// only said "suppressed" goes back to unchecked, so the drawer does not keep calling it invalid.
// All in one transaction.
func (r *emailSuppressionRepository) Lift(ctx context.Context, workspaceID, email, reason, liftedBy string) (*domain.EmailSuppressionLift, error) {
	db, err := r.workspaceRepo.GetConnection(ctx, workspaceID)
	if err != nil {
		return nil, fmt.Errorf("failed to get workspace connection: %w", err)
	}
	email = domain.NormalizeEmail(email)

	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to begin lift transaction: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	var lift domain.EmailSuppressionLift
	err = tx.QueryRowContext(ctx, liftEmailSuppressionQuery, email, reason, liftedBy).Scan(
		&lift.ID, &lift.Email, &lift.PriorCause, &lift.PriorSource, &lift.Reason, &lift.LiftedBy, &lift.LiftedAt)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, domain.ErrEmailSuppressionNotFound
		}
		return nil, fmt.Errorf("failed to lift email suppression: %w", err)
	}

	// The contact's own history, when there is a contact. The row carries the audit's id, so
	// the timeline entry and the audit row can be joined.
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO contact_timeline (email, operation, entity_type, kind, entity_id, changes, created_at)
		SELECT $1::text, 'delete', 'email_suppression', 'email_suppression.lifted', $2::text,
		       jsonb_build_object('reason', $3::text, 'prior_cause', $4::text, 'prior_source', $5::text, 'lifted_by', $6::text),
		       $7::timestamptz
		WHERE EXISTS (SELECT 1 FROM contacts WHERE email = $1::text)`,
		email, lift.ID, lift.Reason, lift.PriorCause, lift.PriorSource, lift.LiftedBy, lift.LiftedAt); err != nil {
		return nil, fmt.Errorf("failed to write the lift to the contact timeline: %w", err)
	}

	if _, err := tx.ExecContext(ctx, `
		UPDATE contacts
		SET email_check_status = 'unchecked', email_check_reason = NULL, email_check_source = NULL, email_check_at = NULL
		WHERE email = $1 AND email_check_reason IN ('suppressed_bounced', 'suppressed_complained')`,
		email); err != nil {
		return nil, fmt.Errorf("failed to reset the contact's check result: %w", err)
	}

	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("failed to commit the lift: %w", err)
	}
	return &lift, nil
}
