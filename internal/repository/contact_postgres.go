package repository

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"encoding/base64"

	sq "github.com/Masterminds/squirrel"
	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/lib/pq"
)

type contactRepository struct {
	workspaceRepo domain.WorkspaceRepository
}

// contactColumns defines the explicit column list for contacts table.
// IMPORTANT: This order MUST match the ScanContact function in domain/contact.go.
// Using explicit columns instead of SELECT * ensures consistent ordering
// regardless of how columns were added to the table (CREATE TABLE vs ALTER TABLE).
var contactColumns = buildContactColumns()

// buildContactColumns lays out the fixed columns, then the custom field
// families from the domain list, so the two cannot drift apart.
func buildContactColumns() []string {
	columns := []string{
		"email", "external_id", "timezone", "language",
		"first_name", "last_name", "full_name", "phone", "address_line_1", "address_line_2",
		"country", "postcode", "state", "job_title",
	}
	columns = append(columns, domain.CustomFieldColumnNames()...)
	return append(columns,
		"created_at", "updated_at", "db_created_at", "db_updated_at",
		"tracking_opens_consent", "tracking_clicks_consent", "tracking_consent_updated_at", "tracking_consent_source",
	)
}

// contactColumnsWithPrefix returns contact columns prefixed with a table alias
func contactColumnsWithPrefix(prefix string) []string {
	cols := make([]string, len(contactColumns))
	for i, col := range contactColumns {
		cols[i] = prefix + "." + col
	}
	return cols
}

// contactCheckColumns are the address check result columns of a contact. They are written only
// by saveEmailChecks, in the transaction of the checked upserts and never by the contact's own
// insert or update, so they are not in contactColumns (which the insert and update statements share) and only the two reads the API answers with carry them:
// the single contact (fetchContact) and the contact list (GetContacts), which is what the
// contact drawer reads.
var contactCheckColumns = []string{"email_check_status", "email_check_reason", "email_check_source", "email_check_at"}

// contactReadColumnsWithPrefix is contactColumnsWithPrefix followed by the check columns, in the
// order scanContactWithEmailCheck reads them.
func contactReadColumnsWithPrefix(prefix string) []string {
	cols := contactColumnsWithPrefix(prefix)
	for _, col := range contactCheckColumns {
		cols = append(cols, prefix+"."+col)
	}
	return cols
}

// scanContactWithEmailCheck scans a row of contactReadColumnsWithPrefix: the contact, then its
// address check result.
func scanContactWithEmailCheck(scanner interface {
	Scan(dest ...interface{}) error
}) (*domain.Contact, error) {
	var status, reason, source sql.NullString
	var at sql.NullTime
	contact, err := domain.ScanContact(trailingColumnScanner{
		scanner: scanner,
		extra:   []interface{}{&status, &reason, &source, &at},
	})
	if err != nil {
		return nil, err
	}
	contact.EmailCheckStatus = status.String
	contact.EmailCheckReason = reason.String
	contact.EmailCheckSource = source.String
	if at.Valid {
		checkedAt := at.Time
		contact.EmailCheckAt = &checkedAt
	}
	return contact, nil
}

// contactInsertColumnList is every column an INSERT names, in the order
// contactInsertArgs produces its values. db_created_at and db_updated_at are
// absent on purpose: the schema defaults them.
var contactInsertColumnList = func() []string {
	cols := make([]string, 0, len(contactColumns))
	for _, col := range contactColumns {
		if col == "db_created_at" || col == "db_updated_at" {
			continue
		}
		cols = append(cols, col)
	}
	return cols
}()

// contactInsertColumns is the comma-joined form of contactInsertColumnList, for
// the raw-SQL INSERTs.
var contactInsertColumns = strings.Join(contactInsertColumnList, ", ")

// contactInsertFieldCount is how many placeholders one contact occupies.
var contactInsertFieldCount = len(contactInsertColumnList)

// contactInsertArgs flattens a contact into contactInsertColumnList order,
// defaulting the application-level timestamps to now when the caller left them
// zero.
//
// Shared by BulkUpsertContacts, CreateContactIfAbsent and UpsertContact's
// INSERT branch, so a column added to contactColumns reaches all three at once.
func contactInsertArgs(contact *domain.Contact, now time.Time) ([]interface{}, error) {
	createdAt := now
	if !contact.CreatedAt.IsZero() {
		createdAt = contact.CreatedAt.UTC()
	}
	updatedAt := now
	if !contact.UpdatedAt.IsZero() {
		updatedAt = contact.UpdatedAt.UTC()
	}
	opensConsent, clicksConsent, consentUpdatedAt, consentSource := trackingConsentInsertValues(contact, now)

	args := []interface{}{
		contact.Email,
		contactToNullString(contact.ExternalID),
		contactToNullString(contact.Timezone),
		contactToNullString(contact.Language),
		contactToNullString(contact.FirstName),
		contactToNullString(contact.LastName),
		contactToNullString(contact.FullName),
		contactToNullString(contact.Phone),
		contactToNullString(contact.AddressLine1),
		contactToNullString(contact.AddressLine2),
		contactToNullString(contact.Country),
		contactToNullString(contact.Postcode),
		contactToNullString(contact.State),
		contactToNullString(contact.JobTitle),
	}
	for _, slot := range contact.CustomStringSlots() {
		args = append(args, contactToNullString(*slot))
	}
	for _, slot := range contact.CustomNumberSlots() {
		args = append(args, contactToNullFloat64(*slot))
	}
	for _, slot := range contact.CustomDatetimeSlots() {
		args = append(args, contactToNullTime(*slot))
	}
	for i, slot := range contact.CustomJSONSlots() {
		value, err := contactToNullJSONStrict(*slot)
		if err != nil {
			return nil, fmt.Errorf("failed to marshal custom_json_%d: %w", i+1, err)
		}
		args = append(args, value)
	}
	return append(args,
		createdAt,
		updatedAt,
		opensConsent,
		clicksConsent,
		consentUpdatedAt,
		consentSource,
	), nil
}

// contactUpdateMap pairs every column UpsertContact's UPDATE writes with the
// merged contact's value: the same flattening contactInsertArgs does for an
// INSERT, minus the key (which never changes), created_at (a stored date the
// update keeps) and updated_at (stamped by the caller). The consent columns
// are read straight off the merged contact rather than through the insert
// helper, whose fallback would date a consent that was never touched.
func contactUpdateMap(c *domain.Contact) (map[string]interface{}, error) {
	values, err := contactInsertArgs(c, time.Time{})
	if err != nil {
		return nil, err
	}
	updateMap := make(map[string]interface{}, len(contactInsertColumnList))
	for i, column := range contactInsertColumnList {
		switch column {
		case "email", "created_at", "updated_at":
			continue
		}
		updateMap[column] = values[i]
	}
	updateMap["tracking_opens_consent"] = contactToNullString(c.TrackingOpensConsent)
	updateMap["tracking_clicks_consent"] = contactToNullString(c.TrackingClicksConsent)
	updateMap["tracking_consent_updated_at"] = contactToNullTime(c.TrackingConsentUpdatedAt)
	updateMap["tracking_consent_source"] = contactToNullString(c.TrackingConsentSource)
	return updateMap, nil
}

// trackingConsentInsertValues returns the four consent columns of a new
// contact. A recorded consent gets a date (the one provided, or now) and its
// source; with no consent recorded, date and source stay NULL. The test is on
// the SQL value: an explicit JSON null arrives as a non-nil pointer.
func trackingConsentInsertValues(contact *domain.Contact, now time.Time) (opens, clicks sql.NullString, updatedAt sql.NullTime, source sql.NullString) {
	opens = contactToNullString(contact.TrackingOpensConsent)
	clicks = contactToNullString(contact.TrackingClicksConsent)
	if !opens.Valid && !clicks.Valid {
		return opens, clicks, sql.NullTime{}, sql.NullString{}
	}
	updatedAt = contactToNullTime(contact.TrackingConsentUpdatedAt)
	if !updatedAt.Valid {
		updatedAt = sql.NullTime{Time: now, Valid: true}
	}
	return opens, clicks, updatedAt, contactToNullString(contact.TrackingConsentSource)
}

// settleTrackingConsentUpdate fixes the date and source of a contact that
// merged an update. before holds the consents as stored. A write that leaves
// both consents as they were keeps the stored date and source, so resending a
// value rewrites nothing. A write that changes one records when (the date
// provided, or now) and where from (the source provided, or nothing: the
// stored source described another change).
func settleTrackingConsentUpdate(merged, before, update *domain.Contact, now time.Time) {
	if !domain.TrackingConsentChanged(before, merged) {
		merged.TrackingConsentUpdatedAt = before.TrackingConsentUpdatedAt
		merged.TrackingConsentSource = before.TrackingConsentSource
		return
	}
	merged.TrackingConsentUpdatedAt = &domain.NullableTime{Time: now}
	if at := contactToNullTime(update.TrackingConsentUpdatedAt); at.Valid {
		merged.TrackingConsentUpdatedAt = &domain.NullableTime{Time: at.Time}
	}
	merged.TrackingConsentSource = update.TrackingConsentSource
}

// NewContactRepository creates a new PostgreSQL contact repository
func NewContactRepository(workspaceRepo domain.WorkspaceRepository) domain.ContactRepository {
	return &contactRepository{
		workspaceRepo: workspaceRepo,
	}
}

func (r *contactRepository) GetContactByEmail(ctx context.Context, workspaceID, email string) (*domain.Contact, error) {
	filter := sq.Eq{"c.email": email}
	return r.fetchContact(ctx, workspaceID, filter)
}

func (r *contactRepository) GetContactByExternalID(ctx context.Context, workspaceID string, externalID string) (*domain.Contact, error) {
	filter := sq.Eq{"c.external_id": externalID}
	return r.fetchContact(ctx, workspaceID, filter)
}

// fetchContact is a private helper method to fetch a single contact by a given filter
func (r *contactRepository) fetchContact(ctx context.Context, workspaceID string, filter sq.Sqlizer) (*domain.Contact, error) {
	db, err := r.workspaceRepo.GetConnection(ctx, workspaceID)
	if err != nil {
		return nil, fmt.Errorf("failed to get workspace connection: %w", err)
	}

	psql := sq.StatementBuilder.PlaceholderFormat(sq.Dollar)
	query, args, err := psql.Select(contactReadColumnsWithPrefix("c")...).
		From("contacts c").
		Where(filter).
		ToSql()
	if err != nil {
		return nil, fmt.Errorf("failed to build query: %w", err)
	}

	row := db.QueryRowContext(ctx, query, args...)

	contact, err := scanContactWithEmailCheck(row)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, domain.ErrContactNotFound
		}
		return nil, fmt.Errorf("failed to get contact: %w", err)
	}

	// Fetch contact lists for this contact
	listsQuery, listsArgs, err := psql.Select("cl.list_id", "cl.status", "cl.created_at", "cl.updated_at", "cl.deleted_at", "l.name as list_name").
		From("contact_lists cl").
		Join("lists l ON cl.list_id = l.id").
		Where(sq.Eq{"cl.email": contact.Email}).
		Where(sq.Eq{"l.deleted_at": nil}).
		// A contact removed from a list is no longer a member of it.
		Where(sq.Eq{"cl.deleted_at": nil}).
		ToSql()
	if err != nil {
		return nil, fmt.Errorf("failed to build contact lists query: %w", err)
	}

	rows, err := db.QueryContext(ctx, listsQuery, listsArgs...)
	if err != nil {
		return nil, fmt.Errorf("failed to fetch contact lists: %w", err)
	}
	defer func() { _ = rows.Close() }()

	contact.ContactLists = []*domain.ContactList{}
	for rows.Next() {
		var contactList domain.ContactList
		var deletedAt *time.Time
		var listName string
		err := rows.Scan(
			&contactList.ListID,
			&contactList.Status,
			&contactList.CreatedAt,
			&contactList.UpdatedAt,
			&deletedAt,
			&listName,
		)
		if err != nil {
			return nil, fmt.Errorf("failed to scan contact list: %w", err)
		}
		contactList.Email = contact.Email
		contactList.DeletedAt = deletedAt
		contactList.ListName = listName
		contact.ContactLists = append(contact.ContactLists, &contactList)
	}

	if err = rows.Err(); err != nil {
		return nil, fmt.Errorf("error iterating contact lists: %w", err)
	}

	// Fetch contact segments for this contact
	segmentsQuery, segmentsArgs, err := psql.Select("cs.segment_id", "cs.version", "cs.matched_at", "cs.computed_at", "s.name as segment_name", "s.color as segment_color").
		From("contact_segments cs").
		Join("segments s ON cs.segment_id = s.id").
		Where(sq.Eq{"cs.email": contact.Email}).
		ToSql()
	if err != nil {
		return nil, fmt.Errorf("failed to build contact segments query: %w", err)
	}

	segmentRows, err := db.QueryContext(ctx, segmentsQuery, segmentsArgs...)
	if err != nil {
		return nil, fmt.Errorf("failed to fetch contact segments: %w", err)
	}
	defer func() {
		_ = segmentRows.Close()
	}()

	contact.ContactSegments = []*domain.ContactSegment{}
	for segmentRows.Next() {
		var contactSegment domain.ContactSegment
		var segmentName, segmentColor string
		err := segmentRows.Scan(
			&contactSegment.SegmentID,
			&contactSegment.Version,
			&contactSegment.MatchedAt,
			&contactSegment.ComputedAt,
			&segmentName,
			&segmentColor,
		)
		if err != nil {
			return nil, fmt.Errorf("failed to scan contact segment: %w", err)
		}
		contactSegment.Email = contact.Email
		contact.ContactSegments = append(contact.ContactSegments, &contactSegment)
	}

	if err = segmentRows.Err(); err != nil {
		return nil, fmt.Errorf("error iterating contact segments: %w", err)
	}

	return contact, nil
}

func (r *contactRepository) GetContacts(ctx context.Context, req *domain.GetContactsRequest) (*domain.GetContactsResponse, error) {
	db, err := r.workspaceRepo.GetConnection(ctx, req.WorkspaceID)
	if err != nil {
		return nil, fmt.Errorf("failed to get workspace connection: %w", err)
	}

	psql := sq.StatementBuilder.PlaceholderFormat(sq.Dollar)
	sb := psql.Select(contactReadColumnsWithPrefix("c")...).From("contacts c")

	// Add filters using squirrel
	if req.Email != "" {
		sb = sb.Where(sq.ILike{"c.email": "%" + req.Email + "%"})
	}
	if req.ExternalID != "" {
		sb = sb.Where(sq.ILike{"c.external_id": "%" + req.ExternalID + "%"})
	}
	if req.FirstName != "" {
		sb = sb.Where(sq.ILike{"c.first_name": "%" + req.FirstName + "%"})
	}
	if req.LastName != "" {
		sb = sb.Where(sq.ILike{"c.last_name": "%" + req.LastName + "%"})
	}
	if req.FullName != "" {
		sb = sb.Where(sq.ILike{"c.full_name": "%" + req.FullName + "%"})
	}
	if req.Phone != "" {
		sb = sb.Where(sq.ILike{"c.phone": "%" + req.Phone + "%"})
	}
	if req.Country != "" {
		sb = sb.Where(sq.ILike{"c.country": "%" + req.Country + "%"})
	}
	if req.Language != "" {
		sb = sb.Where(sq.ILike{"c.language": "%" + req.Language + "%"})
	}

	sb = withTrackingConsentFilter(sb, "c.tracking_opens_consent", req.TrackingOpensConsent)
	sb = withTrackingConsentFilter(sb, "c.tracking_clicks_consent", req.TrackingClicksConsent)

	// Use EXISTS subquery for list_id and contact_list_status filters instead of JOIN
	if req.ListID != "" || req.ContactListStatus != "" {
		// Build the EXISTS clause manually with ? placeholders
		// Squirrel will convert these to the correct $N placeholders
		var existsClause string
		var args []interface{}

		if req.ListID != "" && req.ContactListStatus != "" {
			// Both list_id and status
			existsClause = "EXISTS (SELECT 1 FROM contact_lists cl WHERE cl.email = c.email AND cl.deleted_at IS NULL AND cl.list_id = ? AND cl.status = ?)"
			args = []interface{}{req.ListID, req.ContactListStatus}
		} else if req.ListID != "" {
			// Just list_id
			existsClause = "EXISTS (SELECT 1 FROM contact_lists cl WHERE cl.email = c.email AND cl.deleted_at IS NULL AND cl.list_id = ?)"
			args = []interface{}{req.ListID}
		} else if req.ContactListStatus != "" {
			// Just status
			existsClause = "EXISTS (SELECT 1 FROM contact_lists cl WHERE cl.email = c.email AND cl.deleted_at IS NULL AND cl.status = ?)"
			args = []interface{}{req.ContactListStatus}
		}

		sb = sb.Where(sq.Expr(existsClause, args...))
	}

	// Use EXISTS subquery for segments filter
	if len(req.Segments) > 0 {
		// Build the placeholder string for the IN clause using ? placeholders
		// Squirrel will convert these to the correct $N placeholders
		placeholders := make([]string, len(req.Segments))
		for i := range placeholders {
			placeholders[i] = "?"
		}
		placeholdersStr := strings.Join(placeholders, ",")

		// Build the EXISTS clause with ? placeholders
		existsClause := fmt.Sprintf("EXISTS (SELECT 1 FROM contact_segments cs JOIN segments s ON cs.segment_id = s.id WHERE cs.email = c.email AND cs.segment_id IN (%s))", placeholdersStr)

		// Convert []string to []interface{} for sq.Expr
		args := make([]interface{}, len(req.Segments))
		for i, seg := range req.Segments {
			args[i] = seg
		}

		sb = sb.Where(sq.Expr(existsClause, args...))
	}

	if req.Cursor != "" {
		// Decode the base64 cursor
		decodedCursor, err := base64.StdEncoding.DecodeString(req.Cursor)
		if err != nil {
			return nil, fmt.Errorf("invalid cursor encoding: %w", err)
		}

		// Parse the compound cursor (timestamp~email)
		cursorStr := string(decodedCursor)
		cursorParts := strings.Split(cursorStr, "~")
		if len(cursorParts) != 2 {
			return nil, fmt.Errorf("invalid cursor format: expected timestamp~email")
		}

		cursorTime, err := time.Parse(time.RFC3339Nano, cursorParts[0])
		if err != nil {
			return nil, fmt.Errorf("invalid cursor timestamp format: %w", err)
		}

		cursorEmail := cursorParts[1]

		// Use a compound condition for pagination:
		// Either created_at is less than cursor time
		// OR created_at equals cursor time AND email is greater than cursor email (for lexicographical ordering)
		sb = sb.Where(
			sq.Or{
				sq.Lt{"c.created_at": cursorTime},
				sq.And{
					sq.Eq{"c.created_at": cursorTime},
					sq.Gt{"c.email": cursorEmail},
				},
			},
		)
	}

	// Add order by with a compound sort (created_at DESC, email ASC) to ensure deterministic ordering
	sb = sb.OrderBy("c.created_at DESC", "c.email ASC").Limit(uint64(req.Limit + 1)) // Get one extra

	// Build the final query
	query, args, err := sb.ToSql()
	if err != nil {
		return nil, fmt.Errorf("failed to build query: %w", err)
	}

	// Execute query
	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("failed to execute query: %w", err)
	}
	defer func() { _ = rows.Close() }()

	// Process results
	var contacts []*domain.Contact
	var nextCursor string

	for rows.Next() {
		contact, err := scanContactWithEmailCheck(rows)
		if err != nil {
			return nil, fmt.Errorf("failed to scan contact: %w", err)
		}
		contacts = append(contacts, contact)
	}

	if err = rows.Err(); err != nil {
		return nil, fmt.Errorf("error iterating over rows: %w", err)
	}

	// Handle pagination
	if len(contacts) > req.Limit {
		// Remove the extra contact we fetched
		lastContact := contacts[req.Limit-1]
		contacts = contacts[:req.Limit]

		// Create a compound cursor with timestamp and email using tilde as separator
		// Use RFC3339Nano to preserve nanosecond precision and avoid skipping contacts created within the same second
		cursorStr := fmt.Sprintf("%s~%s", lastContact.CreatedAt.Format(time.RFC3339Nano), lastContact.Email)

		// Base64 encode the cursor to make it URL-friendly
		nextCursor = base64.StdEncoding.EncodeToString([]byte(cursorStr))
	}

	// If WithContactLists is true, fetch contact lists in a separate query
	if req.WithContactLists && len(contacts) > 0 {
		// Build list of contact emails
		emails := make([]string, len(contacts))
		for i, contact := range contacts {
			emails[i] = contact.Email
		}

		// Query for ALL contact lists for these contacts, regardless of filter criteria
		listQueryBuilder := psql.Select("cl.email, cl.list_id, cl.status, cl.created_at, cl.updated_at, l.name as list_name").
			From("contact_lists cl").
			Join("lists l ON cl.list_id = l.id").
			Where(sq.Eq{"cl.email": emails}).   // squirrel handles IN clauses automatically
			Where(sq.Eq{"cl.deleted_at": nil}). // Filter out deleted contact_list entries
			Where(sq.Eq{"l.deleted_at": nil})   // Filter out deleted lists

		// We no longer apply the ListID and ContactListStatus filters here
		// This way, we show ALL lists for each contact, not just the ones that match the filter

		listQuery, listArgs, err := listQueryBuilder.ToSql()
		if err != nil {
			return nil, fmt.Errorf("failed to build contact list query: %w", err)
		}

		listRows, err := db.QueryContext(ctx, listQuery, listArgs...)
		if err != nil {
			return nil, fmt.Errorf("failed to query contact lists: %w", err)
		}
		defer func() {
			_ = listRows.Close()
		}()

		// Create a map of contacts by email for quick lookup
		contactMap := make(map[string]*domain.Contact)
		for _, contact := range contacts {
			contact.ContactLists = []*domain.ContactList{}
			contactMap[contact.Email] = contact
		}

		// Process contact list results
		for listRows.Next() {
			var email string
			var list domain.ContactList
			var listName string
			err := listRows.Scan(&email, &list.ListID, &list.Status, &list.CreatedAt, &list.UpdatedAt, &listName)
			if err != nil {
				return nil, fmt.Errorf("failed to scan contact list: %w", err)
			}

			list.ListName = listName
			if contact, ok := contactMap[email]; ok {
				contact.ContactLists = append(contact.ContactLists, &list)
			}
		}

		if err = listRows.Err(); err != nil {
			return nil, fmt.Errorf("error iterating over contact list rows: %w", err)
		}
	}

	// Fetch contact segments for all contacts (always included)
	if len(contacts) > 0 {
		// Build list of contact emails
		emails := make([]string, len(contacts))
		for i, contact := range contacts {
			emails[i] = contact.Email
		}

		// Query for ALL contact segments for these contacts
		segmentQueryBuilder := psql.Select("cs.email", "cs.segment_id", "cs.version", "cs.matched_at", "cs.computed_at", "s.name as segment_name", "s.color as segment_color").
			From("contact_segments cs").
			Join("segments s ON cs.segment_id = s.id").
			Where(sq.Eq{"cs.email": emails}) // squirrel handles IN clauses automatically

		segmentQuery, segmentArgs, err := segmentQueryBuilder.ToSql()
		if err != nil {
			return nil, fmt.Errorf("failed to build contact segment query: %w", err)
		}

		segmentRows, err := db.QueryContext(ctx, segmentQuery, segmentArgs...)
		if err != nil {
			return nil, fmt.Errorf("failed to query contact segments: %w", err)
		}
		defer func() {
			_ = segmentRows.Close()
		}()

		// Create/use the map of contacts by email for quick lookup
		contactMap := make(map[string]*domain.Contact)
		for _, contact := range contacts {
			contact.ContactSegments = []*domain.ContactSegment{}
			contactMap[contact.Email] = contact
		}

		// Process contact segment results
		for segmentRows.Next() {
			var email string
			var segment domain.ContactSegment
			var segmentName, segmentColor string
			err := segmentRows.Scan(&email, &segment.SegmentID, &segment.Version, &segment.MatchedAt, &segment.ComputedAt, &segmentName, &segmentColor)
			if err != nil {
				return nil, fmt.Errorf("failed to scan contact segment: %w", err)
			}

			segment.Email = email
			if contact, ok := contactMap[email]; ok {
				contact.ContactSegments = append(contact.ContactSegments, &segment)
			}
		}

		if err = segmentRows.Err(); err != nil {
			return nil, fmt.Errorf("error iterating over contact segment rows: %w", err)
		}
	}

	return &domain.GetContactsResponse{
		Contacts:   contacts,
		NextCursor: nextCursor,
	}, nil
}

func (r *contactRepository) DeleteContact(ctx context.Context, workspaceID string, email string) error {
	// Get the workspace database connection
	workspaceDB, err := r.workspaceRepo.GetConnection(ctx, workspaceID)
	if err != nil {
		return fmt.Errorf("failed to get workspace connection: %w", err)
	}

	psql := sq.StatementBuilder.PlaceholderFormat(sq.Dollar)
	query, args, err := psql.Delete("contacts").
		Where(sq.Eq{"email": email}).
		ToSql()
	if err != nil {
		return fmt.Errorf("failed to build delete query: %w", err)
	}

	result, err := workspaceDB.ExecContext(ctx, query, args...)
	if err != nil {
		return fmt.Errorf("failed to delete contact: %w", err)
	}

	rows, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("failed to get affected rows: %w", err)
	}

	if rows == 0 {
		return fmt.Errorf("contact not found")
	}

	return nil
}

func (r *contactRepository) UpsertContact(ctx context.Context, workspaceID string, contact *domain.Contact) (isNew bool, err error) {
	return r.upsertContact(ctx, workspaceID, contact, nil)
}

// UpsertContactChecked writes the contact and its address check result in one transaction.
func (r *contactRepository) UpsertContactChecked(ctx context.Context, workspaceID string, contact *domain.Contact, check domain.EmailCheckWrite) (isNew bool, err error) {
	return r.upsertContact(ctx, workspaceID, contact, []domain.EmailCheckWrite{check})
}

// upsertContact is the single upsert; checks, when given, are stored on the contact before the
// transaction commits.
func (r *contactRepository) upsertContact(ctx context.Context, workspaceID string, contact *domain.Contact, checks []domain.EmailCheckWrite) (isNew bool, err error) {
	// Get the workspace database connection
	workspaceDB, err := r.workspaceRepo.GetConnection(ctx, workspaceID)
	if err != nil {
		return false, fmt.Errorf("failed to get workspace connection: %w", err)
	}

	// Use squirrel placeholder format
	psql := sq.StatementBuilder.PlaceholderFormat(sq.Dollar)

	// Start a transaction
	tx, err := workspaceDB.BeginTx(ctx, nil)
	if err != nil {
		return false, fmt.Errorf("failed to begin transaction: %w", err)
	}
	defer func() { _ = tx.Rollback() }() // Rollback if there's a panic or error

	// Check if contact exists with FOR UPDATE lock using squirrel
	selectQuery, selectArgs, err := psql.Select(contactColumnsWithPrefix("c")...).
		From("contacts c").
		Where(sq.Eq{"c.email": contact.Email}).
		Suffix("FOR UPDATE").
		ToSql()
	if err != nil {
		return false, fmt.Errorf("failed to build select for update query: %w", err)
	}

	var existingContact *domain.Contact
	row := tx.QueryRowContext(ctx, selectQuery, selectArgs...)
	existingContact, err = domain.ScanContact(row)

	if err != nil {
		if !errors.Is(err, sql.ErrNoRows) {
			return false, fmt.Errorf("failed to check existing contact: %w", err)
		}

		// --- INSERT path ---
		isNew = true

		// Set DB timestamps
		now := time.Now().UTC()
		contact.DBCreatedAt = now
		contact.DBUpdatedAt = now

		// The INSERT shares contactInsertArgs with the bulk paths: one column
		// list and one flattening, so a custom field added to contactColumns
		// reaches every writer. UpsertContact also writes the db timestamps
		// explicitly, which the bulk paths leave to their schema defaults.
		insertColumns := append(append([]string{}, contactInsertColumnList...), "db_created_at", "db_updated_at")
		insertValuesHead, err := contactInsertArgs(contact, now)
		if err != nil {
			return false, err
		}
		insertValues := append(insertValuesHead, contact.DBCreatedAt, contact.DBUpdatedAt)

		insertBuilder := psql.Insert("contacts").
			Columns(insertColumns...).
			Values(insertValues...)
		insertQuery, insertArgs, err := insertBuilder.ToSql()
		if err != nil {
			return false, fmt.Errorf("failed to build insert query: %w", err)
		}

		// Execute the insert query within the transaction
		_, err = tx.ExecContext(ctx, insertQuery, insertArgs...)
		if err != nil {
			// Check if the error is a constraint violation or similar if needed
			return false, fmt.Errorf("failed to insert contact: %w", err)
		}

	} else {
		// --- UPDATE path ---
		isNew = false

		// Update DB timestamps
		existingContact.DBUpdatedAt = time.Now().UTC()

		// Merge changes from the input 'contact' into the 'existingContact'.
		// Merge replaces pointers in place, so the consents as stored are kept
		// first.
		storedConsent := &domain.Contact{
			TrackingOpensConsent:     existingContact.TrackingOpensConsent,
			TrackingClicksConsent:    existingContact.TrackingClicksConsent,
			TrackingConsentUpdatedAt: existingContact.TrackingConsentUpdatedAt,
			TrackingConsentSource:    existingContact.TrackingConsentSource,
		}
		existingContact.Merge(contact)
		settleTrackingConsentUpdate(existingContact, storedConsent, contact, existingContact.DBUpdatedAt)

		// The whole merged row is written back: a field the update did not name
		// keeps its stored value, an explicit null clears it.
		updateMap, err := contactUpdateMap(existingContact)
		if err != nil {
			return false, err
		}
		updateMap["db_updated_at"] = existingContact.DBUpdatedAt

		// Always update updated_at to current time for updates
		// If the incoming contact provided an updated_at, use it; otherwise use NOW()
		if !contact.UpdatedAt.IsZero() {
			updateMap["updated_at"] = contact.UpdatedAt.UTC()
		} else {
			updateMap["updated_at"] = time.Now().UTC()
		}

		updateBuilder := psql.Update("contacts").
			SetMap(updateMap).
			Where(sq.Eq{"email": existingContact.Email})

		updateQuery, updateArgs, err := updateBuilder.ToSql()
		if err != nil {
			return false, fmt.Errorf("failed to build update query: %w", err)
		}

		// Execute the update query
		_, err = tx.ExecContext(ctx, updateQuery, updateArgs...)
		if err != nil {
			return false, fmt.Errorf("failed to update contact: %w", err)
		}
	}

	// The check result goes in the same transaction: if it cannot be stored, the contact write
	// is undone with it.
	if err := saveEmailChecks(ctx, tx, checks); err != nil {
		return false, err
	}

	// Commit the transaction
	if err := tx.Commit(); err != nil {
		return false, fmt.Errorf("failed to commit transaction: %w", err)
	}

	return isNew, nil
}

func contactToNullString(n *domain.NullableString) sql.NullString {
	if n != nil && !n.IsNull {
		return sql.NullString{String: n.String, Valid: true}
	}
	return sql.NullString{Valid: false}
}

func contactToNullFloat64(n *domain.NullableFloat64) sql.NullFloat64 {
	if n != nil && !n.IsNull {
		return sql.NullFloat64{Float64: n.Float64, Valid: true}
	}
	return sql.NullFloat64{Valid: false}
}

func contactToNullTime(n *domain.NullableTime) sql.NullTime {
	if n != nil && !n.IsNull {
		return sql.NullTime{Time: n.Time, Valid: true}
	}
	return sql.NullTime{Valid: false}
}

// contactToNullJSONStrict is contactToNullJSON with the marshal error
// reported rather than swallowed, for the writers that answer it.
func contactToNullJSONStrict(n *domain.NullableJSON) (sql.NullString, error) {
	if n != nil && !n.IsNull {
		jsonBytes, err := json.Marshal(n.Data)
		if err != nil {
			return sql.NullString{}, err
		}
		return sql.NullString{String: string(jsonBytes), Valid: true}, nil
	}
	return sql.NullString{}, nil
}

func contactToNullJSON(n *domain.NullableJSON) sql.NullString {
	if n != nil && !n.IsNull {
		jsonBytes, err := json.Marshal(n.Data)
		if err != nil {
			return sql.NullString{Valid: false}
		}
		return sql.NullString{String: string(jsonBytes), Valid: true}
	}
	return sql.NullString{Valid: false}
}

// withTrackingConsentFilter narrows sb to contacts whose consent in column is
// value: granted, denied, or unknown (no value recorded). An empty value adds
// nothing.
func withTrackingConsentFilter(sb sq.SelectBuilder, column, value string) sq.SelectBuilder {
	switch value {
	case "":
		return sb
	case domain.TrackingConsentFilterUnknown:
		return sb.Where(sq.Eq{column: nil})
	default:
		return sb.Where(sq.Eq{column: value})
	}
}

// bulkTrackingConsentChanged is true when a bulk row changes a stored consent.
// An empty cell is NULL and keeps the stored consent, as for every other
// column, so it is no change.
const bulkTrackingConsentChanged = `((EXCLUDED.tracking_opens_consent IS NOT NULL AND EXCLUDED.tracking_opens_consent IS DISTINCT FROM contacts.tracking_opens_consent)
			OR (EXCLUDED.tracking_clicks_consent IS NOT NULL AND EXCLUDED.tracking_clicks_consent IS DISTINCT FROM contacts.tracking_clicks_consent))`

// BulkUpsertContacts creates or updates multiple contacts in a single database operation
// It uses PostgreSQL's INSERT ... ON CONFLICT to efficiently handle both inserts and updates
// Returns per-contact results indicating whether each was inserted (IsNew=true) or updated (IsNew=false)
// CreateContactIfAbsent inserts the contact and reports whether it landed,
// leaving an existing row untouched.
//
// This is the write for callers that may only ever ADD a contact — today the web
// analytics identify() path, which runs on a public endpoint. UpsertContact is
// wrong there twice: it merges every non-null field over the stored contact, so
// a geo-derived country would overwrite one a human had corrected, and it emits
// a contact.updated timeline row and webhook for a contact nothing changed.
//
// DO NOTHING rather than a read followed by a write, because concurrent beats
// for one new address race: both would see "absent", and the loser would take
// the update path.
func (r *contactRepository) CreateContactIfAbsent(ctx context.Context, workspaceID string, contact *domain.Contact) (bool, error) {
	workspaceDB, err := r.workspaceRepo.GetConnection(ctx, workspaceID)
	if err != nil {
		return false, fmt.Errorf("failed to get workspace connection: %w", err)
	}

	placeholders := make([]string, contactInsertFieldCount)
	for i := range placeholders {
		placeholders[i] = "$" + strconv.Itoa(i+1)
	}

	query := `INSERT INTO contacts (
		` + contactInsertColumns + `
	) VALUES (` + strings.Join(placeholders, ", ") + `)
	ON CONFLICT (email) DO NOTHING`

	args, err := contactInsertArgs(contact, time.Now().UTC())
	if err != nil {
		return false, err
	}
	result, err := workspaceDB.ExecContext(ctx, query, args...)
	if err != nil {
		return false, fmt.Errorf("failed to create contact: %w", err)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		// Unreachable with lib/pq, which always reports a row count. Kept because
		// the driver is an interface: a driver that cannot answer leaves the
		// caller unable to tell a create from a conflict, and the honest report
		// is the error rather than a guess in either direction.
		return false, fmt.Errorf("failed to read contact insert result: %w", err)
	}
	return affected > 0, nil
}

func (r *contactRepository) BulkUpsertContacts(ctx context.Context, workspaceID string, contacts []*domain.Contact) ([]domain.BulkUpsertResult, error) {
	return r.bulkUpsertContacts(ctx, workspaceID, contacts, nil, nil)
}

// BulkUpsertContactsChecked writes the contacts and their address check results in one transaction.
func (r *contactRepository) BulkUpsertContactsChecked(ctx context.Context, workspaceID string, contacts []*domain.Contact, checks []domain.EmailCheckWrite) ([]domain.BulkUpsertResult, error) {
	return r.bulkUpsertContacts(ctx, workspaceID, contacts, checks, nil)
}

// BulkUpsertContactsProtected is BulkUpsertContactsChecked that never loosens a protecting field.
func (r *contactRepository) BulkUpsertContactsProtected(ctx context.Context, workspaceID string, contacts []*domain.Contact, checks []domain.EmailCheckWrite, protection domain.ContactProtection) ([]domain.BulkUpsertResult, error) {
	return r.bulkUpsertContacts(ctx, workspaceID, contacts, checks, protection)
}

// bulkUpsertContacts is the bulk upsert; checks, when given, are stored on the contacts before
// the transaction commits.
func (r *contactRepository) bulkUpsertContacts(ctx context.Context, workspaceID string, contacts []*domain.Contact, checks []domain.EmailCheckWrite, protection domain.ContactProtection) ([]domain.BulkUpsertResult, error) {
	if len(contacts) == 0 {
		return []domain.BulkUpsertResult{}, nil
	}

	// Get the workspace database connection
	workspaceDB, err := r.workspaceRepo.GetConnection(ctx, workspaceID)
	if err != nil {
		return nil, fmt.Errorf("failed to get workspace connection: %w", err)
	}

	// Start a transaction
	tx, err := workspaceDB.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to begin transaction: %w", err)
	}
	defer func() { _ = tx.Rollback() }() // Rollback if there's a panic or error

	results, err := bulkUpsertContactsTx(ctx, tx, contacts, checks, false, protection)
	if err != nil {
		return nil, err
	}

	// Commit the transaction
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("failed to commit transaction: %w", err)
	}

	return results, nil
}

// bulkUpsertContactsTx writes the contacts (and their check results) inside the caller's
// transaction. With skipExisting an address that is already a contact is left exactly as it is
// (ON CONFLICT DO NOTHING): only the contacts that were created come back, and only they get a
// check result. With a protection, its fields are never made looser on an existing contact (see
// protectedMergeSQL); none is the merge as the sync and the API write it.
func bulkUpsertContactsTx(ctx context.Context, tx *sql.Tx, contacts []*domain.Contact, checks []domain.EmailCheckWrite, skipExisting bool, protection domain.ContactProtection) ([]domain.BulkUpsertResult, error) {
	if len(contacts) == 0 {
		return []domain.BulkUpsertResult{}, nil
	}

	now := time.Now().UTC()

	// Build the multi-row INSERT statement
	// We'll use a raw SQL query because squirrel doesn't handle complex ON CONFLICT well
	var queryBuilder strings.Builder
	args := make([]interface{}, 0, len(contacts)*contactInsertFieldCount+1) // db_created_at and db_updated_at are managed by DB
	argIndex := 1

	byEmail := make(map[string]*domain.Contact, len(contacts))
	// Emails of the rows that came with their own created_at.
	suppliedCreatedAt := make([]string, 0, len(contacts))

	queryBuilder.WriteString(`INSERT INTO contacts (
		` + contactInsertColumns + `
	) VALUES `)

	// Add value placeholders for each contact
	for i, contact := range contacts {
		byEmail[contact.Email] = contact
		if i > 0 {
			queryBuilder.WriteString(", ")
		}
		queryBuilder.WriteString("(")

		// Add the placeholders for contact fields (excluding db_created_at and db_updated_at)
		for j := 0; j < contactInsertFieldCount; j++ {
			if j > 0 {
				queryBuilder.WriteString(", ")
			}
			queryBuilder.WriteByte('$')
			queryBuilder.WriteString(strconv.Itoa(argIndex))
			argIndex++
		}
		queryBuilder.WriteString(")")

		// Note: db_created_at and db_updated_at are NOT included - they have DEFAULT CURRENT_TIMESTAMP in the schema
		contactArgs, err := contactInsertArgs(contact, now)
		if err != nil {
			return nil, err
		}
		args = append(args, contactArgs...)
		if !contact.CreatedAt.IsZero() {
			suppliedCreatedAt = append(suppliedCreatedAt, contact.Email)
		}
	}

	// One more parameter after every row's values: the emails collected above (the merge on
	// conflict reads it; a skip leaves existing contacts alone and has no use for it).
	suppliedCreatedAtParam := "$" + strconv.Itoa(argIndex)
	if !skipExisting {
		args = append(args, pq.Array(suppliedCreatedAt))
	}

	// Add ON CONFLICT clause with merge semantics
	// For updates, we only update fields that were provided (non-null in the import)
	// This preserves the merge behavior from the single upsert
	//
	// created_at follows the same rule. The VALUES column holds the date the row
	// supplied, or now when it gave none: right for a new contact, but it makes
	// EXCLUDED.created_at look the same either way, and writing it back reset every
	// stored date to the import time. So a conflict replaces the stored date only
	// for an email in suppliedCreatedAt and keeps it for the rest.
	if skipExisting {
		queryBuilder.WriteString(`
	ON CONFLICT (email) DO NOTHING
	RETURNING email, TRUE AS is_new`)
	} else {
		merges := make(map[string]string, len(protection))
		for i, field := range protection {
			merges[field.Field] = protectedMergeSQL(field.Field, "$"+strconv.Itoa(argIndex+1+i))
			args = append(args, pq.Array(field.Spellings))
		}
		writeBulkUpsertMerge(&queryBuilder, suppliedCreatedAtParam, merges)
		for _, field := range protection {
			queryBuilder.WriteString(", COALESCE(contacts." + field.Field + "::text, '')")
		}
	}

	query := queryBuilder.String()

	// Execute the bulk upsert
	rows, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("failed to execute bulk upsert: %w", err)
	}
	defer func() { _ = rows.Close() }()

	// Collect results
	results := make([]domain.BulkUpsertResult, 0, len(contacts))
	for rows.Next() {
		var result domain.BulkUpsertResult
		into := []interface{}{&result.Email, &result.IsNew}
		var now []string
		if !skipExisting {
			now = make([]string, len(protection))
			for i := range now {
				into = append(into, &now[i])
			}
		}
		if err := rows.Scan(into...); err != nil {
			return nil, fmt.Errorf("failed to scan result: %w", err)
		}
		// What the contact holds now is strict, and what its row said was not: it was kept.
		for i, value := range now {
			field := protection[i]
			if said := field.Value(byEmail[result.Email]); said != "" && !field.IsStrict(said) && field.IsStrict(value) {
				result.KeptStricter = true
			}
		}
		results = append(results, result)
	}

	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("error iterating results: %w", err)
	}
	// The result set has to be closed before the transaction runs another statement.
	if err := rows.Close(); err != nil {
		return nil, fmt.Errorf("failed to close the bulk upsert results: %w", err)
	}

	// The check results go in the same transaction: if they cannot be stored, the contacts are
	// not written either. A contact that was left alone keeps the result it has.
	if skipExisting {
		written := make(map[string]struct{}, len(results))
		for _, result := range results {
			written[result.Email] = struct{}{}
		}
		kept := make([]domain.EmailCheckWrite, 0, len(checks))
		for _, check := range checks {
			if _, ok := written[check.Email]; ok {
				kept = append(kept, check)
			}
		}
		checks = kept
	}
	if err := saveEmailChecks(ctx, tx, checks); err != nil {
		return nil, err
	}

	return results, nil
}

// protectedMergeSQL is the merge of a protecting field: a value fills an empty one, a strict value
// replaces a looser one, and nothing else changes it. It reads the stored row under the lock the
// conflict takes, so a value the casino set while the import ran counts. spellings is the parameter
// with every way to write a strict value, lower-cased.
func protectedMergeSQL(column, spellings string) string {
	strict := func(side string) string {
		return "lower(btrim(" + side + "." + column + "::text)) = ANY(" + spellings + "::text[])"
	}
	return "CASE WHEN EXCLUDED." + column + " IS NULL THEN contacts." + column +
		" WHEN btrim(COALESCE(contacts." + column + "::text, '')) = '' THEN EXCLUDED." + column +
		" WHEN " + strict("contacts") + " THEN contacts." + column +
		" WHEN " + strict("EXCLUDED") + " THEN EXCLUDED." + column +
		" ELSE contacts." + column + " END"
}

// writeBulkUpsertMerge writes the ON CONFLICT clause with merge semantics: on a conflict only the
// fields the import provided replace the stored ones. merges holds the fields with a merge of their
// own, by column.
func writeBulkUpsertMerge(queryBuilder *strings.Builder, suppliedCreatedAtParam string, merges map[string]string) {
	queryBuilder.WriteString(`
	ON CONFLICT (email) DO UPDATE SET
		external_id = CASE WHEN EXCLUDED.external_id IS NOT NULL THEN EXCLUDED.external_id ELSE contacts.external_id END,
		timezone = CASE WHEN EXCLUDED.timezone IS NOT NULL THEN EXCLUDED.timezone ELSE contacts.timezone END,
		language = CASE WHEN EXCLUDED.language IS NOT NULL THEN EXCLUDED.language ELSE contacts.language END,
		first_name = CASE WHEN EXCLUDED.first_name IS NOT NULL THEN EXCLUDED.first_name ELSE contacts.first_name END,
		last_name = CASE WHEN EXCLUDED.last_name IS NOT NULL THEN EXCLUDED.last_name ELSE contacts.last_name END,
		full_name = CASE WHEN EXCLUDED.full_name IS NOT NULL THEN EXCLUDED.full_name ELSE contacts.full_name END,
		phone = CASE WHEN EXCLUDED.phone IS NOT NULL THEN EXCLUDED.phone ELSE contacts.phone END,
		address_line_1 = CASE WHEN EXCLUDED.address_line_1 IS NOT NULL THEN EXCLUDED.address_line_1 ELSE contacts.address_line_1 END,
		address_line_2 = CASE WHEN EXCLUDED.address_line_2 IS NOT NULL THEN EXCLUDED.address_line_2 ELSE contacts.address_line_2 END,
		country = CASE WHEN EXCLUDED.country IS NOT NULL THEN EXCLUDED.country ELSE contacts.country END,
		postcode = CASE WHEN EXCLUDED.postcode IS NOT NULL THEN EXCLUDED.postcode ELSE contacts.postcode END,
		state = CASE WHEN EXCLUDED.state IS NOT NULL THEN EXCLUDED.state ELSE contacts.state END,
		job_title = CASE WHEN EXCLUDED.job_title IS NOT NULL THEN EXCLUDED.job_title ELSE contacts.job_title END,
		`)

	// The custom field families are generated from the shared column list,
	// so a new slot reaches the bulk upsert with everything else.
	for _, column := range domain.CustomFieldColumnNames() {
		if merge, ok := merges[column]; ok {
			queryBuilder.WriteString("\t\t" + column + " = " + merge + ",\n")
			continue
		}
		fmt.Fprintf(queryBuilder, "\t\t%s = CASE WHEN EXCLUDED.%[1]s IS NOT NULL THEN EXCLUDED.%[1]s ELSE contacts.%[1]s END,\n", column)
	}

	queryBuilder.WriteString(`
		tracking_opens_consent = CASE WHEN EXCLUDED.tracking_opens_consent IS NOT NULL THEN EXCLUDED.tracking_opens_consent ELSE contacts.tracking_opens_consent END,
		tracking_clicks_consent = CASE WHEN EXCLUDED.tracking_clicks_consent IS NOT NULL THEN EXCLUDED.tracking_clicks_consent ELSE contacts.tracking_clicks_consent END,
		tracking_consent_updated_at = CASE WHEN ` + bulkTrackingConsentChanged + ` THEN COALESCE(EXCLUDED.tracking_consent_updated_at, NOW()) ELSE contacts.tracking_consent_updated_at END,
		tracking_consent_source = CASE WHEN ` + bulkTrackingConsentChanged + ` THEN EXCLUDED.tracking_consent_source ELSE contacts.tracking_consent_source END,
		created_at = CASE WHEN EXCLUDED.email = ANY(` + suppliedCreatedAtParam + `::text[]) THEN EXCLUDED.created_at ELSE contacts.created_at END,
		updated_at = EXCLUDED.updated_at,
		db_updated_at = NOW()
	RETURNING email, (xmax = 0) AS is_new`)
}

// withBroadcastListFilter narrows q, which selects FROM contacts c, to the members a
// broadcast to audience.List sends to: live rows on a live list, never bounced or
// complained, unsubscribed only when the broadcast keeps them, and confirmed on a double
// opt-in list. It adds joins and conditions only, so each caller keeps its own select list
// and the count and the send cannot drift apart. contact_lists has one row per contact
// and list, so it adds no duplicates.
func withBroadcastListFilter(q sq.SelectBuilder, audience domain.AudienceSettings) sq.SelectBuilder {
	q = q.Join("contact_lists cl ON c.email = cl.email").
		Join("lists l ON cl.list_id = l.id"). // Its deletion, its double opt-in setting and the name the send selects
		Where(sq.Eq{"cl.list_id": audience.List}).
		Where(sq.Eq{"l.deleted_at": nil}). // Filter out deleted lists
		Where(sq.Eq{"cl.deleted_at": nil}) // A contact removed from the list is not in the audience

	// Bounced and complained addresses are never mailed. Unsubscribed contacts are
	// mailed only when the broadcast explicitly asks for it, e.g. for a legal notice.
	if audience.ExcludeUnsubscribed {
		q = q.Where(sq.NotEq{"cl.status": domain.ContactListStatusUnsubscribed})
	}
	q = q.Where(sq.NotEq{"cl.status": domain.ContactListStatusBounced})
	q = q.Where(sq.NotEq{"cl.status": domain.ContactListStatusComplained})

	// Exclude contacts that have not completed double opt-in when the list requires it.
	// When l.is_double_optin is true, a contact_list row with status='pending' means the
	// subscriber clicked the sign-up form but never confirmed via the confirmation email.
	// Sending to them violates the double opt-in contract (issue #344).
	return q.Where(sq.Or{
		sq.Eq{"l.is_double_optin": false},
		sq.NotEq{"cl.status": domain.ContactListStatusPending},
	})
}

// broadcastSegmentsFilter keeps the contacts in at least one of segments, which must not be
// empty: an audience that names no segment takes no segment filter. It is an EXISTS
// rather than a join: contact_segments has one row per contact and segment, and a join
// returned a contact in two of the segments twice, so the broadcast emailed them twice.
// A later page passes its cursor, which bounds contact_segments too, for the reason given
// for cl.email in GetContactsForBroadcast. The placeholders are ?, numbered by the outer
// Dollar builder.
func broadcastSegmentsFilter(segments []string, afterEmail string) sq.Sqlizer {
	placeholders := make([]string, len(segments))
	args := make([]interface{}, 0, len(segments)+1)
	for i, segment := range segments {
		placeholders[i] = "?"
		args = append(args, segment)
	}
	clause := "EXISTS (SELECT 1 FROM contact_segments cs WHERE cs.email = c.email AND cs.segment_id IN (" +
		strings.Join(placeholders, ",") + ")"
	if afterEmail != "" {
		clause += " AND cs.email > ?"
		args = append(args, afterEmail)
	}
	return sq.Expr(clause+")", args...)
}

// GetContactsForBroadcast retrieves a page of a broadcast's recipients: the members of
// audience.List the broadcast sends to (see withBroadcastListFilter), narrowed to those in
// at least one of audience.Segments when it names any, each contact once.
// Uses cursor-based pagination with afterEmail for deterministic ordering (fixes Issue #157)
func (r *contactRepository) GetContactsForBroadcast(
	ctx context.Context,
	workspaceID string,
	audience domain.AudienceSettings,
	limit int,
	afterEmail string,
) ([]*domain.ContactWithList, error) {
	db, err := r.workspaceRepo.GetConnection(ctx, workspaceID)
	if err != nil {
		return nil, fmt.Errorf("failed to get workspace connection: %w", err)
	}

	psql := sq.StatementBuilder.PlaceholderFormat(sq.Dollar)

	// If we're filtering by list, include list_id and list_name in the result. Only a
	// broadcast stored before lists became required has no list.
	includeListID := audience.List != ""
	selectCols := contactColumnsWithPrefix("c")
	if includeListID {
		selectCols = append(selectCols, "cl.list_id", "l.name as list_name")
	}
	query := psql.Select(selectCols...).From("contacts c")
	if includeListID {
		query = withBroadcastListFilter(query, audience)
	}

	// Cursor-based pagination: fetch contacts with email > afterEmail. The bound is
	// repeated on cl.email, equal to c.email through the join, so the planner can
	// start its contact_lists scan at the cursor. With c.email alone it read every row
	// before the cursor on each page, and a broadcast to a large list slowed down as
	// it went.
	if afterEmail != "" {
		query = query.Where(sq.Gt{"c.email": afterEmail})
		if includeListID {
			query = query.Where(sq.Gt{"cl.email": afterEmail})
		}
	}

	if len(audience.Segments) > 0 {
		query = query.Where(broadcastSegmentsFilter(audience.Segments, afterEmail))
	}

	query = query.
		OrderBy("c.email ASC"). // Sort by email only (unique, deterministic)
		Limit(uint64(limit))

	// Build the final query
	sqlQuery, args, err := query.ToSql()
	if err != nil {
		return nil, fmt.Errorf("failed to build query: %w", err)
	}

	// Execute the query
	rows, err := db.QueryContext(ctx, sqlQuery, args...)
	if err != nil {
		return nil, fmt.Errorf("failed to execute query: %w", err)
	}
	defer func() { _ = rows.Close() }()

	// Process the results
	var contactsWithList []*domain.ContactWithList

	for rows.Next() {
		var listID sql.NullString
		var listName sql.NullString
		var contact *domain.Contact
		var scanErr error

		if includeListID {
			// The contact columns are followed by list_id and list_name.
			contact, scanErr = domain.ScanContact(trailingColumnScanner{
				scanner: rows,
				extra:   []interface{}{&listID, &listName},
			})
			if scanErr != nil {
				return nil, fmt.Errorf("failed to scan contact with list: %w", scanErr)
			}
		} else {
			// No list ID to scan, just get the contact using the existing ScanContact function
			contact, scanErr = domain.ScanContact(rows)
			if scanErr != nil {
				return nil, fmt.Errorf("failed to scan contact: %w", scanErr)
			}
		}

		// Create ContactWithList object
		contactWithList := &domain.ContactWithList{
			Contact:  contact,
			ListID:   listID.String,   // Will be empty string if NULL or if not in a list-filtered query
			ListName: listName.String, // Will be empty string if NULL or if not in a list-filtered query
		}
		contactsWithList = append(contactsWithList, contactWithList)
	}

	if err = rows.Err(); err != nil {
		return nil, fmt.Errorf("error iterating over contact rows: %w", err)
	}

	return contactsWithList, nil
}

// CountContactsForBroadcast counts the recipients GetContactsForBroadcast pages through,
// without retrieving them
func (r *contactRepository) CountContactsForBroadcast(
	ctx context.Context,
	workspaceID string,
	audience domain.AudienceSettings,
) (int, error) {
	db, err := r.workspaceRepo.GetConnection(ctx, workspaceID)
	if err != nil {
		return 0, fmt.Errorf("failed to get workspace connection: %w", err)
	}

	psql := sq.StatementBuilder.PlaceholderFormat(sq.Dollar)

	query := psql.Select("COUNT(*)").From("contacts c")
	if audience.List != "" {
		query = withBroadcastListFilter(query, audience)
	}
	if len(audience.Segments) > 0 {
		query = query.Where(broadcastSegmentsFilter(audience.Segments, ""))
	}

	// Build and execute the query
	sqlQuery, args, err := query.ToSql()
	if err != nil {
		return 0, fmt.Errorf("failed to build count query: %w", err)
	}

	var count int
	err = db.QueryRowContext(ctx, sqlQuery, args...).Scan(&count)
	if err != nil {
		return 0, fmt.Errorf("failed to execute count query: %w", err)
	}

	return count, nil
}

// Count returns the total number of contacts in a workspace
func (r *contactRepository) Count(ctx context.Context, workspaceID string) (int, error) {
	db, err := r.workspaceRepo.GetConnection(ctx, workspaceID)
	if err != nil {
		return 0, fmt.Errorf("failed to get workspace connection: %w", err)
	}

	psql := sq.StatementBuilder.PlaceholderFormat(sq.Dollar)
	query, args, err := psql.Select("COUNT(*)").
		From("contacts").
		ToSql()

	if err != nil {
		return 0, fmt.Errorf("failed to build count query: %w", err)
	}

	var count int
	err = db.QueryRowContext(ctx, query, args...).Scan(&count)
	if err != nil {
		return 0, fmt.Errorf("failed to execute count query: %w", err)
	}

	return count, nil
}

// GetBatchForSegment retrieves a batch of email addresses for segment processing
// Optimized to only fetch emails instead of full contact objects
func (r *contactRepository) GetBatchForSegment(ctx context.Context, workspaceID string, offset int64, limit int) ([]string, error) {
	db, err := r.workspaceRepo.GetConnection(ctx, workspaceID)
	if err != nil {
		return nil, fmt.Errorf("failed to get workspace connection: %w", err)
	}

	query := `
		SELECT email 
		FROM contacts 
		ORDER BY email ASC 
		LIMIT $1 OFFSET $2
	`

	rows, err := db.QueryContext(ctx, query, limit, offset)
	if err != nil {
		return nil, fmt.Errorf("failed to query emails: %w", err)
	}
	defer func() { _ = rows.Close() }()

	emails := make([]string, 0, limit)
	for rows.Next() {
		var email string
		if err := rows.Scan(&email); err != nil {
			return nil, fmt.Errorf("failed to scan email: %w", err)
		}
		emails = append(emails, email)
	}

	if err = rows.Err(); err != nil {
		return nil, fmt.Errorf("error iterating rows: %w", err)
	}

	return emails, nil
}

// MarkEmailsAsBounced flips contact_lists.status='bounced' on every ACTIVE or PENDING row
// each given email has, and on no other: a bounce says the address does not work, so a
// double opt-in that was never confirmed stops being mailed like a subscription does (the
// timeline entry the trigger writes records the status the row left, which is how a
// re-enable returns it to pending). An 'unsubscribed' row keeps the contact's opt-out: a
// bounce is never a reason to forget that the contact did not want the mail, since a later
// re-enable would turn the row back into 'active'. 'complained' and 'bounced' rows are
// already terminal. A row whose contact was removed from the list takes the bounce too
// (when it was active or pending) and stays removed: a removal doesn't end a bounce, and
// the automation email gate reads a removed row's status. The track_contact_list_changes
// trigger emits list.bounced for a row still on the list; a removed row's bounce records
// nothing.
//
// The addresses are also remembered in email_suppressions, the single home of "this address
// bounced", by the statement contactLists.suppress writes with (upsertEmailSuppressionsQuery:
// a complaint already there outranks the bounce, first_seen only moves earlier, last_seen
// only later), in the same transaction as the list update and after every address has been
// locked in the one global order (lockEmailAddresses). It is what a hard bounce with no
// message to record it on, and the consecutive-soft-bounce threshold, reach: a bounce
// recorded on a message is remembered by the database's status function.
func (r *contactRepository) MarkEmailsAsBounced(ctx context.Context, workspaceID string, emails []string, at time.Time) error {
	if len(emails) == 0 {
		return nil
	}

	workspaceDB, err := r.workspaceRepo.GetConnection(ctx, workspaceID)
	if err != nil {
		return fmt.Errorf("failed to get workspace connection: %w", err)
	}

	// email_suppressions is keyed by the lower-cased address, once.
	seen := make(map[string]struct{}, len(emails))
	remembered := make([]string, 0, len(emails))
	for _, email := range emails {
		lowered := strings.ToLower(email)
		if _, ok := seen[lowered]; ok {
			continue
		}
		seen[lowered] = struct{}{}
		remembered = append(remembered, lowered)
	}

	const query = `
UPDATE contact_lists
   SET status = 'bounced',
       updated_at = $2
 WHERE email = ANY($1)
   AND status IN ('active', 'pending')`

	tx, err := workspaceDB.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("failed to begin the bounce transaction: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	if err := lockEmailAddresses(ctx, tx, remembered); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, upsertEmailSuppressionsQuery, pq.Array(remembered), string(domain.ContactListStatusBounced), providerBounceSuppressionSource, at); err != nil {
		return fmt.Errorf("failed to record email suppressions: %w", err)
	}
	if _, err := tx.ExecContext(ctx, query, pq.Array(emails), at); err != nil {
		return fmt.Errorf("failed to mark emails as bounced: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("failed to commit the bounce: %w", err)
	}

	return nil
}

// providerBounceSuppressionSource is the source email_suppressions records for an address
// MarkEmailsAsBounced remembers: a bounce a provider's webhook reported, whether as a hard
// bounce with no message to record it on or as the soft-bounce threshold being reached.
const providerBounceSuppressionSource = "provider_bounce"

// DeliveredEmails returns the given addresses that already have a delivered message in
// message_history: the mailbox is known to work, so the address check calls them valid without
// asking DNS or a validator. One EXISTS per address, served by idx_message_history_contact_email,
// stops at the first delivered row.
func (r *contactRepository) DeliveredEmails(ctx context.Context, workspaceID string, emails []string) (map[string]bool, error) {
	delivered := make(map[string]bool)
	if len(emails) == 0 {
		return delivered, nil
	}
	db, err := r.workspaceRepo.GetConnection(ctx, workspaceID)
	if err != nil {
		return nil, fmt.Errorf("failed to get workspace connection: %w", err)
	}

	rows, err := db.QueryContext(ctx, `
		SELECT e FROM unnest($1::text[]) AS e
		WHERE EXISTS (SELECT 1 FROM message_history m WHERE m.contact_email = e AND m.delivered_at IS NOT NULL)`,
		pq.Array(emails))
	if err != nil {
		return nil, fmt.Errorf("failed to read delivered addresses: %w", err)
	}
	defer func() { _ = rows.Close() }()

	for rows.Next() {
		var email string
		if err := rows.Scan(&email); err != nil {
			return nil, fmt.Errorf("failed to scan delivered address: %w", err)
		}
		delivered[email] = true
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("error iterating delivered addresses: %w", err)
	}
	return delivered, nil
}

// setEmailChecksQuery writes results of a mailbox check onto the contacts they are about. Only
// the four email_check columns are named: see ContactRepository.SetEmailChecks for why nothing
// starts from it.
//
// Which one stays:
//   - a check without an answer ('unchecked') is only written where no result is, so that the
//     page can say that it was tried; "mailbox_unknown", the word of an import's rules for a
//     mailbox nobody asked, is none;
//   - any other result replaces an older one, a check without an answer, and what the rules of an
//     import said whatever its date: the sync refreshes that date on every run, and the rules
//     never asked the mailbox;
//   - what a suppression wrote stays. Lifting the suppression clears it.
//
// A contact another transaction is writing is passed over, not waited for: the sync's bulk import
// locks contacts in its own order, and two writers that wait for each other end with one of them
// thrown out. The caller sends its result again (the count says that not all were taken).
const setEmailChecksQuery = `
	WITH v AS (
		SELECT * FROM unnest($1::text[], $2::text[], $3::text[], $4::text[], $5::timestamptz[]) AS v(email, status, reason, source, at)
	), free AS MATERIALIZED (
		SELECT c.email FROM contacts c WHERE c.email = ANY($1::text[]) FOR UPDATE SKIP LOCKED
	), written AS (
		UPDATE contacts c
		SET email_check_status = v.status,
		    email_check_reason = NULLIF(v.reason, ''),
		    email_check_source = NULLIF(v.source, ''),
		    email_check_at = v.at
		FROM v JOIN free ON free.email = v.email
		WHERE c.email = v.email
		  AND COALESCE(c.email_check_reason, '') NOT IN ('suppressed_bounced', 'suppressed_complained')
		  AND CASE WHEN v.status = 'unchecked'
		           THEN COALESCE(c.email_check_reason, '') = 'mailbox_unknown'
		             OR (c.email_check_status = 'unchecked' AND (c.email_check_at IS NULL OR c.email_check_at < v.at))
		           ELSE c.email_check_at IS NULL OR c.email_check_at < v.at
		             OR c.email_check_status = 'unchecked' OR c.email_check_source = 'import_rules'
		      END
		RETURNING 1
	)
	SELECT (SELECT count(*) FROM written),
	       (SELECT count(*) FROM v WHERE NOT EXISTS (SELECT 1 FROM contacts c WHERE c.email = v.email))`

// SetEmailChecks stores results of a mailbox check on existing contacts.
func (r *contactRepository) SetEmailChecks(ctx context.Context, workspaceID string, checks []domain.EmailCheckWrite) (*domain.SetEmailChecksResult, error) {
	result := &domain.SetEmailChecksResult{Checks: len(checks)}
	if len(checks) == 0 {
		return result, nil
	}
	db, err := r.workspaceRepo.GetConnection(ctx, workspaceID)
	if err != nil {
		return nil, fmt.Errorf("failed to get workspace connection: %w", err)
	}
	if err := db.QueryRowContext(ctx, setEmailChecksQuery, emailCheckArrays(checks)...).Scan(&result.Updated, &result.Unknown); err != nil {
		return nil, fmt.Errorf("failed to store the email checks: %w", err)
	}
	return result, nil
}

// emailCheckArrays is the results as the five arrays the writing statements unnest.
func emailCheckArrays(checks []domain.EmailCheckWrite) []interface{} {
	emails := make([]string, len(checks))
	statuses := make([]string, len(checks))
	reasons := make([]string, len(checks))
	sources := make([]string, len(checks))
	ats := make([]time.Time, len(checks))
	for i, check := range checks {
		emails[i] = check.Email
		statuses[i] = check.Status
		reasons[i] = check.Reason
		sources[i] = check.Source
		ats[i] = check.At.UTC()
	}
	return []interface{}{pq.Array(emails), pq.Array(statuses), pq.Array(reasons), pq.Array(sources), pq.Array(ats)}
}

// saveEmailChecks stores address check results on existing contacts, in one statement, through
// the transaction the contacts were written in. An address with no contact is skipped. A result
// of a background validator (unione_validation, bouncezero) already on the contact is only
// replaced by an invalid one: the import's rules know less than a validator that asked the
// provider, but a hard fact (suppressed, a dead domain) outranks it. Of two mailbox checks the
// newer one stays, and one that got no answer gives way to an address that is known to work. A
// contact never goes back to unchecked here.
func saveEmailChecks(ctx context.Context, tx *sql.Tx, checks []domain.EmailCheckWrite) error {
	if len(checks) == 0 {
		return nil
	}

	_, err := tx.ExecContext(ctx, `
		UPDATE contacts c
		SET email_check_status = v.status,
		    email_check_reason = NULLIF(v.reason, ''),
		    email_check_source = NULLIF(v.source, ''),
		    email_check_at = v.at
		FROM unnest($1::text[], $2::text[], $3::text[], $4::text[], $5::timestamptz[]) AS v(email, status, reason, source, at)
		WHERE c.email = v.email
		  AND (v.status = 'invalid'
		       OR c.email_check_source IS NULL
		       OR c.email_check_source NOT IN ('unione_validation', 'bouncezero', 'smtp_probe')
		       OR (v.source = 'smtp_probe' AND v.status <> 'unchecked' AND c.email_check_source = 'smtp_probe' AND c.email_check_at < v.at)
		       OR (c.email_check_status = 'unchecked' AND v.status = 'valid'))`,
		emailCheckArrays(checks)...)
	if err != nil {
		return fmt.Errorf("failed to store email check results: %w", err)
	}
	return nil
}
