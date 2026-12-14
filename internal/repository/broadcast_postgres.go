package repository

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"

	"github.com/Notifuse/notifuse/internal/database"
	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/lib/pq"
)

// broadcastListColumns is the ordered column list selected when listing
// broadcasts. The order must stay in sync with scanBroadcast.
const broadcastListColumns = `id,
			workspace_id,
			name,
			status,
			category,
			tags,
			audience,
			schedule,
			test_settings,
			utm_parameters,
			metadata,
			winning_template,
			test_sent_at,
			winner_sent_at,
			enqueued_count,
			created_at,
			updated_at,
			started_at,
			completed_at,
			cancelled_at,
			paused_at,
			pause_reason,
			data_feed,
			tracking_mode`

// escapeLikePattern escapes the characters that carry special meaning in a SQL
// LIKE/ILIKE pattern so a user-provided search term is matched literally.
func escapeLikePattern(s string) string {
	return strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(s)
}

// broadcastVariationsJSON is the broadcast's variations as a JSON array for the
// list filters. A broadcast saved without variations stores "variations": null,
// and jsonb_array_elements refuses a scalar (failing the whole list query), so
// anything that is not an array reads as no variations.
const broadcastVariationsJSON = `CASE
					WHEN jsonb_typeof(broadcasts.test_settings -> 'variations') = 'array'
					THEN broadcasts.test_settings -> 'variations'
					ELSE '[]'::jsonb
				END`

// tagsValue maps a tag list to its stored form: an empty or absent list is an
// empty array, because the tags columns are NOT NULL. Shared by every
// repository writing one of the classified entities' tags columns.
func tagsValue(tags []string) interface{} {
	if tags == nil {
		tags = []string{}
	}
	return pq.Array(tags)
}

// broadcastRepository implements domain.BroadcastRepository for PostgreSQL
type broadcastRepository struct {
	workspaceRepo domain.WorkspaceRepository
}

// NewBroadcastRepository creates a new PostgreSQL broadcast repository
func NewBroadcastRepository(workspaceRepo domain.WorkspaceRepository) domain.BroadcastRepository {
	return &broadcastRepository{
		workspaceRepo: workspaceRepo,
	}
}

// WithTransaction executes a function within a transaction
func (r *broadcastRepository) WithTransaction(ctx context.Context, workspaceID string, fn func(*sql.Tx) error) error {
	// Get the workspace database connection
	workspaceDB, err := r.workspaceRepo.GetConnection(ctx, workspaceID)
	if err != nil {
		return fmt.Errorf("failed to get workspace connection: %w", err)
	}

	// Begin a transaction
	tx, err := workspaceDB.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("failed to begin transaction: %w", err)
	}

	// Defer rollback - this will be a no-op if we successfully commit
	defer func() { _ = tx.Rollback() }()

	// Execute the provided function with the transaction
	if err := fn(tx); err != nil {
		return err
	}

	// Commit the transaction
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("failed to commit transaction: %w", err)
	}

	return nil
}

// CreateBroadcast persists a new broadcast
func (r *broadcastRepository) CreateBroadcast(ctx context.Context, broadcast *domain.Broadcast) error {
	return r.WithTransaction(ctx, broadcast.WorkspaceID, func(tx *sql.Tx) error {
		return r.CreateBroadcastTx(ctx, tx, broadcast)
	})
}

// CreateBroadcastTx persists a new broadcast within a transaction
func (r *broadcastRepository) CreateBroadcastTx(ctx context.Context, tx *sql.Tx, broadcast *domain.Broadcast) error {
	// Set created and updated timestamps
	now := time.Now().UTC()
	broadcast.CreatedAt = now
	broadcast.UpdatedAt = now

	// Say who writes, for the record of changes.
	if err := database.SetChangeWho(ctx, tx, broadcast.WorkspaceID, domain.ChangePartBroadcast); err != nil {
		return err
	}

	// Insert the broadcast
	query := `
		INSERT INTO broadcasts (
			id,
			workspace_id,
			name,
			status,
			category,
			tags,
			audience,
			schedule,
			test_settings,
			utm_parameters,
			metadata,
			winning_template,
			test_sent_at,
			winner_sent_at,
			enqueued_count,
			created_at,
			updated_at,
			started_at,
			completed_at,
			cancelled_at,
			paused_at,
			pause_reason,
			data_feed,
			tracking_mode
		) VALUES (
			$1, $2, $3, $4, NULLIF($5, ''), $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18, $19, $20, $21, $22, $23, NULLIF($24, '')
		)
	`

	_, err := tx.ExecContext(ctx, query,
		broadcast.ID,
		broadcast.WorkspaceID,
		broadcast.Name,
		broadcast.Status,
		broadcast.Category,
		tagsValue(broadcast.Tags),
		broadcast.Audience,
		broadcast.Schedule,
		broadcast.TestSettings,
		broadcast.UTMParameters,
		broadcast.Metadata,
		broadcast.WinningTemplate,
		broadcast.TestSentAt,
		broadcast.WinnerSentAt,
		broadcast.EnqueuedCount,
		broadcast.CreatedAt,
		broadcast.UpdatedAt,
		broadcast.StartedAt,
		broadcast.CompletedAt,
		broadcast.CancelledAt,
		broadcast.PausedAt,
		broadcast.PauseReason,
		broadcast.DataFeed,
		broadcast.TrackingMode,
	)

	if err != nil {
		return fmt.Errorf("failed to create broadcast: %w", err)
	}

	return nil
}

// getBroadcastQuery reads one broadcast by id; GetBroadcast and getBroadcastTx
// share it so the columns scanBroadcast expects are listed once.
const getBroadcastQuery = `
		SELECT
			id,
			workspace_id,
			name,
			status,
			category,
			tags,
			audience,
			schedule,
			test_settings,
			utm_parameters,
			metadata,
			winning_template,
			test_sent_at,
			winner_sent_at,
			enqueued_count,
			created_at,
			updated_at,
			started_at,
			completed_at,
			cancelled_at,
			paused_at,
			pause_reason,
			data_feed,
			tracking_mode
		FROM broadcasts
		WHERE id = $1 AND workspace_id = $2
	`

// GetBroadcast retrieves a broadcast by ID
func (r *broadcastRepository) GetBroadcast(ctx context.Context, workspaceID, id string) (*domain.Broadcast, error) {
	// Get the workspace database connection
	workspaceDB, err := r.workspaceRepo.GetConnection(ctx, workspaceID)
	if err != nil {
		return nil, fmt.Errorf("failed to get workspace connection: %w", err)
	}

	query := getBroadcastQuery

	row := workspaceDB.QueryRowContext(ctx, query, id, workspaceID)

	broadcast, err := scanBroadcast(row)
	if err == sql.ErrNoRows {
		return nil, &domain.ErrBroadcastNotFound{ID: id}
	}
	if err != nil {
		return nil, fmt.Errorf("failed to get broadcast: %w", err)
	}

	return broadcast, nil
}

// GetBroadcastTx retrieves a broadcast by ID within a transaction
func (r *broadcastRepository) GetBroadcastTx(ctx context.Context, tx *sql.Tx, workspaceID, id string) (*domain.Broadcast, error) {
	return r.getBroadcastTx(ctx, tx, workspaceID, id, "")
}

// GetBroadcastForUpdateTx retrieves a broadcast by ID within a transaction and
// locks its row until the transaction ends.
func (r *broadcastRepository) GetBroadcastForUpdateTx(ctx context.Context, tx *sql.Tx, workspaceID, id string) (*domain.Broadcast, error) {
	return r.getBroadcastTx(ctx, tx, workspaceID, id, "FOR UPDATE")
}

func (r *broadcastRepository) getBroadcastTx(ctx context.Context, tx *sql.Tx, workspaceID, id, lock string) (*domain.Broadcast, error) {
	query := getBroadcastQuery + lock

	row := tx.QueryRowContext(ctx, query, id, workspaceID)

	broadcast, err := scanBroadcast(row)
	if err == sql.ErrNoRows {
		return nil, &domain.ErrBroadcastNotFound{ID: id}
	}
	if err != nil {
		return nil, fmt.Errorf("failed to get broadcast: %w", err)
	}

	return broadcast, nil
}

// UpdateBroadcast updates an existing broadcast
func (r *broadcastRepository) UpdateBroadcast(ctx context.Context, broadcast *domain.Broadcast) error {
	return r.WithTransaction(ctx, broadcast.WorkspaceID, func(tx *sql.Tx) error {
		return r.UpdateBroadcastTx(ctx, tx, broadcast)
	})
}

// UpdateBroadcastTx updates an existing broadcast within a transaction
func (r *broadcastRepository) UpdateBroadcastTx(ctx context.Context, tx *sql.Tx, broadcast *domain.Broadcast) error {
	// Update the timestamp
	broadcast.UpdatedAt = time.Now().UTC()

	// Say who writes, for the record of changes.
	if err := database.SetChangeWho(ctx, tx, broadcast.WorkspaceID, domain.ChangePartBroadcast); err != nil {
		return err
	}

	query := `
		UPDATE broadcasts SET
			name = $3,
			status = $4,
			category = NULLIF($5, ''),
			tags = $6,
			audience = $7,
			schedule = $8,
			test_settings = $9,
			utm_parameters = $10,
			metadata = $11,
			winning_template = $12,
			test_sent_at = $13,
			winner_sent_at = $14,
			updated_at = $15,
			started_at = $16,
			completed_at = $17,
			cancelled_at = $18,
			paused_at = $19,
			pause_reason = $20,
			enqueued_count = $21,
			data_feed = $22,
			tracking_mode = NULLIF($23, '')
		WHERE id = $1 AND workspace_id = $2
			AND status != 'cancelled'
			AND status != 'processed'
	`

	result, err := tx.ExecContext(ctx, query,
		broadcast.ID,
		broadcast.WorkspaceID,
		broadcast.Name,
		broadcast.Status,
		broadcast.Category,
		tagsValue(broadcast.Tags),
		broadcast.Audience,
		broadcast.Schedule,
		broadcast.TestSettings,
		broadcast.UTMParameters,
		broadcast.Metadata,
		broadcast.WinningTemplate,
		broadcast.TestSentAt,
		broadcast.WinnerSentAt,
		broadcast.UpdatedAt,
		broadcast.StartedAt,
		broadcast.CompletedAt,
		broadcast.CancelledAt,
		broadcast.PausedAt,
		broadcast.PauseReason,
		broadcast.EnqueuedCount,
		broadcast.DataFeed,
		broadcast.TrackingMode,
	)

	if err != nil {
		return fmt.Errorf("failed to update broadcast: %w", err)
	}

	rowsAffected, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("failed to get rows affected: %w", err)
	}

	if rowsAffected == 0 {
		return &domain.ErrBroadcastNotFound{ID: broadcast.ID}
	}

	return nil
}

// UpdateBroadcastStatusTx updates only the status-lifecycle fields. Unlike
// UpdateBroadcastTx it does not enforce the "not already terminal" guard,
// so pause/resume/cancel flows can transition a Processed broadcast.
// Only updates: status, started_at, completed_at, cancelled_at, paused_at,
// pause_reason, updated_at.
func (r *broadcastRepository) UpdateBroadcastStatusTx(ctx context.Context, tx *sql.Tx, broadcast *domain.Broadcast) error {
	broadcast.UpdatedAt = time.Now().UTC()

	// Say who writes, for the record of changes.
	if err := database.SetChangeWho(ctx, tx, broadcast.WorkspaceID, domain.ChangePartBroadcast); err != nil {
		return err
	}

	query := `
		UPDATE broadcasts SET
			status = $3,
			started_at = $4,
			completed_at = $5,
			cancelled_at = $6,
			paused_at = $7,
			pause_reason = $8,
			updated_at = $9
		WHERE id = $1 AND workspace_id = $2
	`

	result, err := tx.ExecContext(ctx, query,
		broadcast.ID,
		broadcast.WorkspaceID,
		broadcast.Status,
		broadcast.StartedAt,
		broadcast.CompletedAt,
		broadcast.CancelledAt,
		broadcast.PausedAt,
		broadcast.PauseReason,
		broadcast.UpdatedAt,
	)
	if err != nil {
		return fmt.Errorf("failed to update broadcast status: %w", err)
	}

	rowsAffected, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("failed to get rows affected: %w", err)
	}
	if rowsAffected == 0 {
		return &domain.ErrBroadcastNotFound{ID: broadcast.ID}
	}
	return nil
}

// UpdateBroadcastStatusUnless writes the status, pause time and pause reason,
// unless the stored status is one of unless. The condition sits in the UPDATE
// itself: at READ COMMITTED, a write waiting on the row lock re-checks it once
// the holder commits, so one of those statuses committed after the caller's
// read is kept.
func (r *broadcastRepository) UpdateBroadcastStatusUnless(ctx context.Context, broadcast *domain.Broadcast, unless []domain.BroadcastStatus) (bool, error) {
	db, err := r.workspaceRepo.GetConnection(ctx, broadcast.WorkspaceID)
	if err != nil {
		return false, fmt.Errorf("failed to get workspace connection: %w", err)
	}

	broadcast.UpdatedAt = time.Now().UTC()

	// pq.Array binds a nil slice as NULL, and status <> ALL(NULL) matches no row.
	if unless == nil {
		unless = []domain.BroadcastStatus{}
	}

	// READ COMMITTED whatever the server's default: a stricter level fails the
	// write that waited on the row lock, instead of re-checking the row.
	tx, err := db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return false, fmt.Errorf("failed to begin transaction: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	// Say who writes, for the record of changes.
	if err := database.SetChangeWho(ctx, tx, broadcast.WorkspaceID, domain.ChangePartBroadcast); err != nil {
		return false, err
	}

	query := `
		UPDATE broadcasts SET status = $3, paused_at = $4, pause_reason = $5, updated_at = $6
		WHERE id = $1 AND workspace_id = $2 AND status <> ALL($7)`

	result, err := tx.ExecContext(ctx, query,
		broadcast.ID,
		broadcast.WorkspaceID,
		string(broadcast.Status),
		broadcast.PausedAt,
		broadcast.PauseReason,
		broadcast.UpdatedAt,
		pq.Array(unless),
	)
	if err != nil {
		return false, fmt.Errorf("failed to update broadcast status: %w", err)
	}
	rowsAffected, err := result.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("failed to get rows affected: %w", err)
	}
	if rowsAffected == 0 {
		return false, nil
	}

	if err := tx.Commit(); err != nil {
		return false, fmt.Errorf("failed to commit transaction: %w", err)
	}
	return true, nil
}

// ListBroadcastsTx retrieves a list of broadcasts within a transaction
func (r *broadcastRepository) ListBroadcastsTx(ctx context.Context, tx *sql.Tx, params domain.ListBroadcastsParams) (*domain.BroadcastListResponse, error) {
	// Build the WHERE clause dynamically from the provided filters so status
	// and name search can be combined in any arrangement.
	conditions := []string{"workspace_id = $1"}
	args := []interface{}{params.WorkspaceID}
	argIdx := 2

	// Status filter: prefer the multi-status list, falling back to the single
	// Status field for backward compatibility.
	if len(params.Statuses) > 0 {
		placeholders := make([]string, len(params.Statuses))
		for i, status := range params.Statuses {
			placeholders[i] = fmt.Sprintf("$%d", argIdx)
			args = append(args, status)
			argIdx++
		}
		conditions = append(conditions, fmt.Sprintf("status IN (%s)", strings.Join(placeholders, ", ")))
	} else if params.Status != "" {
		conditions = append(conditions, fmt.Sprintf("status = $%d", argIdx))
		args = append(args, params.Status)
		argIdx++
	}

	// Search filter: case-insensitive substring match on the broadcast name and
	// on the subjects of the templates its variations send (the latest version
	// of each, the one a send renders). Every predicate is a bound parameter;
	// the LIKE metacharacters in it are escaped so a name containing % or _
	// matches itself.
	if params.Search != "" {
		conditions = append(conditions, fmt.Sprintf(`(name ILIKE $%d OR EXISTS (
				SELECT 1
				FROM jsonb_array_elements(%s) AS v
				JOIN LATERAL (
					SELECT templates.email ->> 'subject' AS subject
					FROM templates
					WHERE templates.id = v ->> 'template_id'
					ORDER BY templates.version DESC
					LIMIT 1
				) AS t ON TRUE
				WHERE t.subject ILIKE $%d
			))`, argIdx, broadcastVariationsJSON, argIdx))
		args = append(args, "%"+escapeLikePattern(params.Search)+"%")
		argIdx++
	}

	// Category filter: exact match, with the sentinel value selecting the
	// broadcasts with no category at all (stored as NULL, hence IS NULL).
	if params.Category != "" {
		if params.Category == domain.NoCategory {
			conditions = append(conditions, "category IS NULL")
		} else {
			conditions = append(conditions, fmt.Sprintf("category = $%d", argIdx))
			args = append(args, params.Category)
			argIdx++
		}
	}

	// Tags filter: && is array overlap, so a broadcast carrying ANY of the
	// filter's tags matches.
	// The stored tags are trimmed and lowercase and the overlap compares exactly, so
	// the filter is brought to that form whoever built the parameters.
	if tags := domain.NormalizeTags(params.Tags); len(tags) > 0 {
		conditions = append(conditions, fmt.Sprintf("tags && $%d", argIdx))
		args = append(args, tagsValue(tags))
		argIdx++
	}

	// Sender filter: the sender a variation effectively sends from — its own
	// override, else the sender of its template's latest version — matching what
	// the console's From line shows for the variation. A variation with a sender
	// pool sends from the pool's senders, any of which matches, and its override,
	// which the pool replaces, does not.
	if params.Sender != "" {
		conditions = append(conditions, fmt.Sprintf(`EXISTS (
				SELECT 1
				FROM jsonb_array_elements(%s) AS v
				LEFT JOIN LATERAL (
					SELECT templates.email ->> 'sender_id' AS sender_id
					FROM templates
					WHERE templates.id = v ->> 'template_id'
					ORDER BY templates.version DESC
					LIMIT 1
				) AS t ON TRUE
				WHERE CASE
					WHEN jsonb_typeof(v -> 'sender_pool' -> 'senders') = 'array'
					THEN EXISTS (
						SELECT 1
						FROM jsonb_array_elements(v -> 'sender_pool' -> 'senders') AS pool_sender
						WHERE pool_sender ->> 'sender_id' = $%d
					)
					ELSE COALESCE(NULLIF(v ->> 'sender_id', ''), t.sender_id) = $%d
				END
			)`, broadcastVariationsJSON, argIdx, argIdx))
		args = append(args, params.Sender)
		argIdx++
	}

	whereClause := strings.Join(conditions, " AND ")

	// First count total records that match the criteria
	countQuery := "SELECT COUNT(*) FROM broadcasts WHERE " + whereClause

	var totalCount int
	err := tx.QueryRowContext(ctx, countQuery, args...).Scan(&totalCount)
	if err != nil {
		return nil, fmt.Errorf("failed to count broadcasts: %w", err)
	}

	// Then query paginated data using the same filters plus pagination.
	dataQuery := fmt.Sprintf(
		"SELECT %s FROM broadcasts WHERE %s ORDER BY created_at DESC LIMIT $%d OFFSET $%d",
		broadcastListColumns, whereClause, argIdx, argIdx+1,
	)
	dataArgs := append(append([]interface{}{}, args...), params.Limit, params.Offset)

	rows, err := tx.QueryContext(ctx, dataQuery, dataArgs...)
	if err != nil {
		return nil, fmt.Errorf("failed to list broadcasts: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var broadcasts []*domain.Broadcast
	for rows.Next() {
		broadcast, err := scanBroadcast(rows)
		if err != nil {
			return nil, fmt.Errorf("failed to scan broadcast: %w", err)
		}
		broadcasts = append(broadcasts, broadcast)
	}

	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("error iterating broadcast rows: %w", err)
	}

	// The category and tags dropdowns show every category and tag of the
	// workspace, not just this page's rows, so both aggregates run unfiltered —
	// the same rule automations.list follows.
	categories, err := listBroadcastCategories(ctx, tx, params.WorkspaceID)
	if err != nil {
		return nil, err
	}
	tagCounts, err := listBroadcastTags(ctx, tx, params.WorkspaceID)
	if err != nil {
		return nil, err
	}

	return &domain.BroadcastListResponse{
		Broadcasts: broadcasts,
		TotalCount: totalCount,
		Categories: categories,
		Tags:       tagCounts,
	}, nil
}

// listBroadcastCategories answers the distinct categories of the workspace's
// broadcasts with their counts. A NULL category is reported as "".
func listBroadcastCategories(ctx context.Context, tx *sql.Tx, workspaceID string) ([]domain.BroadcastCategoryCount, error) {
	rows, err := tx.QueryContext(ctx, `
		SELECT COALESCE(category, ''), COUNT(*)
		FROM broadcasts
		WHERE workspace_id = $1
		GROUP BY COALESCE(category, '')
		ORDER BY COUNT(*) DESC, COALESCE(category, '') ASC
	`, workspaceID)
	if err != nil {
		return nil, fmt.Errorf("failed to list broadcast categories: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var categories []domain.BroadcastCategoryCount
	for rows.Next() {
		var entry domain.BroadcastCategoryCount
		if err := rows.Scan(&entry.Category, &entry.Count); err != nil {
			return nil, fmt.Errorf("failed to scan broadcast category row: %w", err)
		}
		categories = append(categories, entry)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("error iterating broadcast category rows: %w", err)
	}
	return categories, nil
}

// listBroadcastTags answers the distinct tags of the workspace's broadcasts
// with their counts. The unnest of the tags array spreads one row per carried
// tag; the tags are deduplicated on save, so each counts once.
func listBroadcastTags(ctx context.Context, tx *sql.Tx, workspaceID string) ([]domain.BroadcastTagCount, error) {
	rows, err := tx.QueryContext(ctx, `
		SELECT tag, COUNT(*)
		FROM broadcasts
		JOIN unnest(broadcasts.tags) AS tag ON true
		WHERE workspace_id = $1
		GROUP BY tag
		ORDER BY COUNT(*) DESC, tag ASC
	`, workspaceID)
	if err != nil {
		return nil, fmt.Errorf("failed to list broadcast tags: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var tags []domain.BroadcastTagCount
	for rows.Next() {
		var entry domain.BroadcastTagCount
		if err := rows.Scan(&entry.Tag, &entry.Count); err != nil {
			return nil, fmt.Errorf("failed to scan broadcast tag row: %w", err)
		}
		tags = append(tags, entry)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("error iterating broadcast tag rows: %w", err)
	}
	return tags, nil
}

// ListBroadcasts retrieves a list of broadcasts
func (r *broadcastRepository) ListBroadcasts(ctx context.Context, params domain.ListBroadcastsParams) (*domain.BroadcastListResponse, error) {
	// Get the workspace database connection
	workspaceDB, err := r.workspaceRepo.GetConnection(ctx, params.WorkspaceID)
	if err != nil {
		return nil, fmt.Errorf("failed to get workspace connection: %w", err)
	}

	// Begin a transaction
	tx, err := workspaceDB.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to begin transaction: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	// Use the transaction-aware method
	result, err := r.ListBroadcastsTx(ctx, tx, params)
	if err != nil {
		return nil, err
	}

	// Commit the transaction
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("failed to commit transaction: %w", err)
	}

	return result, nil
}

// DeleteBroadcast deletes a broadcast from the database
func (r *broadcastRepository) DeleteBroadcast(ctx context.Context, workspaceID, id string) error {
	return r.WithTransaction(ctx, workspaceID, func(tx *sql.Tx) error {
		return r.DeleteBroadcastTx(ctx, tx, workspaceID, id)
	})
}

// DeleteBroadcastTx deletes a broadcast from the database within a transaction
func (r *broadcastRepository) DeleteBroadcastTx(ctx context.Context, tx *sql.Tx, workspaceID, id string) error {
	// Say who writes, for the record of changes.
	if err := database.SetChangeWho(ctx, tx, workspaceID, domain.ChangePartBroadcast); err != nil {
		return err
	}

	query := `
		DELETE FROM broadcasts
		WHERE id = $1 AND workspace_id = $2
	`

	result, err := tx.ExecContext(ctx, query, id, workspaceID)
	if err != nil {
		return fmt.Errorf("failed to delete broadcast: %w", err)
	}

	rowsAffected, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("failed to get rows affected: %w", err)
	}

	if rowsAffected == 0 {
		return &domain.ErrBroadcastNotFound{ID: id}
	}

	return nil
}

// scanBroadcast scans a row into a Broadcast struct
func scanBroadcast(scanner interface {
	Scan(dest ...interface{}) error
}) (*domain.Broadcast, error) {
	broadcast := &domain.Broadcast{}
	var winningTemplate sql.NullString
	var pauseReason sql.NullString
	var category sql.NullString
	var tags pq.StringArray
	var dataFeed domain.DataFeedSettings
	var trackingMode sql.NullString

	err := scanner.Scan(
		&broadcast.ID,
		&broadcast.WorkspaceID,
		&broadcast.Name,
		&broadcast.Status,
		&category,
		&tags,
		&broadcast.Audience,
		&broadcast.Schedule,
		&broadcast.TestSettings,
		&broadcast.UTMParameters,
		&broadcast.Metadata,
		&winningTemplate,
		&broadcast.TestSentAt,
		&broadcast.WinnerSentAt,
		&broadcast.EnqueuedCount,
		&broadcast.CreatedAt,
		&broadcast.UpdatedAt,
		&broadcast.StartedAt,
		&broadcast.CompletedAt,
		&broadcast.CancelledAt,
		&broadcast.PausedAt,
		&pauseReason,
		&dataFeed,
		&trackingMode,
	)

	if err != nil {
		return nil, err
	}

	// Convert sql.NullString to *string
	if winningTemplate.Valid {
		broadcast.WinningTemplate = &winningTemplate.String
	}
	if pauseReason.Valid {
		broadcast.PauseReason = &pauseReason.String
	}
	broadcast.Category = category.String
	broadcast.Tags = tags
	broadcast.TrackingMode = trackingMode.String

	// Set DataFeed pointer if it has any data
	if dataFeed.GlobalFeed != nil || dataFeed.RecipientFeed != nil || len(dataFeed.GlobalFeedData) > 0 || dataFeed.GlobalFeedFetchedAt != nil {
		broadcast.DataFeed = &dataFeed
	}

	return broadcast, nil
}
