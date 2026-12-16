package repository

import (
	"context"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"regexp"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Update writes the whole integrations array, from a workspace its caller read some time ago.
// The destination slowdowns are not its to write: the slowdown API sets them in between, and
// the copy that was read does not hold what it set. Update reads the stored ones under the
// lock of the row it writes and keeps them.

// capturedJSON is a statement argument that keeps the document it is given.
type capturedJSON struct{ document *[]byte }

func (c capturedJSON) Match(value driver.Value) bool {
	raw, ok := value.([]byte)
	if !ok {
		return false
	}
	*c.document = raw
	return true
}

// writtenSlowdowns reads the slowdowns of each integration out of the integrations document
// Update wrote.
func writtenSlowdowns(t *testing.T, document []byte) map[string][]domain.DestinationSlowdown {
	t.Helper()
	var integrations []struct {
		ID            string `json:"id"`
		EmailProvider struct {
			DestinationSlowdowns []domain.DestinationSlowdown `json:"destination_slowdowns"`
		} `json:"email_provider"`
	}
	require.NoError(t, json.Unmarshal(document, &integrations))
	written := map[string][]domain.DestinationSlowdown{}
	for _, integration := range integrations {
		written[integration.ID] = integration.EmailProvider.DestinationSlowdowns
	}
	return written
}

func TestWorkspaceRepository_Update_KeepsTheStoredDestinationSlowdowns(t *testing.T) {
	ctx := context.Background()
	future := time.Date(2999, 1, 1, 0, 0, 0, 0, time.UTC)
	past := time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC)
	gmail := domain.DestinationSlowdown{Group: domain.DestinationGroupGmail, Factor: 0.5, Until: future, Reason: "421 4.7.28"}
	yahoo := domain.DestinationSlowdown{Group: domain.DestinationGroupYahoo, Factor: 0.2, Until: future, Reason: "set since"}
	apple := domain.DestinationSlowdown{Group: domain.DestinationGroupApple, Factor: 0.1, Until: future, Reason: "planted"}
	ended := domain.DestinationSlowdown{Group: domain.DestinationGroupOther, Factor: 0.3, Until: past}

	emailIntegration := func(id string, slowdowns ...domain.DestinationSlowdown) domain.Integration {
		return domain.Integration{
			ID: id, Name: id, Type: domain.IntegrationTypeEmail,
			EmailProvider: domain.EmailProvider{
				Kind:                 domain.EmailProviderKindSMTP,
				SMTP:                 &domain.SMTPSettings{Host: "smtp.example.com", Port: 587},
				DestinationSlowdowns: slowdowns,
			},
		}
	}
	// stored is the integrations column as the database holds it.
	stored := func(t *testing.T, integrations ...domain.Integration) string {
		t.Helper()
		raw, err := json.Marshal(integrations)
		require.NoError(t, err)
		return string(raw)
	}
	workspaceOf := func(integrations ...domain.Integration) *domain.Workspace {
		return &domain.Workspace{
			ID: "ws-1", Name: "Acme",
			Settings:     domain.WorkspaceSettings{Timezone: "UTC", SecretKey: "supersecret"},
			Integrations: integrations,
		}
	}
	// update runs Update against a database that holds storedIntegrations, and returns what it
	// wrote.
	update := func(t *testing.T, workspace *domain.Workspace, storedIntegrations string) map[string][]domain.DestinationSlowdown {
		t.Helper()
		repo, mock := newSESPatchRepo(t)
		repo.secretKey = "secret-key"
		var written []byte
		expectWorkspaceLock(mock, "ws-1", storedIntegrations)
		expectChangeWho(mock)
		mock.ExpectExec(`UPDATE workspaces\s+SET name = \$1, settings = CASE .+ END, integrations = \$3, updated_at = \$4\s+WHERE id = \$5`).
			WithArgs("Acme", sqlmock.AnyArg(), capturedJSON{&written}, sqlmock.AnyArg(), "ws-1").
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectCommit()

		require.NoError(t, repo.Update(ctx, workspace))
		require.NoError(t, mock.ExpectationsWereMet())
		return writtenSlowdowns(t, written)
	}

	t.Run("a slowdown set after the workspace was read is not lost", func(t *testing.T) {
		// The caller read intg-1 with the gmail slowdown. The slowdown API added yahoo's since.
		workspace := workspaceOf(emailIntegration("intg-1", gmail))

		written := update(t, workspace, stored(t, emailIntegration("intg-1", gmail, yahoo)))

		assert.Equal(t, []domain.DestinationSlowdown{gmail, yahoo}, written["intg-1"])
		assert.Equal(t, []domain.DestinationSlowdown{gmail, yahoo}, workspace.Integrations[0].EmailProvider.DestinationSlowdowns,
			"the workspace the caller holds ends as stored")
	})

	t.Run("a slowdown cleared after the workspace was read does not come back", func(t *testing.T) {
		workspace := workspaceOf(emailIntegration("intg-1", gmail))

		written := update(t, workspace, stored(t, emailIntegration("intg-1")))

		assert.Empty(t, written["intg-1"])
		assert.Empty(t, workspace.Integrations[0].EmailProvider.DestinationSlowdowns)
	})

	t.Run("a workspace that carries no slowdowns still gets the stored ones", func(t *testing.T) {
		workspace := workspaceOf(emailIntegration("intg-1"))

		written := update(t, workspace, stored(t, emailIntegration("intg-1", gmail)))

		assert.Equal(t, []domain.DestinationSlowdown{gmail}, written["intg-1"])
	})

	t.Run("slowdowns the workspace carries of its own are not written", func(t *testing.T) {
		workspace := workspaceOf(emailIntegration("intg-1", apple))

		written := update(t, workspace, stored(t, emailIntegration("intg-1", gmail)))

		assert.Equal(t, []domain.DestinationSlowdown{gmail}, written["intg-1"])
	})

	t.Run("a slowdown that has ended is dropped as the row is saved", func(t *testing.T) {
		workspace := workspaceOf(emailIntegration("intg-1", ended))

		written := update(t, workspace, stored(t, emailIntegration("intg-1", gmail, ended)))

		assert.Equal(t, []domain.DestinationSlowdown{gmail}, written["intg-1"])
	})

	t.Run("each integration keeps its own", func(t *testing.T) {
		workspace := workspaceOf(emailIntegration("intg-1"), emailIntegration("intg-2"), emailIntegration("intg-3", apple))

		written := update(t, workspace, stored(t,
			emailIntegration("intg-1", gmail), emailIntegration("intg-2", yahoo), emailIntegration("intg-3")))

		assert.Equal(t, []domain.DestinationSlowdown{gmail}, written["intg-1"])
		assert.Equal(t, []domain.DestinationSlowdown{yahoo}, written["intg-2"])
		assert.Empty(t, written["intg-3"])
	})

	t.Run("an integration the database does not hold yet starts with none", func(t *testing.T) {
		workspace := workspaceOf(emailIntegration("intg-1", gmail), emailIntegration("new", apple))

		written := update(t, workspace, stored(t, emailIntegration("intg-1", gmail)))

		assert.Equal(t, []domain.DestinationSlowdown{gmail}, written["intg-1"])
		assert.Empty(t, written["new"])
	})

	t.Run("an integration that was deleted since is not brought back by its slowdowns", func(t *testing.T) {
		workspace := workspaceOf(emailIntegration("intg-1"))

		written := update(t, workspace, stored(t, emailIntegration("intg-1"), emailIntegration("gone", gmail)))

		assert.Len(t, written, 1)
		assert.Contains(t, written, "intg-1")
	})

	t.Run("an integration that is not an email provider is left as it is", func(t *testing.T) {
		llm := domain.Integration{ID: "llm", Name: "LLM", Type: domain.IntegrationTypeLLM}
		workspace := workspaceOf(llm, emailIntegration("intg-1"))

		written := update(t, workspace, stored(t, llm, emailIntegration("intg-1", gmail)))

		assert.Empty(t, written["llm"])
		assert.Equal(t, []domain.DestinationSlowdown{gmail}, written["intg-1"])
	})

	t.Run("a workspace with no slowdowns anywhere is written as it was marshalled", func(t *testing.T) {
		repo, mock := newSESPatchRepo(t)
		repo.secretKey = "secret-key"
		workspace := workspaceOf(emailIntegration("intg-1"))
		expected, err := json.Marshal(workspace.Integrations)
		require.NoError(t, err)
		var written []byte
		expectWorkspaceLock(mock, "ws-1", stored(t, emailIntegration("intg-1")))
		expectChangeWho(mock)
		mock.ExpectExec(`UPDATE workspaces`).
			WithArgs("Acme", sqlmock.AnyArg(), capturedJSON{&written}, sqlmock.AnyArg(), "ws-1").
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectCommit()

		require.NoError(t, repo.Update(ctx, workspace))

		assert.NotContains(t, string(written), "destination_slowdowns")
		assert.JSONEq(t, string(expected), string(written))
	})

	t.Run("the stored integrations are read before anything is written, and nothing is written when they cannot be read", func(t *testing.T) {
		repo, mock := newSESPatchRepo(t)
		repo.secretKey = "secret-key"
		expectWorkspaceLock(mock, "ws-1", `not json`)
		mock.ExpectRollback()

		err := repo.Update(ctx, workspaceOf(emailIntegration("intg-1", gmail)))

		assert.ErrorContains(t, err, "failed to decode stored integrations")
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("a transaction that cannot begin writes nothing", func(t *testing.T) {
		repo, mock := newSESPatchRepo(t)
		repo.secretKey = "secret-key"
		sentinel := errors.New("no connection")
		mock.ExpectBegin().WillReturnError(sentinel)

		err := repo.Update(ctx, workspaceOf(emailIntegration("intg-1")))

		assert.ErrorIs(t, err, sentinel)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("a commit that fails is reported", func(t *testing.T) {
		repo, mock := newSESPatchRepo(t)
		repo.secretKey = "secret-key"
		expectWorkspaceLock(mock, "ws-1", "[]")
		expectChangeWho(mock)
		mock.ExpectExec(regexp.QuoteMeta(`UPDATE workspaces`)).WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectCommit().WillReturnError(errors.New("commit failed"))

		err := repo.Update(ctx, workspaceOf(emailIntegration("intg-1")))

		assert.ErrorContains(t, err, "failed to commit workspace update")
	})
}

// The integrations column is nullable, and a workspace that never had an integration holds SQL
// NULL there. Loading such a row works (it has no integrations), so saving it has to as well.
func TestWorkspaceRepository_Update_WorkspaceWithNullIntegrations(t *testing.T) {
	ctx := context.Background()

	// expectNullLock is the locked read of a row whose integrations column is SQL NULL.
	expectNullLock := func(mock sqlmock.Sqlmock) {
		mock.ExpectBegin()
		mock.ExpectQuery(`SELECT integrations FROM workspaces WHERE id = \$1 FOR UPDATE`).
			WithArgs("ws-1").
			WillReturnRows(sqlmock.NewRows([]string{"integrations"}).AddRow(nil))
	}
	workspaceOf := func(integrations ...domain.Integration) *domain.Workspace {
		return &domain.Workspace{
			ID: "ws-1", Name: "Acme",
			Settings:     domain.WorkspaceSettings{Timezone: "UTC", SecretKey: "supersecret"},
			Integrations: integrations,
		}
	}

	t.Run("a rename saves, and the workspace keeps having no integrations", func(t *testing.T) {
		repo, mock := newSESPatchRepo(t)
		repo.secretKey = "secret-key"
		var written []byte
		expectNullLock(mock)
		expectChangeWho(mock)
		mock.ExpectExec(`UPDATE workspaces\s+SET name = \$1, settings = CASE .+ END, integrations = \$3, updated_at = \$4\s+WHERE id = \$5`).
			WithArgs("Acme", sqlmock.AnyArg(), capturedJSON{&written}, sqlmock.AnyArg(), "ws-1").
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectCommit()

		workspace := workspaceOf()
		require.NoError(t, repo.Update(ctx, workspace))

		require.NoError(t, mock.ExpectationsWereMet())
		assert.Empty(t, workspace.Integrations)
	})

	t.Run("the first integration of the workspace is saved, without slowdowns", func(t *testing.T) {
		repo, mock := newSESPatchRepo(t)
		repo.secretKey = "secret-key"
		var written []byte
		expectNullLock(mock)
		expectChangeWho(mock)
		mock.ExpectExec(`UPDATE workspaces`).
			WithArgs("Acme", sqlmock.AnyArg(), capturedJSON{&written}, sqlmock.AnyArg(), "ws-1").
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectCommit()
		workspace := workspaceOf(domain.Integration{
			ID: "intg-1", Name: "intg-1", Type: domain.IntegrationTypeEmail,
			EmailProvider: domain.EmailProvider{
				Kind: domain.EmailProviderKindSMTP,
				SMTP: &domain.SMTPSettings{Host: "smtp.example.com", Port: 587},
				// Carried by the caller and never stored: nothing stored means nothing to keep.
				DestinationSlowdowns: []domain.DestinationSlowdown{{Group: domain.DestinationGroupGmail, Factor: 0.5, Until: time.Date(2999, 1, 1, 0, 0, 0, 0, time.UTC)}},
			},
		})

		require.NoError(t, repo.Update(ctx, workspace))

		require.NoError(t, mock.ExpectationsWereMet())
		assert.Equal(t, map[string][]domain.DestinationSlowdown{"intg-1": nil}, writtenSlowdowns(t, written))
		assert.Empty(t, workspace.Integrations[0].EmailProvider.DestinationSlowdowns)
	})

	t.Run("a JSON null is no integrations either", func(t *testing.T) {
		repo, mock := newSESPatchRepo(t)
		repo.secretKey = "secret-key"
		expectWorkspaceLock(mock, "ws-1", "null")
		expectChangeWho(mock)
		mock.ExpectExec(`UPDATE workspaces`).WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectCommit()

		require.NoError(t, repo.Update(ctx, workspaceOf()))
		require.NoError(t, mock.ExpectationsWereMet())
	})
}

// A slowdown set for an integration of a workspace whose integrations column is NULL finds no
// integration: the same answer as for any integration that is not there, not a decode error.
func TestWorkspaceRepository_UpdateIntegrationDestinationSlowdowns_NullIntegrations(t *testing.T) {
	repo, mock := newSESPatchRepo(t)
	mock.ExpectBegin()
	mock.ExpectQuery(`SELECT integrations FROM workspaces WHERE id = \$1 FOR UPDATE`).
		WithArgs("ws-1").
		WillReturnRows(sqlmock.NewRows([]string{"integrations"}).AddRow(nil))
	mock.ExpectRollback()

	_, err := repo.UpdateIntegrationDestinationSlowdowns(context.Background(), "ws-1", "intg-1",
		func([]domain.DestinationSlowdown) ([]domain.DestinationSlowdown, error) {
			t.Fatal("the change must not run")
			return nil, nil
		})

	assert.ErrorIs(t, err, domain.ErrIntegrationNotFound)
	require.NoError(t, mock.ExpectationsWereMet())
}
