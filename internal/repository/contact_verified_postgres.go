package repository

import (
	"context"
	"database/sql"
	"fmt"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/lib/pq"
)

// WriteVerifiedContacts writes a batch of the verified pipeline's passed rows in the caller's
// transaction: the contacts, their address check results and their memberships of EVERY list the
// job names. Nothing of it is visible unless the caller commits, and the caller moves the rows'
// own state in the same transaction, so a person is either on all the job's lists with their row
// inserted, or on none with their row still approved: never some of the lists.
//
// An address in email_suppressions is not written (the check of the staging, made again here
// because the upload can run for days). With SkipExisting an address that is already a contact is
// left exactly as it is: the insert is ON CONFLICT DO NOTHING, so a player who signed up while
// the file was being checked keeps their fields and lists, and the row ends as already a contact.
func (r *contactRepository) WriteVerifiedContacts(ctx context.Context, tx *sql.Tx, write domain.VerifiedContactsWrite) (*domain.VerifiedContactsOutcome, error) {
	outcome := &domain.VerifiedContactsOutcome{}
	if len(write.Contacts) == 0 {
		return outcome, nil
	}

	emails := make([]string, len(write.Contacts))
	for i, contact := range write.Contacts {
		emails[i] = contact.Email
	}
	suppressed, err := suppressedAmong(ctx, tx, emails)
	if err != nil {
		return nil, err
	}

	contacts := make([]*domain.Contact, 0, len(write.Contacts))
	for _, contact := range write.Contacts {
		if _, held := suppressed[contact.Email]; held {
			outcome.Suppressed = append(outcome.Suppressed, contact.Email)
			continue
		}
		contacts = append(contacts, contact)
	}
	checks := make([]domain.EmailCheckWrite, 0, len(write.Checks))
	for _, check := range write.Checks {
		if _, held := suppressed[check.Email]; !held {
			checks = append(checks, check)
		}
	}

	written := make(map[string]struct{}, len(contacts))
	for start := 0; start < len(contacts); start += domain.BulkImportChunkSize {
		end := start + domain.BulkImportChunkSize
		if end > len(contacts) {
			end = len(contacts)
		}
		chunk := contacts[start:end]
		inChunk := make(map[string]struct{}, len(chunk))
		for _, contact := range chunk {
			inChunk[contact.Email] = struct{}{}
		}
		chunkChecks := make([]domain.EmailCheckWrite, 0, len(chunk))
		for _, check := range checks {
			if _, ok := inChunk[check.Email]; ok {
				chunkChecks = append(chunkChecks, check)
			}
		}
		results, err := bulkUpsertContactsTx(ctx, tx, chunk, chunkChecks, write.SkipExisting, write.Protection)
		if err != nil {
			return nil, err
		}
		for _, result := range results {
			written[result.Email] = struct{}{}
			if result.Protected && len(write.ListIDs) > 0 {
				outcome.LeftOffLists = append(outcome.LeftOffLists, result.Email)
			}
			if result.KeptStricter {
				outcome.KeptStricter = append(outcome.KeptStricter, result.Email)
			}
		}
	}

	writtenEmails := make([]string, 0, len(written))
	for _, contact := range contacts {
		if _, ok := written[contact.Email]; ok {
			writtenEmails = append(writtenEmails, contact.Email)
		} else {
			outcome.AlreadyContact = append(outcome.AlreadyContact, contact.Email)
		}
	}
	outcome.Written = writtenEmails

	// Somebody who may not be mailed joins no list: joining one can start a flow. Nobody is taken
	// off a list they are on.
	joining := writtenEmails
	if len(outcome.LeftOffLists) > 0 {
		off := make(map[string]struct{}, len(outcome.LeftOffLists))
		for _, email := range outcome.LeftOffLists {
			off[email] = struct{}{}
		}
		joining = make([]string, 0, len(writtenEmails))
		for _, email := range writtenEmails {
			if _, left := off[email]; !left {
				joining = append(joining, email)
			}
		}
	}
	if err := bulkAddContactsToListsOn(ctx, tx, joining, write.ListIDs, domain.ContactListStatusActive); err != nil {
		return nil, err
	}
	return outcome, nil
}

// suppressedAmong returns the addresses (lower-cased) that email_suppressions holds, one query.
func suppressedAmong(ctx context.Context, tx *sql.Tx, emails []string) (map[string]struct{}, error) {
	held := map[string]struct{}{}
	rows, err := tx.QueryContext(ctx, `SELECT email FROM email_suppressions WHERE email = ANY($1)`, pq.Array(emails))
	if err != nil {
		return nil, fmt.Errorf("failed to read email suppressions: %w", err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var email string
		if err := rows.Scan(&email); err != nil {
			return nil, err
		}
		held[email] = struct{}{}
	}
	return held, rows.Err()
}
