package repository

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"github.com/Notifuse/notifuse/internal/database"
	"github.com/Notifuse/notifuse/internal/domain"
)

// NightPauseRepository reads and writes the night_pauses table of a workspace database.
// The table is small (one row per level that carries a setting of its own), every query is
// a primary-key or a full-table read, and it is read by the queue worker once a round.
type NightPauseRepository struct {
	workspaceRepo domain.WorkspaceRepository
}

// NewNightPauseRepository creates a NightPauseRepository.
func NewNightPauseRepository(workspaceRepo domain.WorkspaceRepository) *NightPauseRepository {
	return &NightPauseRepository{workspaceRepo: workspaceRepo}
}

// getDB opens the workspace's database.
func (r *NightPauseRepository) getDB(ctx context.Context, workspaceID string) (*sql.DB, error) {
	if r.workspaceRepo == nil {
		return nil, fmt.Errorf("night pauses: no workspace repository")
	}
	return r.workspaceRepo.GetConnection(ctx, workspaceID)
}

// List answers every row of the workspace's own settings, senders, flows and broadcasts
// together, in a stable order.
func (r *NightPauseRepository) List(ctx context.Context, workspaceID string) ([]domain.NightPauseRow, error) {
	db, err := r.getDB(ctx, workspaceID)
	if err != nil {
		return nil, fmt.Errorf("failed to get workspace connection: %w", err)
	}

	rows, err := db.QueryContext(ctx, `
		SELECT kind, ref, mode, from_time, to_time, updated_at, updated_by
		FROM night_pauses
		ORDER BY kind, ref
	`)
	if err != nil {
		return nil, fmt.Errorf("failed to list the night pause settings: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var settings []domain.NightPauseRow
	for rows.Next() {
		var row domain.NightPauseRow
		if err := rows.Scan(&row.Kind, &row.Ref, &row.Mode, &row.From, &row.To, &row.UpdatedAt, &row.UpdatedBy); err != nil {
			return nil, fmt.Errorf("failed to read a night pause setting: %w", err)
		}
		settings = append(settings, row)
	}
	return settings, rows.Err()
}

// Upsert writes one level's own setting. mode is "hours" (from and to both set) or "never"
// (both nil); anything else is refused here rather than written half.
func (r *NightPauseRepository) Upsert(ctx context.Context, workspaceID string, row domain.NightPauseRow) error {
	db, err := r.getDB(ctx, workspaceID)
	if err != nil {
		return fmt.Errorf("failed to get workspace connection: %w", err)
	}
	// In a transaction that says who writes, for the record of changes.
	return database.InChangeTx(ctx, db, workspaceID, domain.ChangePartNightPause, func(tx *sql.Tx) error {
		return r.upsert(ctx, tx, row)
	})
}

// UpsertTx is Upsert inside a transaction the caller opened on the workspace database.
func (r *NightPauseRepository) UpsertTx(ctx context.Context, tx *sql.Tx, row domain.NightPauseRow) error {
	if err := database.SetChangeWho(ctx, tx, "", domain.ChangePartNightPause); err != nil {
		return err
	}
	return r.upsert(ctx, tx, row)
}

// upsert writes the row through whichever executor it is given.
func (r *NightPauseRepository) upsert(ctx context.Context, exec interface {
	ExecContext(context.Context, string, ...interface{}) (sql.Result, error)
}, row domain.NightPauseRow) error {
	switch row.Mode {
	case domain.NightPauseModeNever:
		row.From, row.To = nil, nil
	case domain.NightPauseModeHours:
		if row.From == nil || row.To == nil {
			return fmt.Errorf("night pauses: hours need from and to")
		}
	default:
		return fmt.Errorf("night pauses: mode must be %q or %q", domain.NightPauseModeHours, domain.NightPauseModeNever)
	}
	if row.UpdatedAt.IsZero() {
		row.UpdatedAt = time.Now().UTC()
	}

	_, err := exec.ExecContext(ctx, `
		INSERT INTO night_pauses (kind, ref, mode, from_time, to_time, updated_at, updated_by)
		VALUES ($1, $2, $3, $4, $5, $6, $7)
		ON CONFLICT (kind, ref) DO UPDATE SET
			mode = EXCLUDED.mode, from_time = EXCLUDED.from_time, to_time = EXCLUDED.to_time,
			updated_at = EXCLUDED.updated_at, updated_by = EXCLUDED.updated_by
	`, row.Kind, row.Ref, row.Mode, row.From, row.To, row.UpdatedAt, row.UpdatedBy)
	if err != nil {
		return fmt.Errorf("failed to write the night pause setting: %w", err)
	}
	return nil
}

// Delete removes one level's own setting, so the level follows the one above.
func (r *NightPauseRepository) Delete(ctx context.Context, workspaceID, kind, ref string) error {
	db, err := r.getDB(ctx, workspaceID)
	if err != nil {
		return fmt.Errorf("failed to get workspace connection: %w", err)
	}
	// In a transaction that says who writes, for the record of changes.
	return database.InChangeTx(ctx, db, workspaceID, domain.ChangePartNightPause, func(tx *sql.Tx) error {
		return r.delete(ctx, tx, kind, ref)
	})
}

// DeleteTx is Delete inside a transaction the caller opened on the workspace database.
func (r *NightPauseRepository) DeleteTx(ctx context.Context, tx *sql.Tx, kind, ref string) error {
	if err := database.SetChangeWho(ctx, tx, "", domain.ChangePartNightPause); err != nil {
		return err
	}
	return r.delete(ctx, tx, kind, ref)
}

// delete removes the row through whichever executor it is given.
func (r *NightPauseRepository) delete(ctx context.Context, exec interface {
	ExecContext(context.Context, string, ...interface{}) (sql.Result, error)
}, kind, ref string) error {
	_, err := exec.ExecContext(ctx, `DELETE FROM night_pauses WHERE kind = $1 AND ref = $2`, kind, ref)
	if err != nil {
		return fmt.Errorf("failed to delete the night pause setting: %w", err)
	}
	return nil
}
