package repository

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"sort"
	"testing"
	"time"

	"github.com/golang/mock/gomock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/internal/database/schema"
	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/domain/mocks"
)

// The route's reading of the record on a real PostgreSQL, from the system database and the workspace's own (docs/setting-changes.md).

type settingChangeRig struct {
	system, workspace *sql.DB
	repo              *SettingChangeRepository
}

func newSettingChangeRig(t *testing.T) *settingChangeRig {
	t.Helper()
	domains, workspaceDB := newSenderDomainPG(t)
	f := newApplyFixture(t, nil)
	installSettingChangeRecord(t, f)
	domains.workspaceRepo.(*mocks.MockWorkspaceRepository).EXPECT().List(gomock.Any()).
		Return([]*domain.Workspace{{ID: senderDomainPGWorkspace}}, nil).AnyTimes()
	return &settingChangeRig{system: f.db, workspace: workspaceDB, repo: NewSettingChangeRepository(f.db, domains.workspaceRepo)}
}

var allWhats = append(append([]string{}, domain.SettingChangeSystemWhats...), domain.SettingChangeWorkspaceWhats...)

func (r *settingChangeRig) insert(t *testing.T, db *sql.DB, workspaceID, what, which string, at time.Time, who string) {
	t.Helper()
	_, err := db.Exec(`INSERT INTO setting_changes (at, workspace_id, what, which, operation, changes, who, who_name, who_kind) VALUES ($1, $2, $3, $4, 'changed', '{"a":{"new":1}}', $5, $5 || '@example.test', 'user')`,
		at, workspaceID, what, which, who)
	require.NoError(t, err)
}

// Both databases make one list, newest first, and a page is told from the last by a cursor: every row is on exactly one page, in the order a
// reader expects, also when rows of the two databases share a moment.
func TestSettingChanges_TheListMergesBothDatabasesAndPages(t *testing.T) {
	r := newSettingChangeRig(t)
	ctx := context.Background()
	base := time.Date(2026, 12, 14, 9, 0, 0, 0, time.UTC)

	type rowKey struct {
		source string
		which  string
	}
	var expected []rowKey
	// 30 rows: every third moment is shared by a system row and two workspace rows, the others hold one row.
	for i := 0; i < 10; i++ {
		at := base.Add(time.Duration(i) * time.Minute)
		r.insert(t, r.system, senderDomainPGWorkspace, "workspaces", fmt.Sprintf("s%d", i), at, "alice")
		r.insert(t, r.workspace, "", "sender_domains", fmt.Sprintf("w%d-a", i), at, "bob")
		r.insert(t, r.workspace, "", "automations", fmt.Sprintf("w%d-b", i), at, "bob")
	}
	// another workspace's row in the system database is never listed
	r.insert(t, r.system, "another-workspace", "workspaces", "other", base, "carol")
	for i := 9; i >= 0; i-- {
		// newest first; at the same moment the workspace's rows before the system's, the greater id first
		expected = append(expected, rowKey{"workspace", fmt.Sprintf("w%d-b", i)}, rowKey{"workspace", fmt.Sprintf("w%d-a", i)}, rowKey{"system", fmt.Sprintf("s%d", i)})
	}

	var got []rowKey
	cursor := ""
	pages := 0
	for {
		page, err := r.repo.List(ctx, domain.ListSettingChangesRequest{WorkspaceID: senderDomainPGWorkspace, Limit: 7, Cursor: cursor}, allWhats)
		require.NoError(t, err)
		require.LessOrEqual(t, len(page.Changes), 7)
		for _, change := range page.Changes {
			got = append(got, rowKey{change.Source, change.Which})
			assert.Equal(t, senderDomainPGWorkspace, change.WorkspaceID, "a row of the workspace's database says whose it is")
		}
		pages++
		require.LessOrEqual(t, pages, 10, "the pages end")
		if page.NextCursor == "" {
			break
		}
		cursor = page.NextCursor
	}
	assert.Equal(t, expected, got)
	assert.Equal(t, 5, pages)

	// the filters
	list := func(mutate func(*domain.ListSettingChangesRequest), whats []string) []string {
		req := domain.ListSettingChangesRequest{WorkspaceID: senderDomainPGWorkspace, Limit: 200}
		mutate(&req)
		page, err := r.repo.List(ctx, req, whats)
		require.NoError(t, err)
		var which []string
		for _, change := range page.Changes {
			which = append(which, change.Which)
		}
		sort.Strings(which)
		return which
	}
	assert.Equal(t, []string{"s0", "s1", "s2", "s3", "s4", "s5", "s6", "s7", "s8", "s9"}, list(func(r *domain.ListSettingChangesRequest) { r.What = "workspaces" }, allWhats))
	assert.Equal(t, []string{"w3-b"}, list(func(r *domain.ListSettingChangesRequest) { r.What = "automations"; r.Which = "w3-b" }, allWhats))
	assert.Len(t, list(func(r *domain.ListSettingChangesRequest) { r.Who = "bob" }, allWhats), 20)
	assert.Len(t, list(func(r *domain.ListSettingChangesRequest) { r.Who = "bob@example.test" }, allWhats), 20, "by the email as well")
	from, to := base.Add(2*time.Minute), base.Add(4*time.Minute)
	assert.Len(t, list(func(r *domain.ListSettingChangesRequest) { r.From = &from; r.To = &to }, allWhats), 6, "from included, to not")
	// a caller who may see only some tables sees only those, whatever it asks
	assert.Len(t, list(func(r *domain.ListSettingChangesRequest) {}, []string{"workspaces", "sender_domains"}), 20)
	assert.Empty(t, list(func(r *domain.ListSettingChangesRequest) { r.What = "automations" }, []string{"workspaces"}))
	assert.Empty(t, list(func(r *domain.ListSettingChangesRequest) {}, nil))
}

// The list with 40,000 rows answers in under 50 ms: by its index, newest first, whatever the filter.
func TestSettingChanges_TheListOf40000RowsIsFast(t *testing.T) {
	r := newSettingChangeRig(t)
	ctx := context.Background()
	for _, db := range []*sql.DB{r.workspace, r.system} {
		workspaceID := ""
		what := "sender_domains"
		if db == r.system {
			workspaceID, what = senderDomainPGWorkspace, "workspaces"
		}
		_, err := db.Exec(`INSERT INTO setting_changes (at, workspace_id, what, which, operation, changes, who, who_name, who_kind)
			SELECT now() - make_interval(secs => g), $1, $2, 'row' || (g % 500), 'changed', '{"daily_cap":{"old":1,"new":2}}', 'user-' || (g % 7), 'user' || (g % 7) || '@example.test', 'user'
			FROM generate_series(1, 20000) AS g`, workspaceID, what)
		require.NoError(t, err)
		_, err = db.Exec(`ANALYZE setting_changes`)
		require.NoError(t, err)
	}
	// the name of the test says how many rows there are: this pins it
	var rows int
	for _, db := range []*sql.DB{r.workspace, r.system} {
		var n int
		require.NoError(t, db.QueryRow(`SELECT count(*) FROM setting_changes`).Scan(&n))
		rows += n
	}
	require.Equal(t, 40000, rows)

	measure := func(name string, req domain.ListSettingChangesRequest) {
		req.WorkspaceID = senderDomainPGWorkspace
		var took []time.Duration
		for i := 0; i < 21; i++ {
			started := time.Now()
			page, err := r.repo.List(ctx, req, allWhats)
			require.NoError(t, err)
			require.NotEmpty(t, page.Changes)
			if i > 0 {
				took = append(took, time.Since(started))
			}
		}
		sort.Slice(took, func(i, j int) bool { return took[i] < took[j] })
		median, slowest := took[len(took)/2], took[len(took)-1]
		t.Logf("LIST %-34s median %12s slowest %12s", name, median, slowest)
		assert.Less(t, median, 50*time.Millisecond, name)
	}
	measure("first page of 200", domain.ListSettingChangesRequest{Limit: 200})
	measure("one table, 50", domain.ListSettingChangesRequest{Limit: 50, What: "sender_domains"})
	measure("one row of a table", domain.ListSettingChangesRequest{Limit: 50, What: "sender_domains", Which: "row42"})
	measure("one user", domain.ListSettingChangesRequest{Limit: 50, Who: "user3@example.test"})
	cursor := domain.SettingChangeCursor{At: time.Now().Add(-5 * time.Hour), Source: domain.SettingChangeSourceWorkspace, ID: 12000}
	measure("a deep page", domain.ListSettingChangesRequest{Limit: 200, Cursor: cursor.Encode()})
}

// The failure counts of every database, and the cleaning of the old rows.
func TestSettingChanges_FailuresAndCleaning(t *testing.T) {
	r := newSettingChangeRig(t)
	ctx := context.Background()

	look, err := r.repo.Failures(ctx)
	require.NoError(t, err)
	assert.Empty(t, look.Failures)
	assert.Empty(t, look.Unreadable)
	_, err = r.workspace.Exec(`INSERT INTO setting_change_failures (table_name, failures, last_sqlstate, last_who_kind, last_who, last_which) VALUES ('sender_domains', 3, '42P01', 'key', 'key-9', 'example.com')`)
	require.NoError(t, err)
	_, err = r.system.Exec(`INSERT INTO setting_change_failures (table_name, failures, last_sqlstate) VALUES ('workspaces', 1, '23505')`)
	require.NoError(t, err)
	look, err = r.repo.Failures(ctx)
	require.NoError(t, err)
	failures := look.Failures
	require.Len(t, failures, 2)
	assert.Equal(t, "key", failures[1].LastWhoKind)
	assert.Equal(t, "key-9", failures[1].LastWho)
	assert.Equal(t, "example.com", failures[1].LastWhich)
	assert.Equal(t, domain.SettingChangeSourceSystem, failures[0].Source)
	assert.Equal(t, "workspaces", failures[0].Table)
	assert.Equal(t, int64(1), failures[0].Failures)
	assert.Equal(t, domain.SettingChangeSourceWorkspace, failures[1].Source)
	assert.Equal(t, senderDomainPGWorkspace, failures[1].WorkspaceID)
	assert.Equal(t, int64(3), failures[1].Failures)
	assert.Equal(t, "42P01", failures[1].LastSQLState)

	old := time.Now().Add(-401 * 24 * time.Hour)
	r.insert(t, r.system, senderDomainPGWorkspace, "workspaces", "old", old, "alice")
	r.insert(t, r.workspace, "", "sender_domains", "old", old, "alice")
	r.insert(t, r.workspace, "", "sender_domains", "new", time.Now().Add(-399*24*time.Hour), "alice")
	deleted, err := r.repo.Clean(ctx, schema.SettingChangeKeepDays)
	require.NoError(t, err)
	assert.Equal(t, int64(2), deleted)
	page, err := r.repo.List(ctx, domain.ListSettingChangesRequest{WorkspaceID: senderDomainPGWorkspace, Limit: 50}, allWhats)
	require.NoError(t, err)
	require.Len(t, page.Changes, 1)
	assert.Equal(t, "new", page.Changes[0].Which)
}

// A workspace id used again: the list shows the rows from the newest "made" row of that id on, and every row when there is none.
func TestSettingChanges_AWorkspaceIdUsedAgainShowsOnlyTheNewOne(t *testing.T) {
	r := newSettingChangeRig(t)
	ctx := context.Background()
	base := time.Date(2026, 12, 14, 9, 0, 0, 0, time.UTC)
	insert := func(workspace, what, which, operation string, at time.Time) {
		_, err := r.system.Exec(`INSERT INTO setting_changes (at, workspace_id, what, which, operation, changes, who, who_kind) VALUES ($1, $2, $3, $4, $5, '{}', 'u', 'user')`,
			at, workspace, what, which, operation)
		require.NoError(t, err)
	}
	list := func() []string {
		page, err := r.repo.List(ctx, domain.ListSettingChangesRequest{WorkspaceID: senderDomainPGWorkspace, Limit: 50}, allWhats)
		require.NoError(t, err)
		var operations []string
		for _, change := range page.Changes {
			operations = append(operations, change.Operation+"@"+change.At.Format("15:04"))
		}
		return operations
	}

	// no "made" row at all (a record that began after the workspace did): every row
	insert(senderDomainPGWorkspace, "workspaces", senderDomainPGWorkspace, "changed", base)
	assert.Equal(t, []string{"changed@09:00"}, list())

	// the first workspace of this id, deleted; a second one made later with the same id
	insert(senderDomainPGWorkspace, "workspaces", senderDomainPGWorkspace, "made", base.Add(time.Minute))
	insert(senderDomainPGWorkspace, "workspaces", senderDomainPGWorkspace, "changed", base.Add(2*time.Minute))
	insert(senderDomainPGWorkspace, "workspaces", senderDomainPGWorkspace, "deleted", base.Add(3*time.Minute))
	insert(senderDomainPGWorkspace, "workspaces", senderDomainPGWorkspace, "made", base.Add(4*time.Minute))
	insert(senderDomainPGWorkspace, "workspaces", senderDomainPGWorkspace, "changed", base.Add(5*time.Minute))
	// another workspace's "made" row never moves this workspace's start
	insert("another-workspace", "workspaces", "another-workspace", "made", base.Add(6*time.Minute))
	assert.Equal(t, []string{"changed@09:05", "made@09:04"}, list(), "only the newest workspace of this id")
}

// One database that cannot be read does not hide the counts of the others: they come back, and the unreadable one is named.
func TestSettingChanges_OneBrokenCountDoesNotHideTheOthers(t *testing.T) {
	r := newSettingChangeRig(t)
	ctx := context.Background()
	_, err := r.workspace.Exec(`INSERT INTO setting_change_failures (table_name, failures, last_sqlstate) VALUES ('sender_domains', 3, '42P01')`)
	require.NoError(t, err)

	closed, err := sql.Open("postgres", os.Getenv("NOTIFUSE_TEST_PG_DSN"))
	require.NoError(t, err)
	require.NoError(t, closed.Close())

	ctrl := gomock.NewController(t)
	t.Cleanup(ctrl.Finish)
	workspaces := mocks.NewMockWorkspaceRepository(ctrl)
	workspaces.EXPECT().List(gomock.Any()).Return([]*domain.Workspace{{ID: "ws-closed"}, {ID: "ws-no-connection"}, {ID: senderDomainPGWorkspace}}, nil)
	workspaces.EXPECT().GetConnection(gomock.Any(), "ws-closed").Return(closed, nil)
	workspaces.EXPECT().GetConnection(gomock.Any(), "ws-no-connection").Return(nil, errors.New("no connection"))
	workspaces.EXPECT().GetConnection(gomock.Any(), senderDomainPGWorkspace).Return(r.workspace, nil)

	look, err := NewSettingChangeRepository(r.system, workspaces).Failures(ctx)
	require.NoError(t, err)
	require.Len(t, look.Failures, 1, "the readable workspace is still counted")
	assert.Equal(t, senderDomainPGWorkspace, look.Failures[0].WorkspaceID)
	assert.Equal(t, int64(3), look.Failures[0].Failures)
	require.Len(t, look.Unreadable, 2)
	assert.Equal(t, "ws-closed", look.Unreadable[0].WorkspaceID)
	assert.Equal(t, "ws-no-connection", look.Unreadable[1].WorkspaceID)
}

// Every counter read has a deadline of its own: a counter that is locked is unreadable after it, and the others are read all the same.
func TestSettingChanges_ALockedCounterDoesNotHoldUpTheOthers(t *testing.T) {
	r := newSettingChangeRig(t)
	ctx := context.Background()
	_, err := r.workspace.Exec(`INSERT INTO setting_change_failures (table_name, failures, last_sqlstate) VALUES ('sender_domains', 2, '42P01')`)
	require.NoError(t, err)

	_, lockedDB := newSenderDomainPG(t)
	holder, err := lockedDB.Begin()
	require.NoError(t, err)
	defer func() { _ = holder.Rollback() }()
	_, err = holder.Exec(`LOCK TABLE setting_change_failures IN ACCESS EXCLUSIVE MODE`)
	require.NoError(t, err)

	ctrl := gomock.NewController(t)
	t.Cleanup(ctrl.Finish)
	workspaces := mocks.NewMockWorkspaceRepository(ctrl)
	workspaces.EXPECT().List(gomock.Any()).Return([]*domain.Workspace{{ID: "ws-locked"}, {ID: senderDomainPGWorkspace}}, nil)
	workspaces.EXPECT().GetConnection(gomock.Any(), "ws-locked").Return(lockedDB, nil)
	workspaces.EXPECT().GetConnection(gomock.Any(), senderDomainPGWorkspace).Return(r.workspace, nil)

	started := time.Now()
	look, err := NewSettingChangeRepository(r.system, workspaces).Failures(ctx)
	require.NoError(t, err)
	assert.Less(t, time.Since(started), 6*time.Second, "the locked counter is waited for 2 seconds, not for as long as it is held")
	require.Len(t, look.Failures, 1, "the other database is read")
	assert.Equal(t, senderDomainPGWorkspace, look.Failures[0].WorkspaceID)
	require.Len(t, look.Unreadable, 1)
	assert.Equal(t, "ws-locked", look.Unreadable[0].WorkspaceID)
	assert.Regexp(t, `deadline|cancel`, look.Unreadable[0].Reason)
}

// F8. A pool that cannot be had in time is skipped and listed as unreadable, the others are read, and a list of workspaces that does not come in
// time is an error of the look and not a wait: neither call looks at its context, as a connection manager that waits on a dead database does not.
func TestSettingChanges_APoolThatBlocksOnCreationDoesNotHoldUpTheLook(t *testing.T) {
	r := newSettingChangeRig(t)
	ctx := context.Background()
	_, err := r.workspace.Exec(`INSERT INTO setting_change_failures (table_name, failures, last_sqlstate) VALUES ('sender_domains', 2, '42P01')`)
	require.NoError(t, err)

	t.Run("a pool that blocks", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		defer ctrl.Finish()
		release := make(chan struct{})
		defer close(release)
		workspaces := mocks.NewMockWorkspaceRepository(ctrl)
		workspaces.EXPECT().List(gomock.Any()).Return([]*domain.Workspace{{ID: "ws-blocked"}, {ID: senderDomainPGWorkspace}}, nil)
		workspaces.EXPECT().GetConnection(gomock.Any(), "ws-blocked").DoAndReturn(func(context.Context, string) (*sql.DB, error) {
			<-release
			return nil, errors.New("too late")
		})
		workspaces.EXPECT().GetConnection(gomock.Any(), senderDomainPGWorkspace).Return(r.workspace, nil)

		started := time.Now()
		look, err := NewSettingChangeRepository(r.system, workspaces).Failures(ctx)
		require.NoError(t, err)
		assert.Less(t, time.Since(started), 6*time.Second)
		require.Len(t, look.Failures, 1, "the other workspace is read")
		assert.Equal(t, senderDomainPGWorkspace, look.Failures[0].WorkspaceID)
		require.Len(t, look.Unreadable, 1)
		assert.Equal(t, "ws-blocked", look.Unreadable[0].WorkspaceID)
		assert.Contains(t, look.Unreadable[0].Reason, "was not had in")
	})

	t.Run("a list of workspaces that blocks", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		defer ctrl.Finish()
		release := make(chan struct{})
		defer close(release)
		workspaces := mocks.NewMockWorkspaceRepository(ctrl)
		workspaces.EXPECT().List(gomock.Any()).DoAndReturn(func(context.Context) ([]*domain.Workspace, error) {
			<-release
			return nil, errors.New("too late")
		})
		started := time.Now()
		look, err := NewSettingChangeRepository(r.system, workspaces).Failures(ctx)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "failed to list the workspaces")
		assert.Less(t, time.Since(started), 6*time.Second)
		require.NotNil(t, look, "what was read of the system database comes back")
	})
}
