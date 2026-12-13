package service

// The switches of the email validation settings through the real save, with a real request
// body: a JSON save that leaves hotmail, others, special_answer_exists, special_answer_text or
// enabled out keeps the stored value, and what it names is what is stored.

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/golang/mock/gomock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// switchStored is a workspace whose probe is on and whose mail-server way is fully switched on.
func switchStored() *domain.Workspace {
	return &domain.Workspace{ID: "ws1", Integrations: []domain.Integration{{
		ID: "ev1", Name: "Email validation", Type: domain.IntegrationTypeEmailValidation,
		EmailValidationSettings: &domain.EmailValidationSettings{
			EndpointURL: "https://old.test", AccessClientID: "id.access", EncryptedAccessClientSecret: "encrypted-existing", Enabled: true,
			MicrosoftMailServer: &domain.EmailValidationMicrosoftMailServer{
				Hotmail: true, Others: true, SpecialAnswerExists: true, SpecialAnswerText: "a text of my own", ChecksPerMinute: 3,
			},
		},
	}}}
}

// saveBodyFromJSON decodes a real request body, the way the handler does, and runs the save.
func saveBodyFromJSON(t *testing.T, body string) (*domain.EmailValidationSettings, error) {
	t.Helper()
	svc, repo, auth := newWorkspaceServiceForEmailValidation(t)
	asOwner(auth)
	repo.EXPECT().GetByID(gomock.Any(), "ws1").Return(switchStored(), nil)
	var got *domain.EmailValidationSettings
	repo.EXPECT().Update(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, ws *domain.Workspace) error {
		got = ws.Integrations[0].EmailValidationSettings
		return nil
	}).AnyTimes()
	var req domain.UpdateIntegrationRequest
	require.NoError(t, json.Unmarshal([]byte(body), &req))
	err := svc.UpdateIntegration(context.Background(), req)
	return got, err
}

// The case itself: a body that names only a number of the mail-server way. Hotmail stays on,
// the others and the special answer stay on, the stored words stay, and the number is saved.
func TestWorkspaceService_UpdateEmailValidationIntegration_ABodyThatNamesOnlyANumber(t *testing.T) {
	got, err := saveBodyFromJSON(t, `{"workspace_id":"ws1","integration_id":"ev1","name":"Email validation",`+
		`"email_validation_settings":{"endpoint_url":"https://old.test","access_client_id":"id.access",`+
		`"microsoft_mail_server":{"first_rest_hours":6}}}`)
	require.NoError(t, err)
	assert.True(t, got.Enabled, "enabled left out on an update keeps it on")
	require.NotNil(t, got.MicrosoftMailServer)
	assert.True(t, got.MicrosoftMailServer.Hotmail, "hotmail is still on")
	assert.True(t, got.MicrosoftMailServer.Others)
	assert.True(t, got.MicrosoftMailServer.SpecialAnswerExists)
	assert.Equal(t, "a text of my own", got.MicrosoftMailServer.SpecialAnswerText)
	assert.Equal(t, 6, got.MicrosoftMailServer.FirstRestHours, "the number is saved")
	assert.Equal(t, 3, got.MicrosoftMailServer.ChecksPerMinute, "a number left out keeps the stored one")
}

// False sent is a value: a body that names the switches switches them off, and one that names
// enabled switches the probe off.
func TestWorkspaceService_UpdateEmailValidationIntegration_FalseSentIsAValue(t *testing.T) {
	got, err := saveBodyFromJSON(t, `{"workspace_id":"ws1","integration_id":"ev1","name":"Email validation",`+
		`"email_validation_settings":{"endpoint_url":"https://old.test","access_client_id":"id.access","enabled":false,`+
		`"microsoft_mail_server":{"hotmail":false,"others":false,"special_answer_exists":false,"special_answer_text":""}}}`)
	require.NoError(t, err)
	assert.False(t, got.Enabled)
	assert.False(t, got.MicrosoftMailServer.Hotmail)
	assert.False(t, got.MicrosoftMailServer.Others)
	assert.False(t, got.MicrosoftMailServer.SpecialAnswerExists)
	assert.Equal(t, "", got.MicrosoftMailServer.SpecialAnswerText, "empty is the standard text")
}

// A body that sends only special_answer_exists false, while others is stored on, is refused with
// the sentence there is, and nothing is written.
func TestWorkspaceService_UpdateEmailValidationIntegration_OnlySpecialAnswerOffIsRefused(t *testing.T) {
	got, err := saveBodyFromJSON(t, `{"workspace_id":"ws1","integration_id":"ev1","name":"Email validation",`+
		`"email_validation_settings":{"endpoint_url":"https://old.test","access_client_id":"id.access",`+
		`"microsoft_mail_server":{"special_answer_exists":false}}}`)
	require.Error(t, err)
	assert.Contains(t, err.Error(), domain.EmailValidationOthersNeedSpecialMessage)
	assert.Nil(t, got, "nothing was written")
}

// A null settings block is no settings block: everything stored stays, as with a body that
// carries no key at all.
func TestWorkspaceService_UpdateEmailValidationIntegration_ANullSettingsBlockIsNoSettings(t *testing.T) {
	got, err := saveBodyFromJSON(t, `{"workspace_id":"ws1","integration_id":"ev1","name":"Renamed","email_validation_settings":null}`)
	require.NoError(t, err)
	assert.True(t, got.Enabled)
	assert.True(t, got.MicrosoftMailServer.Hotmail, "the stored switches stand")
	assert.Equal(t, "a text of my own", got.MicrosoftMailServer.SpecialAnswerText)
}
