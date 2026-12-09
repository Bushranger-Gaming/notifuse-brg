package migrations

import (
	"context"
	"fmt"

	"github.com/lib/pq"

	"github.com/Notifuse/notifuse/config"
	"github.com/Notifuse/notifuse/internal/domain"
)

// V49Migration reclassifies the throttling deferrals the delivery-events ingest
// stored as soft bounces: the rows of inbound_webhook_events the sync job reported
// as a bounce_soft whose reason says the provider deferred the send for the
// sender's pace or reputation (Gmail's 421 rate deferrals, a relay's "throttling")
// become deferred events, the type the ingest itself writes for them since this
// version. A deferral says nothing about the recipient, so it must not count as a
// soft bounce on the Deliverability page — where it did, by the thousand on a day
// the upstream throttled.
//
// Only the ingest's own rows are touched: integration_id 'delivery-events' and
// bounce_type 'softbounce'. A built-in provider's webhook bounces keep their
// meaning whatever their diagnostic says; those providers retry on their own
// schedule and their deferrals are not reported as bounces.
//
// The rows are read in batches, keyset-paged on id, and matched in Go, so the one
// list of deferral phrases (domain.IsThrottlingDeferral) decides both what the
// ingest stores and what this migration reclassifies. A row that is not a
// deferral stays as it is and keeps matching the query, which is why the page
// moves past it on id rather than on what the batch rewrote. Idempotent: a
// reclassified row no longer matches the query at all. The reclassification is
// an UPDATE, and the changes trigger on inbound_webhook_events fires on INSERT
// only, so no timeline rows are written for it.
type V49Migration struct{}

// v49ReclassifyBatch is how many ingest bounce rows are read and judged per round,
// so no one statement carries an unbounded list of ids.
const v49ReclassifyBatch = 500

func (m *V49Migration) GetMajorVersion() float64 { return 49.0 }

func (m *V49Migration) HasSystemUpdate() bool { return false }

func (m *V49Migration) HasWorkspaceUpdate() bool { return true }

func (m *V49Migration) ShouldRestartServer() bool { return false }

func (m *V49Migration) UpdateSystem(ctx context.Context, cfg *config.Config, db DBExecutor) error {
	return nil
}

// v49CandidatesSQL selects the ingest's soft-bounce rows after the last id a
// previous batch judged, oldest first, a batch at a time.
const v49CandidatesSQL = `
	SELECT id, COALESCE(bounce_diagnostic, '')
	FROM inbound_webhook_events
	WHERE type = 'bounce'
		AND integration_id = 'delivery-events'
		AND bounce_type = 'softbounce'
		AND id > $2
	ORDER BY id
	LIMIT $1`

func (m *V49Migration) UpdateWorkspace(ctx context.Context, cfg *config.Config, workspace *domain.Workspace, db DBExecutor) error {
	// The zero uuid: every row's id sorts above it, and unlike "" it parses as
	// the uuid the comparison infers for the parameter.
	lastID := "00000000-0000-0000-0000-000000000000"
	for {
		rows, err := db.QueryContext(ctx, v49CandidatesSQL, v49ReclassifyBatch, lastID)
		if err != nil {
			return fmt.Errorf("v49: failed to read the ingested soft bounces of workspace %s: %w", workspace.ID, err)
		}
		var ids []string
		read := 0
		for rows.Next() {
			var id, diagnostic string
			if err := rows.Scan(&id, &diagnostic); err != nil {
				_ = rows.Close()
				return fmt.Errorf("v49: failed to read an ingested soft bounce of workspace %s: %w", workspace.ID, err)
			}
			read++
			lastID = id
			if domain.IsThrottlingDeferral(diagnostic) {
				ids = append(ids, id)
			}
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return fmt.Errorf("v49: failed to read the ingested soft bounces of workspace %s: %w", workspace.ID, err)
		}
		_ = rows.Close()

		if len(ids) > 0 {
			if _, err := db.ExecContext(ctx,
				`UPDATE inbound_webhook_events SET type = 'deferred' WHERE id = ANY($1)`,
				pq.Array(ids)); err != nil {
				return fmt.Errorf("v49: failed to reclassify throttling deferrals of workspace %s: %w", workspace.ID, err)
			}
		}

		// A short batch read the table's end: every row has been judged.
		if read < v49ReclassifyBatch {
			return nil
		}
	}
}

func init() {
	Register(&V49Migration{})
}
