package repository

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/internal/domain"
)

// A refused save is counted in the database whose table refused it, in a row of its own that the keeper reads as a refusal: one increment for each
// refusal, with who and which row, and never in the row that counts the changes that went through without their record.
func TestSettingChanges_ARefusedSaveIsCountedInTheDatabaseOfItsTable(t *testing.T) {
	r := newSettingChangeRig(t)
	ctx := context.Background()

	require.NoError(t, r.repo.CountRefusal(ctx, domain.SettingChangeRefusal{Table: "broadcasts", WorkspaceID: senderDomainPGWorkspace, SQLState: "42P01", WhoKind: "key", Who: "key-3", Which: "b1"}))
	require.NoError(t, r.repo.CountRefusal(ctx, domain.SettingChangeRefusal{Table: "broadcasts", WorkspaceID: senderDomainPGWorkspace, SQLState: "55P03", WhoKind: "user", Who: "user-7", Which: "b2"}))
	require.NoError(t, r.repo.CountRefusal(ctx, domain.SettingChangeRefusal{Table: "workspaces", WorkspaceID: senderDomainPGWorkspace, SQLState: "42P01", WhoKind: "user", Who: "user-7", Which: senderDomainPGWorkspace}))

	var tables []string
	rows, err := r.workspace.Query(`SELECT table_name FROM setting_change_failures ORDER BY table_name`)
	require.NoError(t, err)
	for rows.Next() {
		var name string
		require.NoError(t, rows.Scan(&name))
		tables = append(tables, name)
	}
	require.NoError(t, rows.Close())
	assert.Equal(t, []string{"refused:broadcasts"}, tables, "the workspace's own database has the row of the table that refused, and no other")
	var systemTables []string
	rows, err = r.system.Query(`SELECT table_name FROM setting_change_failures ORDER BY table_name`)
	require.NoError(t, err)
	for rows.Next() {
		var name string
		require.NoError(t, rows.Scan(&name))
		systemTables = append(systemTables, name)
	}
	require.NoError(t, rows.Close())
	assert.Equal(t, []string{"refused:workspaces"}, systemTables, "the workspaces table is the system database's")

	look, err := r.repo.Failures(ctx)
	require.NoError(t, err)
	var refusedBroadcasts *domain.SettingChangeFailure
	for i, failure := range look.Failures {
		if failure.Refused && failure.Table == "broadcasts" {
			refusedBroadcasts = &look.Failures[i]
		}
	}
	require.NotNil(t, refusedBroadcasts, "%v", look.Failures)
	assert.Equal(t, int64(2), refusedBroadcasts.Failures, "one increment for each refusal")
	assert.Equal(t, domain.SettingChangeSourceWorkspace, refusedBroadcasts.Source)
	assert.Equal(t, "55P03", refusedBroadcasts.LastSQLState)
	assert.Equal(t, "user", refusedBroadcasts.LastWhoKind)
	assert.Equal(t, "user-7", refusedBroadcasts.LastWho)
	assert.Equal(t, "b2", refusedBroadcasts.LastWhich)

	// what cannot be counted is an error, and counts nothing: a table that is not watched, a workspace table with no workspace
	assert.Error(t, r.repo.CountRefusal(ctx, domain.SettingChangeRefusal{Table: "contacts", WorkspaceID: senderDomainPGWorkspace}))
	assert.Error(t, r.repo.CountRefusal(ctx, domain.SettingChangeRefusal{Table: "broadcasts"}))
}
