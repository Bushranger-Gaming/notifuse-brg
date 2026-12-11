package repository

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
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

func scanSenderDomain(scanner interface{ Scan(dest ...interface{}) error }) (*domain.SenderDomain, error) {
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
		caps[name] = cap
	}
	return caps, rows.Err()
}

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
				AND coalesce(status_info, '') ~ '^\\s*4') AS deferred,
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
