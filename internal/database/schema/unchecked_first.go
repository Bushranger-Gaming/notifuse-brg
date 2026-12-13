package schema

import (
	"fmt"

	"github.com/Notifuse/notifuse/internal/domain"
)

// EmailQueueUncheckedFirstColumn is the mark on a waiting email: it is a first email to
// somebody without a good mailbox check (domain.IsUncheckedFirst) and counts in its sender
// domain's unchecked share. A column of its own, not a field of the payload, so that it can be
// changed without rewriting the row's 10 kB. Written when the email is queued, and only ever
// turned from true to false afterwards. The migration adds it with the rows already waiting
// marked; fresh workspaces get it from internal/database/init.go.
const EmailQueueUncheckedFirstColumn = `unchecked_first BOOLEAN NOT NULL DEFAULT false`

// UncheckedFirstSilentCTE is the common table expression silent(integration_id): the email
// integrations that sent something of late and reported nothing of it (the Postal kind), read
// as domain.SilentIntegrations reads them: sent any in the lookback, no delivered_at, and not
// so many bounces that the bounces are the report (domain.SenderIntegrationResults.Reported).
// now names the placeholder of the moment the lookback ends at.
func UncheckedFirstSilentCTE(now string) string {
	return fmt.Sprintf(`silent AS (
		SELECT integration_id FROM (
			SELECT channel_options->>'integration_id' AS integration_id,
				COUNT(*) AS sent,
				COUNT(*) FILTER (WHERE bounced_at IS NOT NULL) AS bounced,
				COUNT(*) FILTER (WHERE delivered_at IS NOT NULL) AS delivered
			FROM message_history
			WHERE sent_at >= %[1]s::timestamptz - interval '%[2]d seconds' AND channel = 'email'
				AND (failed_at IS NULL OR bounced_at IS NOT NULL)
				AND channel_options->>'integration_id' IS NOT NULL
			GROUP BY 1
		) results
		WHERE sent > 0 AND delivered = 0
			AND NOT (bounced >= %[3]d AND bounced * 100 >= %[4]g * sent)
	)`, now, int64(domain.SenderResultsLookback.Seconds()), domain.SenderResultsMinBounced, domain.SenderResultsMinBouncedPct)
}

// UncheckedFirstGoodCheckSQL is true when the address (an SQL expression) has a good check on
// its contact: valid, and not one of the reasons that say the server accepts every address
// (domain.EmailCheck.Good). An address with no contact has none.
func UncheckedFirstGoodCheckSQL(email string) string {
	reasons := ""
	for i, reason := range domain.AcceptsAllReasons() {
		if i > 0 {
			reasons += ", "
		}
		reasons += "'" + reason + "'"
	}
	return fmt.Sprintf(`EXISTS (
		SELECT 1 FROM contacts c
		WHERE c.email = %s AND c.email_check_status = '%s'
			AND lower(btrim(COALESCE(c.email_check_reason, ''))) NOT IN (%s)
	)`, email, domain.EmailCheckStatusValid, reasons)
}

// UncheckedFirstDeliveredSQL is true when something of ours was ever delivered to the address
// (domain.HasDelivery): a message_history row with delivered_at, or, through an integration
// that reports no results (the silent CTE must be in the statement), a row sent more than
// domain.SilentDeliveryAfter before now that neither failed nor bounced.
func UncheckedFirstDeliveredSQL(email, now string) string {
	return fmt.Sprintf(`EXISTS (
		SELECT 1 FROM message_history mh
		WHERE mh.contact_email = %s
			AND %s
	)`, email, UncheckedFirstDeliveredRowSQL(now))
}

// UncheckedFirstDeliveredRowSQL is the condition on one message_history row, named mh, that makes it
// a delivery for UncheckedFirstDeliveredSQL.
func UncheckedFirstDeliveredRowSQL(now string) string {
	return fmt.Sprintf(`(mh.delivered_at IS NOT NULL
				OR (mh.failed_at IS NULL AND mh.bounced_at IS NULL
					AND mh.sent_at < %s::timestamptz - interval '%d seconds'
					AND mh.channel_options->>'integration_id' IN (SELECT integration_id FROM silent)))`, now, int64(domain.SilentDeliveryAfter.Seconds()))
}

// UncheckedFirstSQL is true when the address is a first email to somebody without a good
// check: the SQL twin of domain.IsUncheckedFirst with leftOut false (the caller leaves the
// left-out flows out of the rows it asks about). The silent CTE must be in the statement.
func UncheckedFirstSQL(email, now string) string {
	return "(NOT " + UncheckedFirstGoodCheckSQL(email) + " AND NOT " + UncheckedFirstDeliveredSQL(email, now) + ")"
}
