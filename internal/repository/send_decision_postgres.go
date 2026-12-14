package repository

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"sort"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
)

// SendDecisionRepository is the comparison of the send decision's one door to the workspace database
// (docs/send-decision-shadow.md): it reads the groups of the waiting emails, writes the counts of a minute
// into send_decision_differences and send_decision_questions, and reads those two small tables for the route.
// It never writes the queue's table.
type SendDecisionRepository struct {
	workspaceRepo domain.WorkspaceRepository
}

// NewSendDecisionRepository creates a SendDecisionRepository.
func NewSendDecisionRepository(workspaceRepo domain.WorkspaceRepository) *SendDecisionRepository {
	return &SendDecisionRepository{workspaceRepo: workspaceRepo}
}

func (r *SendDecisionRepository) getDB(ctx context.Context, workspaceID string) (*sql.DB, error) {
	if r.workspaceRepo == nil {
		return nil, fmt.Errorf("send decision: no workspace repository")
	}
	return r.workspaceRepo.GetConnection(ctx, workspaceID)
}

// waitingGroupsSQL reads the groups of the emails the fetch would see (the same condition, emailQueueDue): the integration, the sender
// domain (the column the queue keeps), the mail domain of the recipient, the campaign and the mark. The payload is never read, so a group
// costs no more with 10 kB of payload to a row than with none. The destination group is not worked out here: a pattern match for each of
// 60,000 rows is most of what a read would cost, and the mail domains of the queue are few; Go names the group of each domain with the
// classifier every other place uses (domain.DestinationGroupOf), and merges the rows that are one group.
var waitingGroupsSQL = `
	SELECT integration_id, COALESCE(sender_domain, ''), ` + recipientDomainSQL + ` AS recipient_domain, source_type, source_id, unchecked_first,
		COUNT(*), MIN(id)
	FROM email_queue
	WHERE ` + emailQueueDue + `
	GROUP BY 1, 2, 3, 4, 5, 6
`

// WaitingGroups: see the interface. The caller gives it the context that holds the limit of two seconds.
func (r *SendDecisionRepository) WaitingGroups(ctx context.Context, workspaceID string) ([]domain.WaitingGroup, error) {
	db, err := r.getDB(ctx, workspaceID)
	if err != nil {
		return nil, fmt.Errorf("failed to get database connection: %w", err)
	}
	rows, err := db.QueryContext(ctx, waitingGroupsSQL)
	if err != nil {
		return nil, fmt.Errorf("failed to read the groups of the waiting emails: %w", err)
	}
	defer func() { _ = rows.Close() }()

	merged := map[domain.WaitingGroup]*domain.WaitingGroup{}
	var order []domain.WaitingGroup
	for rows.Next() {
		var group domain.WaitingGroup
		var recipientDomain, sourceType string
		if err := rows.Scan(&group.IntegrationID, &group.SenderDomain, &recipientDomain, &sourceType, &group.SourceID, &group.UncheckedFirst, &group.Count, &group.ExampleEntryID); err != nil {
			return nil, fmt.Errorf("failed to read a group of waiting emails: %w", err)
		}
		group.Group, group.SourceType = domain.DestinationGroupOf("x@"+recipientDomain), domain.EmailQueueSourceType(sourceType)
		key := group
		key.Count, key.ExampleEntryID = 0, ""
		if known, ok := merged[key]; ok {
			known.Count += group.Count
			if group.ExampleEntryID < known.ExampleEntryID {
				known.ExampleEntryID = group.ExampleEntryID
			}
			continue
		}
		merged[key] = &group
		order = append(order, key)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	groups := make([]domain.WaitingGroup, 0, len(order))
	for _, key := range order {
		groups = append(groups, *merged[key])
	}
	sort.Slice(groups, func(i, j int) bool {
		a, b := groups[i], groups[j]
		switch {
		case a.IntegrationID != b.IntegrationID:
			return a.IntegrationID < b.IntegrationID
		case a.SenderDomain != b.SenderDomain:
			return a.SenderDomain < b.SenderDomain
		case a.Group != b.Group:
			return a.Group < b.Group
		case a.SourceType != b.SourceType:
			return a.SourceType < b.SourceType
		case a.SourceID != b.SourceID:
			return a.SourceID < b.SourceID
		}
		return !a.UncheckedFirst && b.UncheckedFirst
	})
	return groups, nil
}

// flushSQL adds a minute's counts to the hour's rows, the differences and the questions, in one statement: the
// two data-modifying CTEs run whatever the last SELECT reads. A row that exists takes the counts on top of its own and
// the newest example; one that does not is made.
const flushSQL = `
	WITH d AS (
		INSERT INTO send_decision_differences (hour, moment, old_code, new_code, name, count, last_at, example_entry_id, example_facts)
		SELECT hour, moment, old_code, new_code, name, count, last_at, NULLIF(example_entry_id, ''), example_facts
		FROM jsonb_to_recordset($1::jsonb -> 'differences') AS x(hour timestamptz, moment smallint, old_code text, new_code text, name text,
			count bigint, last_at timestamptz, example_entry_id text, example_facts jsonb)
		ON CONFLICT (hour, moment, old_code, new_code, name) DO UPDATE SET
			count = send_decision_differences.count + EXCLUDED.count,
			last_at = GREATEST(send_decision_differences.last_at, EXCLUDED.last_at),
			example_entry_id = COALESCE(EXCLUDED.example_entry_id, send_decision_differences.example_entry_id),
			example_facts = COALESCE(EXCLUDED.example_facts, send_decision_differences.example_facts)
		RETURNING 1
	), q AS (
		INSERT INTO send_decision_questions (hour, moment, asked, emails_sent)
		SELECT hour, moment, asked, emails_sent
		FROM jsonb_to_recordset($1::jsonb -> 'questions') AS y(hour timestamptz, moment smallint, asked bigint, emails_sent bigint)
		ON CONFLICT (hour, moment) DO UPDATE SET
			asked = send_decision_questions.asked + EXCLUDED.asked,
			emails_sent = send_decision_questions.emails_sent + EXCLUDED.emails_sent
		RETURNING 1
	)
	SELECT (SELECT COUNT(*) FROM d) + (SELECT COUNT(*) FROM q)
`

// Flush: see the interface.
func (r *SendDecisionRepository) Flush(ctx context.Context, workspaceID string, batch domain.SendDecisionBatch) error {
	if len(batch.Differences) == 0 && len(batch.Questions) == 0 {
		return nil
	}
	db, err := r.getDB(ctx, workspaceID)
	if err != nil {
		return fmt.Errorf("failed to get database connection: %w", err)
	}
	// A list that is empty is "[]" and not "null": jsonb_to_recordset reads no rows from the one and fails on the other.
	if batch.Differences == nil {
		batch.Differences = []domain.SendDecisionDifference{}
	}
	if batch.Questions == nil {
		batch.Questions = []domain.SendDecisionQuestions{}
	}
	payload, err := json.Marshal(batch)
	if err != nil {
		return fmt.Errorf("failed to encode the counts: %w", err)
	}
	var written int
	if err := db.QueryRowContext(ctx, flushSQL, string(payload)).Scan(&written); err != nil {
		return fmt.Errorf("failed to write the counts of the send decision: %w", err)
	}
	return nil
}

// DeleteBefore: see the interface. Both tables, in one statement.
func (r *SendDecisionRepository) DeleteBefore(ctx context.Context, workspaceID string, before time.Time) error {
	db, err := r.getDB(ctx, workspaceID)
	if err != nil {
		return fmt.Errorf("failed to get database connection: %w", err)
	}
	return deleteSendDecisionBefore(ctx, db, before)
}

// DeleteBeforeIfIdle: see the interface. It reads the pool the connection manager already holds, and does nothing when there is none or fewer than two of
// its connections are idle: the delete never takes the last idle connection, because that is the one the sending would have asked for next. The count of
// idle connections is a snapshot and can be stale by the time the delete asks, so a delete that loses that race waits for a connection for at most its own
// time limit, once a day for a workspace.
func (r *SendDecisionRepository) DeleteBeforeIfIdle(ctx context.Context, workspaceID string, before time.Time) (bool, error) {
	if r.workspaceRepo == nil {
		return false, fmt.Errorf("send decision: no workspace repository")
	}
	db, open := r.workspaceRepo.GetOpenConnection(workspaceID)
	if !open || db == nil || db.Stats().Idle < 2 {
		return false, nil
	}
	if err := deleteSendDecisionBefore(ctx, db, before); err != nil {
		return false, err
	}
	return true, nil
}

func deleteSendDecisionBefore(ctx context.Context, db *sql.DB, before time.Time) error {
	var removed int
	err := db.QueryRowContext(ctx, `
		WITH d AS (DELETE FROM send_decision_differences WHERE hour < $1 RETURNING 1),
		     q AS (DELETE FROM send_decision_questions WHERE hour < $1 RETURNING 1)
		SELECT (SELECT COUNT(*) FROM d) + (SELECT COUNT(*) FROM q)`, before).Scan(&removed)
	if err != nil {
		return fmt.Errorf("failed to delete the old counts of the send decision: %w", err)
	}
	return nil
}

// Differences: see the interface.
func (r *SendDecisionRepository) Differences(ctx context.Context, workspaceID string, since time.Time) ([]domain.SendDecisionDifference, error) {
	db, err := r.getDB(ctx, workspaceID)
	if err != nil {
		return nil, fmt.Errorf("failed to get database connection: %w", err)
	}
	rows, err := db.QueryContext(ctx, `
		SELECT hour, moment, old_code, new_code, name, count, last_at, COALESCE(example_entry_id, ''), example_facts
		FROM send_decision_differences WHERE hour >= $1 ORDER BY hour, moment, old_code, new_code, name`, since)
	if err != nil {
		return nil, fmt.Errorf("failed to read the differences of the send decision: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []domain.SendDecisionDifference
	for rows.Next() {
		var d domain.SendDecisionDifference
		var facts []byte
		if err := rows.Scan(&d.Hour, &d.Moment, &d.OldCode, &d.NewCode, &d.Name, &d.Count, &d.LastAt, &d.ExampleEntryID, &facts); err != nil {
			return nil, fmt.Errorf("failed to read a difference of the send decision: %w", err)
		}
		if len(facts) > 0 {
			d.ExampleFacts = json.RawMessage(facts)
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// Questions: see the interface.
func (r *SendDecisionRepository) Questions(ctx context.Context, workspaceID string, since time.Time) ([]domain.SendDecisionQuestions, error) {
	db, err := r.getDB(ctx, workspaceID)
	if err != nil {
		return nil, fmt.Errorf("failed to get database connection: %w", err)
	}
	rows, err := db.QueryContext(ctx, `
		SELECT hour, moment, asked, emails_sent FROM send_decision_questions WHERE hour >= $1 ORDER BY hour, moment`, since)
	if err != nil {
		return nil, fmt.Errorf("failed to read the questions of the send decision: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []domain.SendDecisionQuestions
	for rows.Next() {
		var q domain.SendDecisionQuestions
		if err := rows.Scan(&q.Hour, &q.Moment, &q.Asked, &q.EmailsSent); err != nil {
			return nil, fmt.Errorf("failed to read the questions of an hour: %w", err)
		}
		out = append(out, q)
	}
	return out, rows.Err()
}
