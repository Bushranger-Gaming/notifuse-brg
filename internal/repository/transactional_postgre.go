package repository

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/lib/pq"
)

// TransactionalNotificationRepository implements domain.TransactionalNotificationRepository
type TransactionalNotificationRepository struct {
	workspaceRepo domain.WorkspaceRepository
}

// NewTransactionalNotificationRepository creates a new instance of the repository
func NewTransactionalNotificationRepository(workspaceRepo domain.WorkspaceRepository) *TransactionalNotificationRepository {
	return &TransactionalNotificationRepository{
		workspaceRepo: workspaceRepo,
	}
}

// Create adds a new transactional notification
func (r *TransactionalNotificationRepository) Create(ctx context.Context, workspaceID string, notification *domain.TransactionalNotification) error {
	// Get workspace database connection
	db, err := r.workspaceRepo.GetConnection(ctx, workspaceID)
	if err != nil {
		return fmt.Errorf("failed to get workspace db: %w", err)
	}

	// Set creation timestamps
	now := time.Now().UTC()
	notification.CreatedAt = now
	notification.UpdatedAt = now

	query := `
		INSERT INTO transactional_notifications (
			id, name, description, channels, tracking_settings, metadata, integration_id, tags, created_at, updated_at
		) VALUES (
			$1, $2, $3, $4, $5, $6, $7, $8, $9, $10
		)
	`

	_, err = db.ExecContext(
		ctx,
		query,
		notification.ID,
		notification.Name,
		notification.Description,
		notification.Channels,
		notification.TrackingSettings,
		notification.Metadata,
		notification.IntegrationID,
		tagsValue(notification.Tags),
		notification.CreatedAt,
		notification.UpdatedAt,
	)

	if err != nil {
		return fmt.Errorf("failed to create transactional notification: %w", err)
	}

	return nil
}

// Update updates an existing transactional notification
func (r *TransactionalNotificationRepository) Update(ctx context.Context, workspaceID string, notification *domain.TransactionalNotification) error {
	// Get workspace database connection
	db, err := r.workspaceRepo.GetConnection(ctx, workspaceID)
	if err != nil {
		return fmt.Errorf("failed to get workspace db: %w", err)
	}

	// Update the timestamp
	notification.UpdatedAt = time.Now().UTC()

	query := `
		UPDATE transactional_notifications
		SET name = $1,
			description = $2,
			channels = $3,
			tracking_settings = $4,
			metadata = $5,
			integration_id = $6,
			tags = $7,
			updated_at = $8
		WHERE id = $9 AND deleted_at IS NULL
	`

	result, err := db.ExecContext(
		ctx,
		query,
		notification.Name,
		notification.Description,
		notification.Channels,
		notification.TrackingSettings,
		notification.Metadata,
		notification.IntegrationID,
		tagsValue(notification.Tags),
		notification.UpdatedAt,
		notification.ID,
	)

	if err != nil {
		return fmt.Errorf("failed to update transactional notification: %w", err)
	}

	rowsAffected, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("failed to get rows affected: %w", err)
	}

	if rowsAffected == 0 {
		return fmt.Errorf("transactional notification not found: %s", notification.ID)
	}

	return nil
}

// Get retrieves a transactional notification by ID
func (r *TransactionalNotificationRepository) Get(ctx context.Context, workspaceID, id string) (*domain.TransactionalNotification, error) {
	// Get workspace database connection
	db, err := r.workspaceRepo.GetConnection(ctx, workspaceID)
	if err != nil {
		return nil, fmt.Errorf("failed to get workspace db: %w", err)
	}

	query := `
		SELECT id, name, description, channels, tracking_settings, metadata, integration_id, tags, created_at, updated_at, deleted_at
		FROM transactional_notifications
		WHERE id = $1 AND deleted_at IS NULL
	`

	var notification domain.TransactionalNotification
	// The tags column arrives as a PostgreSQL array literal; pq.StringArray is
	// what scans it into the plain []string field.
	var tags pq.StringArray
	err = db.QueryRowContext(ctx, query, id).Scan(
		&notification.ID,
		&notification.Name,
		&notification.Description,
		&notification.Channels,
		&notification.TrackingSettings,
		&notification.Metadata,
		&notification.IntegrationID,
		&tags,
		&notification.CreatedAt,
		&notification.UpdatedAt,
		&notification.DeletedAt,
	)

	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, fmt.Errorf("transactional notification not found: %s", id)
		}
		return nil, fmt.Errorf("failed to get transactional notification: %w", err)
	}
	notification.Tags = tags

	return &notification, nil
}

// List retrieves all transactional notifications with optional filtering
func (r *TransactionalNotificationRepository) List(ctx context.Context, workspaceID string, filter map[string]interface{}, limit, offset int) ([]*domain.TransactionalNotification, int, error) {
	// Get workspace database connection
	db, err := r.workspaceRepo.GetConnection(ctx, workspaceID)
	if err != nil {
		return nil, 0, fmt.Errorf("failed to get workspace db: %w", err)
	}

	// Build the query based on filters
	whereClause := "WHERE deleted_at IS NULL"
	args := []interface{}{}
	argIndex := 1

	// Search by name if provided
	if search, ok := filter["search"]; ok {
		whereClause += fmt.Sprintf(" AND (name ILIKE $%d OR id ILIKE $%d)", argIndex, argIndex)
		searchPattern := "%" + escapeLikePattern(search.(string)) + "%"
		args = append(args, searchPattern)
		argIndex++
	}

	// Tags filter: && is array overlap, so a notification carrying ANY of the
	// filter's tags matches.
	// The stored tags are trimmed and lowercase and the overlap compares exactly, so
	// the filter is brought to that form whoever built the parameters.
	if tags, ok := filter["tags"].([]string); ok {
		if tags = domain.NormalizeTags(tags); len(tags) > 0 {
			whereClause += fmt.Sprintf(" AND tags && $%d", argIndex)
			args = append(args, tagsValue(tags))
			argIndex++
		}
	}

	// Count total matching records
	countQuery := "SELECT COUNT(*) FROM transactional_notifications " + whereClause
	var total int
	err = db.QueryRowContext(ctx, countQuery, args...).Scan(&total)
	if err != nil {
		return nil, 0, fmt.Errorf("failed to count transactional notifications: %w", err)
	}

	// Apply limit and offset
	limitClause := ""
	if limit > 0 {
		limitClause = fmt.Sprintf(" LIMIT %d OFFSET %d", limit, offset)
	}

	// Get the actual records
	query := `
		SELECT id, name, description, channels, tracking_settings, metadata, integration_id, tags, created_at, updated_at, deleted_at
		FROM transactional_notifications
		` + whereClause + `
		ORDER BY created_at DESC
		` + limitClause

	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, 0, fmt.Errorf("failed to list transactional notifications: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var notifications []*domain.TransactionalNotification
	for rows.Next() {
		var notification domain.TransactionalNotification
		// The tags column arrives as a PostgreSQL array literal; pq.StringArray is
		// what scans it into the plain []string field.
		var tags pq.StringArray
		err := rows.Scan(
			&notification.ID,
			&notification.Name,
			&notification.Description,
			&notification.Channels,
			&notification.TrackingSettings,
			&notification.Metadata,
			&notification.IntegrationID,
			&tags,
			&notification.CreatedAt,
			&notification.UpdatedAt,
			&notification.DeletedAt,
		)
		if err != nil {
			return nil, 0, fmt.Errorf("failed to scan transactional notification: %w", err)
		}
		notification.Tags = tags
		notifications = append(notifications, &notification)
	}

	if err = rows.Err(); err != nil {
		return nil, 0, fmt.Errorf("error iterating transactional notification rows: %w", err)
	}

	return notifications, total, nil
}

// Delete soft-deletes a transactional notification
func (r *TransactionalNotificationRepository) Delete(ctx context.Context, workspaceID, id string) error {
	// Get workspace database connection
	db, err := r.workspaceRepo.GetConnection(ctx, workspaceID)
	if err != nil {
		return fmt.Errorf("failed to get workspace db: %w", err)
	}

	now := time.Now().UTC()
	query := `
		UPDATE transactional_notifications
		SET deleted_at = $1, updated_at = $1
		WHERE id = $2 AND deleted_at IS NULL
	`

	result, err := db.ExecContext(ctx, query, now, id)
	if err != nil {
		return fmt.Errorf("failed to delete transactional notification: %w", err)
	}

	rowsAffected, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("failed to get rows affected: %w", err)
	}

	if rowsAffected == 0 {
		return fmt.Errorf("transactional notification not found: %s", id)
	}

	return nil
}
