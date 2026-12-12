package schema

// EmailQueueSenderDomainColumn is the queue's own column of the mail domain of a row's From
// address: generated from the payload, STORED, by the one reading every other place uses
// (repository.senderDomainOfSQL — the lower-cased mail domain after the last "@", the ASCII
// whitespace trimmed, "" for an address with none), so a fetch that holds a domain's rows out
// reads the domain out of the row itself instead of computing it over the payload's 10 kB for
// every waiting row. Every writer is covered — the column cannot be given a value by hand, it
// is computed on INSERT and on every UPDATE that changes the payload, so a row whose From is
// changed after it was queued (a move to the integration that owns its sender) carries the
// domain of the From it will be sent with.
//
// PostgreSQL 17 accepts payload->>'from_address' in a generated column, so the expression needs
// no rewriting to say the same. The column is added to existing databases by the v58
// migration, which ADDs it with IF NOT EXISTS and holds the table's exclusive lock while it
// rewrites it; fresh workspaces get it from internal/database/init.go, whose CREATE TABLE
// carries this column.
const EmailQueueSenderDomainColumn = `sender_domain TEXT GENERATED ALWAYS AS (
	COALESCE(lower(substring(btrim(payload->>'from_address', E' \t\r\n\v\f') from '@([^@]*)$')), '')
) STORED`
