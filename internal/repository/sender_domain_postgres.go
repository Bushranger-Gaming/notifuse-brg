package repository

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/lib/pq"
)

// SenderDomainRepository reads and writes the sender_domains table of a workspace
// database. The table is written whole rows through the sender domains API and read by
// the queue worker on every round (DailyCaps) and by the Sender domains page (List,
// StatsSince); every query is a primary-key or index read.
type SenderDomainRepository struct {
	workspaceRepo domain.WorkspaceRepository
}

// NewSenderDomainRepository creates a SenderDomainRepository.
func NewSenderDomainRepository(workspaceRepo domain.WorkspaceRepository) *SenderDomainRepository {
	return &SenderDomainRepository{workspaceRepo: workspaceRepo}
}

// senderDomainColumns is every column of sender_domains, in the order the scans read them.
const senderDomainColumns = `domain, daily_cap, warmup_day, warmup_status, warmup_gates_enabled,
	warmup_hold, warmup_start_date, last_reason, blocklist_status, blocklist_since,
	blocklist_checked_at, vendor_info, updated_at, updated_by`

func scanSenderDomain(scanner interface {
	Scan(dest ...interface{}) error
}) (*domain.SenderDomain, error) {
	record := &domain.SenderDomain{}
	// vendor_info is scanned through a plain byte slice: a NULL column cannot land in a
	// json.RawMessage, and a domain the provider said nothing about has none.
	var vendorInfo []byte
	err := scanner.Scan(
		&record.Domain,
		&record.DailyCap,
		&record.WarmupDay,
		&record.WarmupStatus,
		&record.WarmupGatesEnabled,
		&record.WarmupHold,
		&record.WarmupStartDate,
		&record.LastReason,
		&record.BlocklistStatus,
		&record.BlocklistSince,
		&record.BlocklistCheckedAt,
		&vendorInfo,
		&record.UpdatedAt,
		&record.UpdatedBy,
	)
	if err != nil {
		return nil, err
	}
	record.VendorInfo = json.RawMessage(vendorInfo)
	return record, nil
}

// List returns every stored record, by domain.
func (r *SenderDomainRepository) List(ctx context.Context, workspaceID string) ([]domain.SenderDomain, error) {
	db, err := r.workspaceRepo.GetConnection(ctx, workspaceID)
	if err != nil {
		return nil, fmt.Errorf("failed to get workspace connection: %w", err)
	}

	rows, err := db.QueryContext(ctx, `SELECT `+senderDomainColumns+` FROM sender_domains ORDER BY domain`)
	if err != nil {
		return nil, fmt.Errorf("failed to list sender domains: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var records []domain.SenderDomain
	for rows.Next() {
		record, err := scanSenderDomain(rows)
		if err != nil {
			return nil, fmt.Errorf("failed to read a sender domain: %w", err)
		}
		records = append(records, *record)
	}
	return records, rows.Err()
}

// Get returns one record, or nil when the domain has none.
func (r *SenderDomainRepository) Get(ctx context.Context, workspaceID, domainName string) (*domain.SenderDomain, error) {
	db, err := r.workspaceRepo.GetConnection(ctx, workspaceID)
	if err != nil {
		return nil, fmt.Errorf("failed to get workspace connection: %w", err)
	}

	row := db.QueryRowContext(ctx, `SELECT `+senderDomainColumns+` FROM sender_domains WHERE domain = $1`, domainName)
	record, err := scanSenderDomain(row)
	if err != nil {
		if err == sql.ErrNoRows {
			return nil, nil
		}
		return nil, fmt.Errorf("failed to get the sender domain: %w", err)
	}
	return record, nil
}

// Upsert writes one record whole; the row's key is its Domain.
func (r *SenderDomainRepository) Upsert(ctx context.Context, workspaceID string, record *domain.SenderDomain) error {
	db, err := r.workspaceRepo.GetConnection(ctx, workspaceID)
	if err != nil {
		return fmt.Errorf("failed to get workspace connection: %w", err)
	}

	var vendorInfo interface{}
	if len(record.VendorInfo) > 0 {
		vendorInfo = []byte(record.VendorInfo)
	}

	_, err = db.ExecContext(ctx, `
		INSERT INTO sender_domains (
			domain, daily_cap, warmup_day, warmup_status, warmup_gates_enabled,
			warmup_hold, warmup_start_date, last_reason, blocklist_status, blocklist_since,
			blocklist_checked_at, vendor_info, updated_at, updated_by
		) VALUES (
			$1, $2, $3, $4, $5,
			$6, $7, $8, $9, $10,
			$11, $12, $13, $14
		)
		ON CONFLICT (domain) DO UPDATE SET
			daily_cap = EXCLUDED.daily_cap,
			warmup_day = EXCLUDED.warmup_day,
			warmup_status = EXCLUDED.warmup_status,
			warmup_gates_enabled = EXCLUDED.warmup_gates_enabled,
			warmup_hold = EXCLUDED.warmup_hold,
			warmup_start_date = EXCLUDED.warmup_start_date,
			last_reason = EXCLUDED.last_reason,
			blocklist_status = EXCLUDED.blocklist_status,
			blocklist_since = EXCLUDED.blocklist_since,
			blocklist_checked_at = EXCLUDED.blocklist_checked_at,
			vendor_info = EXCLUDED.vendor_info,
			updated_at = EXCLUDED.updated_at,
			updated_by = EXCLUDED.updated_by
	`,
		record.Domain,
		record.DailyCap,
		record.WarmupDay,
		record.WarmupStatus,
		record.WarmupGatesEnabled,
		record.WarmupHold,
		record.WarmupStartDate,
		record.LastReason,
		record.BlocklistStatus,
		record.BlocklistSince,
		record.BlocklistCheckedAt,
		vendorInfo,
		record.UpdatedAt,
		record.UpdatedBy,
	)
	if err != nil {
		return fmt.Errorf("failed to upsert the sender domain: %w", err)
	}
	return nil
}

// DailyCaps returns the cap of every domain that has a record.
func (r *SenderDomainRepository) DailyCaps(ctx context.Context, workspaceID string) (map[string]int, error) {
	db, err := r.workspaceRepo.GetConnection(ctx, workspaceID)
	if err != nil {
		return nil, fmt.Errorf("failed to get workspace connection: %w", err)
	}

	rows, err := db.QueryContext(ctx, `SELECT domain, daily_cap FROM sender_domains`)
	if err != nil {
		return nil, fmt.Errorf("failed to read the sender domain caps: %w", err)
	}
	defer func() { _ = rows.Close() }()

	caps := make(map[string]int)
	for rows.Next() {
		var name string
		var cap int
		if err := rows.Scan(&name, &cap); err != nil {
			return nil, fmt.Errorf("failed to read a sender domain cap: %w", err)
		}
		// Keyed the way the worker reads a row's From domain, whoever wrote the row's key.
		caps[domain.NormalizeSenderDomain(name)] = cap
	}
	return caps, rows.Err()
}

// senderDomainDeferralPattern is what a failed send's status_info says when the receiving
// server deferred it: a 4xx reply code opening a line ("451 4.7.1 try again later") or a 4.x.x
// enhanced status code, never a number inside a longer one or an IPv4 address. It is written
// with [0-9] and no backslash, which a Go raw string and a PostgreSQL string literal would read
// each their own way.
const senderDomainDeferralPattern = `(^|[^0-9.])(4[0-9]{2}([ -]|$)|4[.][0-9]{1,3}[.][0-9]{1,3}([^0-9.]|$))`

// StatsSince returns each domain's sends from the given moment on. A message belongs to
// the domain of the From address its channel options carry, which every queued send
// records; a deferral is a send that failed on a 4xx answer and never bounced — the same
// reading the warm-up controller makes of Postal and SMTP mail. The sent_at index carries
// the range.
func (r *SenderDomainRepository) StatsSince(ctx context.Context, workspaceID string, since time.Time) (map[string]domain.SenderDomainStats, error) {
	db, err := r.workspaceRepo.GetConnection(ctx, workspaceID)
	if err != nil {
		return nil, fmt.Errorf("failed to get workspace connection: %w", err)
	}

	rows, err := db.QueryContext(ctx, `
		SELECT lower(split_part(channel_options->>'from_address', '@', 2)) AS sender_domain,
			COUNT(*) AS sent,
			COUNT(*) FILTER (WHERE delivered_at IS NOT NULL) AS delivered,
			COUNT(*) FILTER (WHERE failed_at IS NOT NULL AND bounced_at IS NULL
				AND coalesce(status_info, '') ~ '`+senderDomainDeferralPattern+`') AS deferred,
			COUNT(*) FILTER (WHERE bounced_at IS NOT NULL) AS bounced
		FROM message_history
		WHERE sent_at >= $1
			AND channel = 'email'
			AND channel_options->>'from_address' IS NOT NULL
		GROUP BY sender_domain
	`, since)
	if err != nil {
		return nil, fmt.Errorf("failed to read the sender domain stats: %w", err)
	}
	defer func() { _ = rows.Close() }()

	stats := make(map[string]domain.SenderDomainStats)
	for rows.Next() {
		var name string
		var one domain.SenderDomainStats
		if err := rows.Scan(&name, &one.Sent, &one.Delivered, &one.Deferred, &one.Bounced); err != nil {
			return nil, fmt.Errorf("failed to read a sender domain's stats: %w", err)
		}
		stats[name] = one
	}
	return stats, rows.Err()
}

// PoolUsers returns every broadcast not yet finished and every automation not deleted that has
// a sender pool, with the ids of the senders in it. Both are one pass over a table that holds
// a workspace's few hundred broadcasts and automations, each row read for the pools its JSON
// carries; a row with none yields nothing.
func (r *SenderDomainRepository) PoolUsers(ctx context.Context, workspaceID string) ([]domain.SenderPoolUser, error) {
	db, err := r.workspaceRepo.GetConnection(ctx, workspaceID)
	if err != nil {
		return nil, fmt.Errorf("failed to get workspace connection: %w", err)
	}

	rows, err := db.QueryContext(ctx, `
		SELECT 'broadcast' AS kind, b.id, b.name, pool_sender ->> 'sender_id' AS sender_id
		FROM broadcasts b
		CROSS JOIN LATERAL jsonb_array_elements(
			CASE WHEN jsonb_typeof(b.test_settings -> 'variations') = 'array'
				THEN b.test_settings -> 'variations' ELSE '[]'::jsonb END) AS v
		CROSS JOIN LATERAL jsonb_array_elements(
			CASE WHEN jsonb_typeof(v -> 'sender_pool' -> 'senders') = 'array'
				THEN v -> 'sender_pool' -> 'senders' ELSE '[]'::jsonb END) AS pool_sender
		WHERE b.status NOT IN ('processed', 'cancelled', 'failed')
		UNION ALL
		SELECT 'automation' AS kind, a.id, a.name, pool_sender ->> 'sender_id' AS sender_id
		FROM automations a
		CROSS JOIN LATERAL jsonb_array_elements(
			CASE WHEN jsonb_typeof(a.nodes) = 'array' THEN a.nodes ELSE '[]'::jsonb END) AS n
		CROSS JOIN LATERAL jsonb_array_elements(
			CASE WHEN jsonb_typeof(n -> 'config' -> 'sender_pool' -> 'senders') = 'array'
				THEN n -> 'config' -> 'sender_pool' -> 'senders' ELSE '[]'::jsonb END) AS pool_sender
		WHERE a.deleted_at IS NULL AND n ->> 'type' = 'email'
		ORDER BY 1, 3, 2
	`)
	if err != nil {
		return nil, fmt.Errorf("failed to read the sender pools: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var users []domain.SenderPoolUser
	for rows.Next() {
		var kind, id, name string
		var senderID sql.NullString
		if err := rows.Scan(&kind, &id, &name, &senderID); err != nil {
			return nil, fmt.Errorf("failed to read a sender pool: %w", err)
		}
		if !senderID.Valid || senderID.String == "" {
			continue
		}
		if n := len(users); n > 0 && users[n-1].Kind == kind && users[n-1].ID == id {
			users[n-1].SenderIDs = append(users[n-1].SenderIDs, senderID.String)
			continue
		}
		users = append(users, domain.SenderPoolUser{Kind: kind, ID: id, Name: name, SenderIDs: []string{senderID.String}})
	}
	return users, rows.Err()
}

// SendTimesSince returns, for each of the domains given, when its messages were sent from the
// given moment on, oldest first. A message belongs to the domain of the From address its channel
// options carry, as in StatsSince; the sent_at index carries the range, and only the rows of the
// named domains come back, which is at most what their caps let through in a day.
func (r *SenderDomainRepository) SendTimesSince(ctx context.Context, workspaceID string, domains []string, since time.Time) (map[string][]time.Time, error) {
	times := make(map[string][]time.Time, len(domains))
	if len(domains) == 0 {
		return times, nil
	}
	db, err := r.workspaceRepo.GetConnection(ctx, workspaceID)
	if err != nil {
		return nil, fmt.Errorf("failed to get workspace connection: %w", err)
	}

	rows, err := db.QueryContext(ctx, `
		SELECT lower(split_part(channel_options->>'from_address', '@', 2)) AS sender_domain, sent_at
		FROM message_history
		WHERE sent_at >= $1
			AND channel = 'email'
			AND lower(split_part(channel_options->>'from_address', '@', 2)) = ANY($2)
		ORDER BY sent_at
	`, since, pq.Array(domains))
	if err != nil {
		return nil, fmt.Errorf("failed to read the sender domain sends: %w", err)
	}
	defer func() { _ = rows.Close() }()

	for rows.Next() {
		var name string
		var sentAt time.Time
		if err := rows.Scan(&name, &sentAt); err != nil {
			return nil, fmt.Errorf("failed to read a sender domain send: %w", err)
		}
		times[name] = append(times[name], sentAt)
	}
	return times, rows.Err()
}
