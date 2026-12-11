package service

import (
	"context"
	"encoding/json"
	"strconv"
	"testing"
	"time"

	"github.com/golang/mock/gomock"
	svix "github.com/standard-webhooks/standard-webhooks/libraries/go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/domain/mocks"
	pkgmocks "github.com/Notifuse/notifuse/pkg/mocks"
)

// The before-user-created hook asks the disposable list with the DOMAIN of the new user's address.
// These tests send it a correctly signed webhook (the other hook tests stop at the signature, so
// they never reach the check) and read the answer: a throwaway domain refuses the sign-up, a real
// mailbox provider goes through to the contact upsert.
func TestProcessUserCreatedHook_DisposableList(t *testing.T) {
	const (
		secret      = "whsec_MfKQ9r8GKYqrTwjUPD8ILPZIo2LaLaSw"
		workspaceID = "workspace-123"
		integration = "integration-456"
	)

	run := func(t *testing.T, email string, rejectDisposable bool, expectUpsert bool) error {
		t.Helper()
		ctrl := gomock.NewController(t)
		t.Cleanup(ctrl.Finish)

		workspaceRepo := mocks.NewMockWorkspaceRepository(ctrl)
		contactService := mocks.NewMockContactService(ctrl)
		inboundRepo := mocks.NewMockInboundWebhookEventRepository(ctrl)
		logger := pkgmocks.NewMockLogger(ctrl)
		logger.EXPECT().WithField(gomock.Any(), gomock.Any()).Return(logger).AnyTimes()
		logger.EXPECT().Info(gomock.Any()).AnyTimes()
		logger.EXPECT().Warn(gomock.Any()).AnyTimes()
		logger.EXPECT().Error(gomock.Any()).AnyTimes()

		service := NewSupabaseService(workspaceRepo, nil, contactService, nil, nil, nil, nil, nil, nil, inboundRepo, logger)

		workspaceRepo.EXPECT().GetByID(gomock.Any(), workspaceID).Return(&domain.Workspace{
			ID: workspaceID,
			Integrations: []domain.Integration{{
				ID:   integration,
				Type: domain.IntegrationTypeSupabase,
				SupabaseSettings: &domain.SupabaseIntegrationSettings{
					BeforeUserCreatedHook: domain.SupabaseUserCreatedHookSettings{
						SignatureKey:          secret,
						RejectDisposableEmail: rejectDisposable,
					},
				},
			}},
		}, nil)
		inboundRepo.EXPECT().StoreEvents(gomock.Any(), workspaceID, gomock.Any()).Return(nil).AnyTimes()
		if expectUpsert {
			contactService.EXPECT().UpsertContact(gomock.Any(), workspaceID, gomock.Any()).
				Return(domain.UpsertContactOperation{Action: domain.UpsertContactOperationCreate})
		}
		// No UpsertContact expectation otherwise: a refused sign-up creates no contact.

		payload, err := json.Marshal(domain.SupabaseBeforeUserCreatedWebhook{
			User: domain.SupabaseUser{ID: "user-123", Email: email},
		})
		require.NoError(t, err)

		// A real signature, as Supabase makes it: the check is only reached past this.
		webhook, err := svix.NewWebhook(secret)
		require.NoError(t, err)
		sentAt := time.Now()
		signature, err := webhook.Sign("msg-1", sentAt, payload)
		require.NoError(t, err)

		return service.ProcessUserCreatedHook(context.Background(), workspaceID, integration, payload,
			"msg-1", strconv.FormatInt(sentAt.Unix(), 10), signature)
	}

	t.Run("a throwaway domain is refused", func(t *testing.T) {
		for _, email := range []string{"fan@mailinator.com", "fan@disposable-email.ml", "Fan@MAILINATOR.COM"} {
			err := run(t, email, true, false)

			require.Error(t, err, email)
			assert.Contains(t, err.Error(), "disposable email addresses are not allowed")
		}
	})

	t.Run("a mailbox provider's domain goes through to the contact upsert", func(t *testing.T) {
		for _, email := range []string{"player@gmail.com", "player@outlook.com", "player@bigpond.com", "player@optusnet.com.au"} {
			require.NoError(t, run(t, email, true, true), email)
		}
	})

	t.Run("with the option off a throwaway domain is not refused", func(t *testing.T) {
		require.NoError(t, run(t, "fan@mailinator.com", false, true))
	})
}
