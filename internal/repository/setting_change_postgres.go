package repository

import (
	"context"
	"database/sql"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/lib/pq"

	"github.com/Notifuse/notifuse/internal/domain"
)

// SettingChangeRepository reads the record of changes (docs/setting-changes.md): the rows the database's own triggers wrote to
// setting_changes in the system database and in the workspace's database. It writes nothing but the cleaning, which goes through the
// database's own function.
type SettingChangeRepository struct {
	systemDB      *sql.DB
	workspaceRepo domain.WorkspaceRepository
}

// NewSettingChangeRepository creates a SettingChangeRepository.
func NewSettingChangeRepository(systemDB *sql.DB, workspaceRepo domain.WorkspaceRepository) *SettingChangeRepository {
	return &SettingChangeRepository{systemDB: systemDB, workspaceRepo: workspaceRepo}
}

var _ domain.SettingChangeRepository = (*SettingChangeRepository)(nil)
var _ domain.SettingChangeRefusalCounter = (*SettingChangeRepository)(nil)

const settingChangeColumns = `id, at, workspace_id, what, which, operation, changes, fields_total, who, who_name, who_kind, route, request_id, reason`

// List returns one page of the workspace's changes from the two databases, newest first: by time, then workspace rows before system rows,
// then by id. Each database is asked for one row more than a page, so the merge of the two can tell whether another page follows.
func (r *SettingChangeRepository) List(ctx context.Context, req domain.ListSettingChangesRequest, allowedWhats []string) (*domain.SettingChangePage, error) {
	limit := req.Limit
	if limit <= 0 {
		limit = domain.SettingChangeDefaultLimit
	}
	var cursor *domain.SettingChangeCursor
	if req.Cursor != "" {
		decoded, err := domain.DecodeSettingChangeCursor(req.Cursor)
		if err != nil {
			return nil, domain.NewValidationError(err.Error())
		}
		cursor = &decoded
	}

	var rows []domain.SettingChange
	systemWhats := intersectNames(allowedWhats, domain.SettingChangeSystemWhats, req.What)
	if len(systemWhats) > 0 {
		found, err := r.query(ctx, r.systemDB, domain.SettingChangeSourceSystem, req, systemWhats, cursor, limit+1)
		if err != nil {
			return nil, fmt.Errorf("failed to read the record of changes of the system database: %w", err)
		}
		rows = append(rows, found...)
	}
	workspaceWhats := intersectNames(allowedWhats, domain.SettingChangeWorkspaceWhats, req.What)
	if len(workspaceWhats) > 0 {
		db, err := r.workspaceRepo.GetConnection(ctx, req.WorkspaceID)
		if err != nil {
			return nil, fmt.Errorf("failed to get workspace connection: %w", err)
		}
		found, err := r.query(ctx, db, domain.SettingChangeSourceWorkspace, req, workspaceWhats, cursor, limit+1)
		if err != nil {
			return nil, fmt.Errorf("failed to read the record of changes of the workspace: %w", err)
		}
		rows = append(rows, found...)
	}

	sort.SliceStable(rows, func(i, j int) bool { return settingChangeBefore(rows[i], rows[j]) })
	page := &domain.SettingChangePage{Changes: rows}
	if len(rows) > limit {
		page.Changes = rows[:limit]
		last := page.Changes[limit-1]
		page.NextCursor = domain.SettingChangeCursor{At: last.At, Source: last.Source, ID: last.ID}.Encode()
	}
	if page.Changes == nil {
		page.Changes = []domain.SettingChange{}
	}
	return page, nil
}

// settingChangeBefore orders newest first: later time, then the workspace's database before the system's, then the greater id.
func settingChangeBefore(a, b domain.SettingChange) bool {
	if !a.At.Equal(b.At) {
		return a.At.After(b.At)
	}
	if a.Source != b.Source {
		return a.Source == domain.SettingChangeSourceWorkspace
	}
	return a.ID > b.ID
}

// intersectNames returns the names of allowed that are in own, and are the one asked for when one is.
func intersectNames(allowed, own []string, asked string) []string {
	var names []string
	for _, name := range own {
		if asked != "" && asked != name {
			continue
		}
		for _, a := range allowed {
			if a == name {
				names = append(names, name)
				break
			}
		}
	}
	return names
}

func (r *SettingChangeRepository) query(ctx context.Context, db *sql.DB, source string, req domain.ListSettingChangesRequest, whats []string, cursor *domain.SettingChangeCursor, limit int) ([]domain.SettingChange, error) {
	var conditions []string
	var args []interface{}
	add := func(condition string, value interface{}) {
		args = append(args, value)
		conditions = append(conditions, strings.ReplaceAll(condition, "?", fmt.Sprintf("$%d", len(args))))
	}
	add("what = ANY(?)", pq.Array(whats))
	// The workspace's own database holds the rows of that workspace alone. The system database holds every workspace's.
	if source == domain.SettingChangeSourceSystem {
		add("workspace_id = ?", req.WorkspaceID)
		// A workspace id can be used again after its workspace was deleted. The list shows the rows from the newest "made" row of that id on, so
		// the changes of an earlier workspace with the same id are not shown as the new one's. When there is no such row, every row is shown.
		conditions = append(conditions, fmt.Sprintf("id >= COALESCE((SELECT max(id) FROM setting_changes WHERE what = 'workspaces' AND which = $%d AND operation = 'made'), 0)", len(args)))
	}
	if req.Which != "" {
		add("which = ?", req.Which)
	}
	if req.Who != "" {
		// The one value serves both places.
		add("(who = ? OR who_name = ?)", req.Who)
	}
	if req.From != nil {
		add("at >= ?", req.From.UTC())
	}
	if req.To != nil {
		add("at < ?", req.To.UTC())
	}
	if cursor != nil {
		args = append(args, cursor.At.UTC())
		at := fmt.Sprintf("$%d", len(args))
		switch {
		case source == cursor.Source:
			args = append(args, cursor.ID)
			conditions = append(conditions, fmt.Sprintf("(at < %s OR (at = %s AND id < $%d))", at, at, len(args)))
		case source == domain.SettingChangeSourceWorkspace:
			// The workspace's rows sort before the system's at the same moment, so at the cursor's moment this source's rows already went by.
			conditions = append(conditions, fmt.Sprintf("at < %s", at))
		default:
			conditions = append(conditions, fmt.Sprintf("at <= %s", at))
		}
	}
	query := `SELECT ` + settingChangeColumns + ` FROM setting_changes WHERE ` + strings.Join(conditions, " AND ") +
		` ORDER BY at DESC, id DESC LIMIT ` + fmt.Sprintf("%d", limit)

	found, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = found.Close() }()

	var rows []domain.SettingChange
	for found.Next() {
		change := domain.SettingChange{Source: source}
		var changes []byte
		if err := found.Scan(&change.ID, &change.At, &change.WorkspaceID, &change.What, &change.Which, &change.Operation, &changes,
			&change.FieldsTotal, &change.Who, &change.WhoName, &change.WhoKind, &change.Route, &change.RequestID, &change.Reason); err != nil {
			return nil, err
		}
		change.Changes = changes
		change.At = change.At.UTC()
		// A workspace's database does not always know the id of its workspace: the reader does.
		if source == domain.SettingChangeSourceWorkspace {
			change.WorkspaceID = req.WorkspaceID
		}
		rows = append(rows, change)
	}
	return rows, found.Err()
}

// Failures returns the counts of changes the record could not write, from the system database and from every workspace database. A count
// is only ever raised by the trigger, so a row that is there means a change went through without its record. A database that cannot be read
// is listed as such and the others are read all the same: one broken count must not hide the rest.
//
// Every read has a deadline of its own (settingChangeReadTimeout): a counter that is locked, or a database that does not answer, is
// unreadable after that, and the others are read all the same.
func (r *SettingChangeRepository) Failures(ctx context.Context) (*domain.SettingChangeFailureLook, error) {
	look := &domain.SettingChangeFailureLook{}
	systemCtx, cancelSystem := context.WithTimeout(ctx, settingChangeReadTimeout)
	found, err := readSettingChangeFailures(systemCtx, r.systemDB, domain.SettingChangeSourceSystem, "")
	cancelSystem()
	if err != nil {
		look.Unreadable = append(look.Unreadable, domain.SettingChangeUnreadable{Source: domain.SettingChangeSourceSystem, Reason: err.Error()})
	}
	look.Failures = append(look.Failures, found...)

	workspaces, err := r.listWorkspacesWithin(ctx)
	if err != nil {
		return look, fmt.Errorf("failed to list the workspaces: %w", err)
	}
	for _, workspace := range workspaces {
		found, err := r.readWorkspaceFailures(ctx, workspace.ID)
		if err != nil {
			look.Unreadable = append(look.Unreadable, domain.SettingChangeUnreadable{Source: domain.SettingChangeSourceWorkspace, WorkspaceID: workspace.ID, Reason: err.Error()})
			continue
		}
		look.Failures = append(look.Failures, found...)
	}
	return look, nil
}

// settingChangeReadTimeout is how long the count of one database is waited for.
const settingChangeReadTimeout = 2 * time.Second

// readWorkspaceFailures reads the count of one workspace's database within settingChangeReadTimeout, the pool of its connections included: a pool
// that cannot be had in that time (the connection manager makes it, and may wait on a database that does not answer) is skipped and listed as
// unreadable, and the call that waits for it is left to finish by itself.
func (r *SettingChangeRepository) readWorkspaceFailures(ctx context.Context, workspaceID string) ([]domain.SettingChangeFailure, error) {
	readCtx, cancel := context.WithTimeout(ctx, settingChangeReadTimeout)
	defer cancel()
	type pool struct {
		db  *sql.DB
		err error
	}
	got := make(chan pool, 1)
	go func() {
		db, err := r.workspaceRepo.GetConnection(readCtx, workspaceID)
		got <- pool{db, err}
	}()
	select {
	case p := <-got:
		if p.err != nil {
			return nil, p.err
		}
		return readSettingChangeFailures(readCtx, p.db, domain.SettingChangeSourceWorkspace, workspaceID)
	case <-readCtx.Done():
		return nil, fmt.Errorf("the connection to the workspace's database was not had in %s: %w", settingChangeReadTimeout, readCtx.Err())
	}
}

// listWorkspacesWithin lists the workspaces within settingChangeReadTimeout, whether or not the call looks at its context.
func (r *SettingChangeRepository) listWorkspacesWithin(ctx context.Context) ([]*domain.Workspace, error) {
	listCtx, cancel := context.WithTimeout(ctx, settingChangeReadTimeout)
	defer cancel()
	type listed struct {
		workspaces []*domain.Workspace
		err        error
	}
	got := make(chan listed, 1)
	go func() {
		workspaces, err := r.workspaceRepo.List(listCtx)
		got <- listed{workspaces, err}
	}()
	select {
	case l := <-got:
		return l.workspaces, l.err
	case <-listCtx.Done():
		return nil, fmt.Errorf("the list was not had in %s: %w", settingChangeReadTimeout, listCtx.Err())
	}
}

func readSettingChangeFailures(ctx context.Context, db *sql.DB, source, workspaceID string) ([]domain.SettingChangeFailure, error) {
	rows, err := db.QueryContext(ctx, `SELECT table_name, failures, last_failed_at, last_sqlstate, last_who_kind, last_who, last_which FROM setting_change_failures WHERE failures > 0 ORDER BY table_name`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var failures []domain.SettingChangeFailure
	for rows.Next() {
		failure := domain.SettingChangeFailure{Source: source, WorkspaceID: workspaceID}
		var at time.Time
		if err := rows.Scan(&failure.Table, &failure.Failures, &at, &failure.LastSQLState, &failure.LastWhoKind, &failure.LastWho, &failure.LastWhich); err != nil {
			return nil, err
		}
		// The saves that were refused are counted in a row of their own: "refused:broadcasts".
		if table, refused := strings.CutPrefix(failure.Table, domain.SettingChangeRefusedPrefix); refused {
			failure.Table, failure.Refused = table, true
		}
		failure.LastFailedAt = at.UTC()
		failures = append(failures, failure)
	}
	return failures, rows.Err()
}

// CountRefusal counts a save the record refused, in the database whose table refused it: the system database for the workspaces table, the
// workspace's own for the others. It is a statement of its own, made after the refused save was rolled back (the trigger's own count was rolled
// back with it), with a deadline of its own. A table that is not watched, or a workspace the refusal does not name, is not counted.
func (r *SettingChangeRepository) CountRefusal(ctx context.Context, refusal domain.SettingChangeRefusal) error {
	ctx, cancel := context.WithTimeout(ctx, settingChangeReadTimeout)
	defer cancel()
	var db *sql.DB
	switch {
	case containsString(domain.SettingChangeSystemWhats, refusal.Table):
		db = r.systemDB
	case containsString(domain.SettingChangeWorkspaceWhats, refusal.Table) && refusal.WorkspaceID != "":
		var err error
		if db, err = r.workspaceRepo.GetConnection(ctx, refusal.WorkspaceID); err != nil {
			return fmt.Errorf("failed to count a refused save: %w", err)
		}
	default:
		return fmt.Errorf("a refused save of %q in workspace %q cannot be counted", refusal.Table, refusal.WorkspaceID)
	}
	_, err := db.ExecContext(ctx, `INSERT INTO setting_change_failures (table_name, failures, last_failed_at, last_sqlstate, last_who_kind, last_who, last_which)
		VALUES ($1, 1, now(), $2, $3, left($4, 100), left($5, 200))
		ON CONFLICT (table_name) DO UPDATE
		SET failures = setting_change_failures.failures + 1, last_failed_at = now(), last_sqlstate = EXCLUDED.last_sqlstate,
			last_who_kind = EXCLUDED.last_who_kind, last_who = EXCLUDED.last_who, last_which = EXCLUDED.last_which`,
		domain.SettingChangeRefusedPrefix+refusal.Table, refusal.SQLState, refusal.WhoKind, refusal.Who, refusal.Which)
	if err != nil {
		return fmt.Errorf("failed to count a refused save: %w", err)
	}
	return nil
}

func containsString(list []string, name string) bool {
	for _, item := range list {
		if item == name {
			return true
		}
	}
	return false
}

// Clean deletes the rows older than keepDays from the system database and from every workspace database, through the database's own
// function, which nothing else may delete with. It carries on past a workspace it cannot reach and answers how many rows it deleted.
func (r *SettingChangeRepository) Clean(ctx context.Context, keepDays int) (int64, error) {
	var total int64
	var deleted int64
	if err := r.systemDB.QueryRowContext(ctx, `SELECT clean_setting_changes($1)`, keepDays).Scan(&deleted); err != nil {
		return 0, fmt.Errorf("failed to clean the record of changes of the system database: %w", err)
	}
	total += deleted

	workspaces, err := r.workspaceRepo.List(ctx)
	if err != nil {
		return total, fmt.Errorf("failed to list the workspaces: %w", err)
	}
	var firstErr error
	for _, workspace := range workspaces {
		db, err := r.workspaceRepo.GetConnection(ctx, workspace.ID)
		if err != nil {
			continue
		}
		if err := db.QueryRowContext(ctx, `SELECT clean_setting_changes($1)`, keepDays).Scan(&deleted); err != nil {
			if firstErr == nil {
				firstErr = fmt.Errorf("failed to clean the record of changes of workspace %s: %w", workspace.ID, err)
			}
			continue
		}
		total += deleted
	}
	return total, firstErr
}
