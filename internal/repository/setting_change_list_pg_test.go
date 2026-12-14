package repository

import (
	"context"
	"database/sql"
	"fmt"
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

// The failure counts of every database, the cleaning of the old rows, and the secret names written again.
func TestSettingChanges_FailuresCleaningAndTheSecretNames(t *testing.T) {
	r := newSettingChangeRig(t)
	ctx := context.Background()

	failures, err := r.repo.Failures(ctx)
	require.NoError(t, err)
	assert.Empty(t, failures)
	_, err = r.workspace.Exec(`INSERT INTO setting_change_failures (table_name, failures, last_sqlstate) VALUES ('sender_domains', 3, '42P01')`)
	require.NoError(t, err)
	_, err = r.system.Exec(`INSERT INTO setting_change_failures (table_name, failures, last_sqlstate) VALUES ('workspaces', 1, '23505')`)
	require.NoError(t, err)
	failures, err = r.repo.Failures(ctx)
	require.NoError(t, err)
	require.Len(t, failures, 2)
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

	// A name added to the Go list is in force after the rewrite: both databases hold the function the Go code wrote.
	for _, db := range []*sql.DB{r.system, r.workspace} {
		_, err := db.Exec(`CREATE OR REPLACE FUNCTION setting_changes_hidden_key(p_key text) RETURNS boolean LANGUAGE sql IMMUTABLE AS $$ SELECT false $$`)
		require.NoError(t, err)
	}
	require.NoError(t, r.repo.RewriteSecretNames(ctx))
	for _, db := range []*sql.DB{r.system, r.workspace} {
		var hidden, harmless bool
		require.NoError(t, db.QueryRow(`SELECT setting_changes_hidden_key('smtp_username'), setting_changes_hidden_key('colour')`).Scan(&hidden, &harmless))
		assert.True(t, hidden)
		assert.False(t, harmless)
	}
}
