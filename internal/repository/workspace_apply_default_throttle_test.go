package repository

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Applying the default throttle to every email integration rewrites the integrations array
// from a workspace the service read a moment earlier. A slowdown the CRM sync sets in that
// moment is in the database and not in the copy the service holds; the write must keep it.
// This is the same locked Update path the integration form uses, and the test runs the real
// change the service makes through it.
func TestWorkspaceRepository_Update_AfterApplyingTheDefaultThrottle_KeepsTheStoredSlowdowns(t *testing.T) {
	ctx := context.Background()
	future := time.Date(2999, 1, 1, 0, 0, 0, 0, time.UTC)
	gmail := domain.DestinationSlowdown{Group: domain.DestinationGroupGmail, Factor: 0.5, Until: future, Reason: "421 4.7.28"}
	yahoo := domain.DestinationSlowdown{Group: domain.DestinationGroupYahoo, Factor: 0.2, Until: future, Reason: "set while the apply ran"}

	emailIntegration := func(id string, rate int, slowdowns ...domain.DestinationSlowdown) domain.Integration {
		return domain.Integration{
			ID: id, Name: id, Type: domain.IntegrationTypeEmail,
			EmailProvider: domain.EmailProvider{
				Kind:                 domain.EmailProviderKindSMTP,
				SMTP:                 &domain.SMTPSettings{Host: "smtp.example.com", Port: 587},
				Senders:              []domain.EmailSender{{ID: "sender-" + id, Email: id + "@example.com", Name: id, IsDefault: true}},
				RateLimitPerMinute:   rate,
				DestinationSlowdowns: slowdowns,
			},
		}
	}

	// The workspace as the service read it: a has the gmail slowdown, b has none.
	workspace := &domain.Workspace{
		ID: "ws-1", Name: "Acme",
		Settings:     domain.WorkspaceSettings{Timezone: "UTC", SecretKey: "supersecret"},
		Integrations: domain.Integrations{emailIntegration("a", 25, gmail), emailIntegration("b", 100)},
	}
	// The database as it is by the time of the write: yahoo was added to a, and b got one.
	stored, err := json.Marshal([]domain.Integration{emailIntegration("a", 25, gmail, yahoo), emailIntegration("b", 100, gmail)})
	require.NoError(t, err)

	changed := workspace.ApplyDefaultIntegrationThrottle(domain.DefaultSendingRules().DefaultIntegrationThrottle)
	require.Equal(t, []string{"a", "b"}, changed)

	repo, mock := newSESPatchRepo(t)
	repo.secretKey = "secret-key"
	var written []byte
	expectWorkspaceLock(mock, "ws-1", string(stored))
	mock.ExpectExec(`UPDATE workspaces\s+SET name = \$1, settings = \$2, integrations = \$3, updated_at = \$4\s+WHERE id = \$5`).
		WithArgs("Acme", sqlmock.AnyArg(), capturedJSON{&written}, sqlmock.AnyArg(), "ws-1").
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()

	require.NoError(t, repo.Update(ctx, workspace))
	require.NoError(t, mock.ExpectationsWereMet())

	var persisted []domain.Integration
	require.NoError(t, json.Unmarshal(written, &persisted))
	require.Len(t, persisted, 2)
	for _, integration := range persisted {
		assert.Equal(t, 6, integration.EmailProvider.RateLimitPerMinute, integration.ID)
		require.NotNil(t, integration.EmailProvider.Throttle, integration.ID)
		assert.Equal(t, domain.DefaultSendingRules().DefaultIntegrationThrottle.Throttle, *integration.EmailProvider.Throttle, integration.ID)
		assert.Equal(t, "sender-"+integration.ID, integration.EmailProvider.Senders[0].ID, "the senders are not touched")
	}
	assert.Equal(t, []domain.DestinationSlowdown{gmail, yahoo}, persisted[0].EmailProvider.DestinationSlowdowns,
		"the slowdown set while the apply ran is not lost")
	assert.Equal(t, []domain.DestinationSlowdown{gmail}, persisted[1].EmailProvider.DestinationSlowdowns)
}
