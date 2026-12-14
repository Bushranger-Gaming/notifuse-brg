package repository

import (
	"context"
	"database/sql"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/lib/pq"
)

type contactListRepository struct {
	workspaceRepo domain.WorkspaceRepository
}

// NewContactListRepository creates a new PostgreSQL contact list repository
func NewContactListRepository(workspaceRepo domain.WorkspaceRepository) domain.ContactListRepository {
	return &contactListRepository{
		workspaceRepo: workspaceRepo,
	}
}

func (r *contactListRepository) AddContactToList(ctx context.Context, workspaceID string, contactList *domain.ContactList) error {

	// Get the workspace database connection
	workspaceDB, err := r.workspaceRepo.GetConnection(ctx, workspaceID)
	if err != nil {
		return fmt.Errorf("failed to get workspace connection: %w", err)
	}

	now := time.Now().UTC()
	contactList.CreatedAt = now
	contactList.UpdatedAt = now

	query := `
		INSERT INTO contact_lists (email, list_id, status, created_at, updated_at, deleted_at)
		VALUES ($1, $2, $3, $4, $5, NULL)
		ON CONFLICT (email, list_id) DO UPDATE
		SET status = $3, updated_at = $5, deleted_at = NULL
		WHERE contact_lists.status NOT IN ('bounced', 'complained')
	`
	_, err = workspaceDB.ExecContext(ctx, query,
		contactList.Email,
		contactList.ListID,
		contactList.Status,
		contactList.CreatedAt,
		contactList.UpdatedAt,
	)
	if err != nil {
		return fmt.Errorf("failed to add contact to list: %w", err)
	}

	return nil
}

// BulkAddContactsToLists adds multiple contacts to multiple lists in a single database operation
// It creates a cross-product of emails x listIDs and inserts them all at once
func (r *contactListRepository) BulkAddContactsToLists(ctx context.Context, workspaceID string, emails []string, listIDs []string, status domain.ContactListStatus) error {
	if len(emails) == 0 || len(listIDs) == 0 {
		return nil // Nothing to do
	}

	// Get the workspace database connection
	workspaceDB, err := r.workspaceRepo.GetConnection(ctx, workspaceID)
	if err != nil {
		return fmt.Errorf("failed to get workspace connection: %w", err)
	}

	return bulkAddContactsToListsOn(ctx, workspaceDB, emails, listIDs, status)
}

// execContexter is what the statements of a bulk list write run on: the workspace connection, or
// the transaction of a caller that has to write the contacts and their lists as one.
type execContexter interface {
	ExecContext(ctx context.Context, query string, args ...interface{}) (sql.Result, error)
}

// bulkAddContactsToListsOn is the cross-product insert of BulkAddContactsToLists on any executor.
func bulkAddContactsToListsOn(ctx context.Context, workspaceDB execContexter, emails []string, listIDs []string, status domain.ContactListStatus) error {
	if len(emails) == 0 || len(listIDs) == 0 {
		return nil
	}
	var err error
	now := time.Now().UTC()

	// Calculate emails per batch based on cross-product size
	// Each row uses 5 params; PostgreSQL limit is 65,535 params
	emailsPerBatch := domain.BulkListAssignMaxRows / len(listIDs)
	if emailsPerBatch < 1 {
		emailsPerBatch = 1
	}

	for i := 0; i < len(emails); i += emailsPerBatch {
		end := i + emailsPerBatch
		if end > len(emails) {
			end = len(emails)
		}
		batchEmails := emails[i:end]

		var qb strings.Builder
		args := make([]interface{}, 0, len(batchEmails)*len(listIDs)*5)
		argIndex := 1

		qb.WriteString(`INSERT INTO contact_lists (email, list_id, status, created_at, updated_at, deleted_at) VALUES `)

		first := true
		for _, email := range batchEmails {
			for _, listID := range listIDs {
				if !first {
					qb.WriteString(", ")
				}
				first = false

				qb.WriteString("($")
				qb.WriteString(strconv.Itoa(argIndex))
				qb.WriteString(", $")
				qb.WriteString(strconv.Itoa(argIndex + 1))
				qb.WriteString(", $")
				qb.WriteString(strconv.Itoa(argIndex + 2))
				qb.WriteString(", $")
				qb.WriteString(strconv.Itoa(argIndex + 3))
				qb.WriteString(", $")
				qb.WriteString(strconv.Itoa(argIndex + 4))
				qb.WriteString(", NULL)")
				argIndex += 5

				args = append(args, email, listID, status, now, now)
			}
		}

		qb.WriteString(`
		ON CONFLICT (email, list_id) DO UPDATE
		SET status = EXCLUDED.status, updated_at = EXCLUDED.updated_at, deleted_at = NULL
		WHERE contact_lists.status NOT IN ('unsubscribed', 'bounced', 'complained')`)

		_, err = workspaceDB.ExecContext(ctx, qb.String(), args...)
		if err != nil {
			return fmt.Errorf("failed to bulk add contacts to lists: %w", err)
		}
	}

	return nil
}

func (r *contactListRepository) GetContactListByIDs(ctx context.Context, workspaceID string, email, listID string) (*domain.ContactList, error) {

	// Get the workspace database connection
	workspaceDB, err := r.workspaceRepo.GetConnection(ctx, workspaceID)
	if err != nil {
		return nil, fmt.Errorf("failed to get workspace connection: %w", err)
	}

	query := `
		SELECT email, list_id, status, created_at, updated_at, deleted_at
		FROM contact_lists
		WHERE email = $1 AND list_id = $2 AND deleted_at IS NULL
	`

	row := workspaceDB.QueryRowContext(ctx, query, email, listID)
	contactList, err := domain.ScanContactList(row)

	if err == sql.ErrNoRows {
		return nil, &domain.ErrContactListNotFound{Message: "contact list not found"}
	}
	if err != nil {
		return nil, fmt.Errorf("failed to get contact list: %w", err)
	}

	return contactList, nil
}

// GetContactListIncludingRemoved returns the contact's row on the list even when they
// were removed from it (DeletedAt set). A removal ends membership, so GetContactListByIDs
// hides the row, but it doesn't end the unsubscribe, bounce or complaint recorded on it.
func (r *contactListRepository) GetContactListIncludingRemoved(ctx context.Context, workspaceID string, email, listID string) (*domain.ContactList, error) {
	workspaceDB, err := r.workspaceRepo.GetConnection(ctx, workspaceID)
	if err != nil {
		return nil, fmt.Errorf("failed to get workspace connection: %w", err)
	}

	query := `
		SELECT email, list_id, status, created_at, updated_at, deleted_at
		FROM contact_lists
		WHERE email = $1 AND list_id = $2
	`

	contactList, err := domain.ScanContactList(workspaceDB.QueryRowContext(ctx, query, email, listID))
	if err == sql.ErrNoRows {
		return nil, &domain.ErrContactListNotFound{Message: "contact list not found"}
	}
	if err != nil {
		return nil, fmt.Errorf("failed to get contact list: %w", err)
	}

	return contactList, nil
}

func (r *contactListRepository) GetContactsByListID(ctx context.Context, workspaceID string, listID string) ([]*domain.ContactList, error) {

	// Get the workspace database connection
	workspaceDB, err := r.workspaceRepo.GetConnection(ctx, workspaceID)
	if err != nil {
		return nil, fmt.Errorf("failed to get workspace connection: %w", err)
	}

	query := `
		SELECT email, list_id, status, created_at, updated_at, deleted_at
		FROM contact_lists
		WHERE list_id = $1 AND deleted_at IS NULL
		ORDER BY created_at DESC
	`

	rows, err := workspaceDB.QueryContext(ctx, query, listID)
	if err != nil {
		return nil, fmt.Errorf("failed to get contacts for list: %w", err)
	}
	defer func() { _ = rows.Close() }()

	contactLists := make([]*domain.ContactList, 0)
	for rows.Next() {
		contactList, err := domain.ScanContactList(rows)
		if err != nil {
			return nil, fmt.Errorf("failed to scan contact list: %w", err)
		}
		contactLists = append(contactLists, contactList)
	}

	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("error iterating contact list rows: %w", err)
	}

	return contactLists, nil
}

func (r *contactListRepository) GetListsByEmail(ctx context.Context, workspaceID string, email string) ([]*domain.ContactList, error) {

	// Get the workspace database connection
	workspaceDB, err := r.workspaceRepo.GetConnection(ctx, workspaceID)
	if err != nil {
		return nil, fmt.Errorf("failed to get workspace connection: %w", err)
	}

	query := `
		SELECT email, list_id, status, created_at, updated_at, deleted_at
		FROM contact_lists
		WHERE email = $1 AND deleted_at IS NULL
		ORDER BY created_at DESC
	`

	rows, err := workspaceDB.QueryContext(ctx, query, email)
	if err != nil {
		return nil, fmt.Errorf("failed to get lists for contact: %w", err)
	}
	defer func() { _ = rows.Close() }()

	contactLists := make([]*domain.ContactList, 0)
	for rows.Next() {
		contactList, err := domain.ScanContactList(rows)
		if err != nil {
			return nil, fmt.Errorf("failed to scan contact list: %w", err)
		}
		contactLists = append(contactLists, contactList)
	}

	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("error iterating contact list rows: %w", err)
	}

	return contactLists, nil
}

// UpdateContactListStatus writes the status unconditionally and revives a removed row
// (deleted_at = NULL), which is right for a deliberate change of one membership — the
// console re-subscribing someone — and wrong for an automated suppressor: bounces and
// complaints must go through SuppressEmails (the contactLists.suppress endpoint), whose
// own WHERE keeps opt-outs and removals.
func (r *contactListRepository) UpdateContactListStatus(ctx context.Context, workspaceID string, email, listID string, status domain.ContactListStatus) error {

	// Get the workspace database connection
	workspaceDB, err := r.workspaceRepo.GetConnection(ctx, workspaceID)
	if err != nil {
		return fmt.Errorf("failed to get workspace connection: %w", err)
	}

	now := time.Now().UTC()

	query := `
		UPDATE contact_lists
		SET status = $1, updated_at = $2, deleted_at = NULL	
		WHERE email = $3 AND list_id = $4
	`

	result, err := workspaceDB.ExecContext(ctx, query,
		status,
		now,
		email,
		listID,
	)

	if err != nil {
		return fmt.Errorf("failed to update contact list status: %w", err)
	}

	rows, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("failed to get affected rows: %w", err)
	}

	if rows == 0 {
		return &domain.ErrContactListNotFound{Message: "contact list not found"}
	}

	return nil
}

// MarkContactListUnsubscribed records an opt-out without the read-then-write that would
// let a complaint saved in between be overwritten: the statement's own WHERE keeps a
// complaint. A bounced row takes the opt-out: the bounce says the address does not work, not
// that the person wants the mail, and an opt-out kept nowhere is one a later lift of the block
// would undo. email_suppressions is not touched, so the address stays blocked. It leaves
// deleted_at alone, so an unsubscribe link in an email sent before a contact's removal doesn't
// add them back to the list.
func (r *contactListRepository) MarkContactListUnsubscribed(ctx context.Context, workspaceID string, email, listID string) (bool, error) {
	workspaceDB, err := r.workspaceRepo.GetConnection(ctx, workspaceID)
	if err != nil {
		return false, fmt.Errorf("failed to get workspace connection: %w", err)
	}

	query := `
		UPDATE contact_lists
		SET status = 'unsubscribed', updated_at = $1
		WHERE email = $2 AND list_id = $3
		AND status <> 'complained'
	`

	result, err := workspaceDB.ExecContext(ctx, query, time.Now().UTC(), email, listID)
	if err != nil {
		return false, fmt.Errorf("failed to unsubscribe contact from list: %w", err)
	}

	rows, err := result.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("failed to get affected rows: %w", err)
	}

	return rows > 0, nil
}

// SuppressEmails marks every row the addresses have on every list with the suppression
// status, in one guarded statement with no read-then-write to lose a race: a bounced
// write takes only active and pending rows, a complained one also a bounced row, and
// an unsubscribed one also a bounced row — the owner's rule that an opt-out is the
// player's choice and wins over a bounce. None of them ever takes a complained row
// (a stronger suppression is never weakened) or an unsubscribed row — so an opt-out
// saved between the caller's read and this write is kept, and a later re-enable cannot
// put a player who opted out back on a list. Nothing writes deleted_at, so an
// operator's removal is never undone. An address with no matching row is not an error.
// The rows update through the same track_contact_list_changes trigger
// contactLists.updateStatus fires, so timeline entries, segment recomputation and
// webhooks record the transitions the same way a normal status change does.
//
// A bounced or complained status is also written to email_suppressions for every address,
// including one that has no contact and no list row, in the same transaction as the list
// update, so the two cannot disagree: that table is what keeps an address blocked after its
// contact is deleted. A complaint outranks a bounce (the stronger cause is kept, with the
// source that reported it), first_seen keeps the earliest date ever given and last_seen the
// latest. An unsubscribe is a list matter, not a suppression of the address.
func (r *contactListRepository) SuppressEmails(ctx context.Context, workspaceID string, emails []string, status domain.ContactListStatus, meta ...domain.SuppressionMeta) (*domain.SuppressContactListsResult, error) {
	workspaceDB, err := r.workspaceRepo.GetConnection(ctx, workspaceID)
	if err != nil {
		return nil, fmt.Errorf("failed to get workspace connection: %w", err)
	}

	now := time.Now().UTC()
	source, seenAt := "", now
	if len(meta) > 0 {
		source = meta[0].Source
		if !meta[0].SeenAt.IsZero() {
			seenAt = meta[0].SeenAt.UTC()
		}
	}

	tx, err := workspaceDB.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to begin suppression transaction: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	rows, err := suppressEmails(ctx, tx, emails, status, source, seenAt, now)
	if err != nil {
		return nil, err
	}

	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("failed to commit suppression: %w", err)
	}

	return &domain.SuppressContactListsResult{Updated: rows, Emails: len(emails)}, nil
}

// suppressEmails is SuppressEmails on the caller's transaction: the lock of the addresses, the
// address memory and the list rows. It answers how many list rows changed.
func suppressEmails(ctx context.Context, tx *sql.Tx, emails []string, status domain.ContactListStatus, source string, seenAt, now time.Time) (int64, error) {
	// A complaint is the stronger suppression and an opt-out must never be lost to a
	// bounce, so both also escalate a bounced row.
	fromStatuses := "('active', 'pending')"
	switch status {
	case domain.ContactListStatusComplained, domain.ContactListStatusUnsubscribed:
		fromStatuses = "('active', 'pending', 'bounced')"
	}

	// Every address is locked first, in one global order (lockEmailAddresses): the message
	// status function's row triggers write email_suppressions and list rows too, in the
	// order a bulk update reaches its rows, and a writer that locks A then B against this one
	// locking B then A would deadlock with it.
	if err := lockEmailAddresses(ctx, tx, emails); err != nil {
		return 0, err
	}

	// Remembered first: the address memory is the part that must not be lost, and the list
	// update below is idempotent.
	if status == domain.ContactListStatusBounced || status == domain.ContactListStatusComplained {
		if _, err := tx.ExecContext(ctx, upsertEmailSuppressionsQuery, pq.Array(emails), string(status), source, seenAt); err != nil {
			return 0, fmt.Errorf("failed to record email suppressions: %w", err)
		}
	}

	query := `
UPDATE contact_lists
   SET status = $1, updated_at = $2
 WHERE lower(email) = ANY($3)
   AND status IN ` + fromStatuses + `
   AND deleted_at IS NULL`

	result, err := tx.ExecContext(ctx, query, status, now, pq.Array(emails))
	if err != nil {
		return 0, fmt.Errorf("failed to suppress emails: %w", err)
	}

	rows, err := result.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("failed to get affected rows: %w", err)
	}
	return rows, nil
}

// upsertEmailSuppressionsQuery writes one suppression per address. $1 is the addresses
// (already lower-cased), $2 the cause, $3 the source, $4 when it happened. On a conflict the
// stronger cause wins and takes its source with it, first_seen only moves earlier and
// last_seen only later, so a re-run or a backfill with old dates never rewrites history.
const upsertEmailSuppressionsQuery = `
INSERT INTO email_suppressions (email, cause, source, first_seen, last_seen)
SELECT e, $2, $3, $4, $4 FROM unnest($1::text[]) AS e
ON CONFLICT (email) DO UPDATE SET
	cause = CASE WHEN email_suppressions.cause = 'complained' OR EXCLUDED.cause = 'complained' THEN 'complained' ELSE 'bounced' END,
	source = CASE WHEN EXCLUDED.cause = 'complained' AND email_suppressions.cause <> 'complained' THEN EXCLUDED.source ELSE email_suppressions.source END,
	first_seen = LEAST(email_suppressions.first_seen, EXCLUDED.first_seen),
	last_seen = GREATEST(email_suppressions.last_seen, EXCLUDED.last_seen)`

func (r *contactListRepository) RemoveContactFromList(ctx context.Context, workspaceID string, email, listID string) error {

	// Get the workspace database connection
	workspaceDB, err := r.workspaceRepo.GetConnection(ctx, workspaceID)
	if err != nil {
		return fmt.Errorf("failed to get workspace connection: %w", err)
	}

	query := `UPDATE contact_lists SET deleted_at = $1 WHERE email = $2 AND list_id = $3`

	result, err := workspaceDB.ExecContext(ctx, query, time.Now().UTC(), email, listID)
	if err != nil {
		return fmt.Errorf("failed to remove contact from list: %w", err)
	}

	rows, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("failed to get affected rows: %w", err)
	}

	if rows == 0 {
		return &domain.ErrContactListNotFound{Message: "contact list not found"}
	}

	return nil
}

// DeleteForEmail deletes all contact list relationships for a specific email
func (r *contactListRepository) DeleteForEmail(ctx context.Context, workspaceID, email string) error {
	workspaceDB, err := r.workspaceRepo.GetConnection(ctx, workspaceID)
	if err != nil {
		return fmt.Errorf("failed to get workspace connection: %w", err)
	}

	query := `DELETE FROM contact_lists WHERE email = $1`

	result, err := workspaceDB.ExecContext(ctx, query, email)
	if err != nil {
		return fmt.Errorf("failed to delete contact list relationships: %w", err)
	}

	rows, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("failed to get affected rows: %w", err)
	}

	// Note: We don't return an error if no rows were affected since the contact might not have been in any lists
	_ = rows

	return nil
}
