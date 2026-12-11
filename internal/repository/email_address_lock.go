package repository

import (
	"context"
	"fmt"

	"github.com/lib/pq"
)

// emailAddressLockClass is the first key of the per-address advisory lock the writers of
// email_suppressions (and of the list rows beside them) take, so they cannot deadlock on
// each other. The class keeps it apart from the other advisory locks of the system
// (database.WorkspaceDatabaseLockClass is 424_200_002); the second key is the address.
const emailAddressLockClass int32 = 424_200_003

// lockEmailAddressesQuery takes the transaction-scoped advisory lock of every distinct
// address of $2, in ascending key order, and holds them until the transaction ends. The key
// is hashtext(lower(address)): an address and its upper-case spelling share one lock, and two
// addresses that hash alike share one too, which only makes the lock coarser.
//
// The order is the point. The ORDER BY is on the key, which is not in the select list, and
// the function is volatile, so PostgreSQL evaluates it after the sort (the sort-input
// target of the planner postpones volatile expressions), one row at a time, in key order.
// Every transaction that locks several addresses through this statement therefore asks for
// them in the same global order, and two of them cannot each hold a lock the other waits
// for.
const lockEmailAddressesQuery = `
SELECT pg_advisory_xact_lock($1::integer, k)
FROM (SELECT DISTINCT hashtext(lower(e)) AS k FROM unnest($2::text[]) AS e) AS keys
ORDER BY k`

// lockEmailAddressesOfMessagesQuery is the same lock for the addresses of messages, which is
// what a status batch knows (message ids; the address is the message's contact_email, read
// here, which is the address the status function will write on).
const lockEmailAddressesOfMessagesQuery = `
SELECT pg_advisory_xact_lock($1::integer, k)
FROM (SELECT DISTINCT hashtext(lower(contact_email)) AS k FROM message_history WHERE id = ANY($2::text[])) AS keys
ORDER BY k`

// lockEmailAddresses takes the address locks of emails, in the one global order, inside the
// transaction execer belongs to. Called first by every transaction that writes several
// addresses' suppressions: contactLists.suppress, and the message status batch whose row
// triggers write email_suppressions and the list rows of the messages' contacts. Without it
// a batch whose rows lock the addresses A then B and a suppress of [B, A] each wait for the
// address the other holds.
func lockEmailAddresses(ctx context.Context, execer statusUpdateExecer, emails []string) error {
	if len(emails) == 0 {
		return nil
	}
	if _, err := execer.ExecContext(ctx, lockEmailAddressesQuery, emailAddressLockClass, pq.Array(emails)); err != nil {
		return fmt.Errorf("failed to lock the email addresses: %w", err)
	}
	return nil
}

// lockEmailAddressesOfMessages is lockEmailAddresses for the addresses of the given messages.
func lockEmailAddressesOfMessages(ctx context.Context, execer statusUpdateExecer, messageIDs []string) error {
	if len(messageIDs) == 0 {
		return nil
	}
	if _, err := execer.ExecContext(ctx, lockEmailAddressesOfMessagesQuery, emailAddressLockClass, pq.Array(messageIDs)); err != nil {
		return fmt.Errorf("failed to lock the email addresses of the messages: %w", err)
	}
	return nil
}
