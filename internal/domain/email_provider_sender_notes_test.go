package domain

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The route ("Leaves through") and purpose ("Used for") of a sender are free-text notes the console
// groups its sender table on. They live inside the integrations JSON document, so these tests pin the
// three things that keep that safe: validation, the shape on the wire, and senders stored before the
// fields existed.

const senderID1 = "11111111-1111-4111-8111-111111111111"
const senderID2 = "22222222-2222-4222-8222-222222222222"

func providerWithSenders(senders ...EmailSender) EmailProvider {
	return EmailProvider{
		Kind:               EmailProviderKindSMTP,
		Senders:            senders,
		RateLimitPerMinute: 25,
		SMTP: &SMTPSettings{
			Host:     "smtp.example.com",
			Port:     587,
			Username: "user@example.com",
			Password: "password",
			UseTLS:   true,
		},
	}
}

func TestEmailProviderValidate_SenderRouteAndPurpose(t *testing.T) {
	const passphrase = "test-passphrase"
	multibyte200 := strings.Repeat("é", MaxSenderNoteLength)

	tests := []struct {
		name        string
		sender      EmailSender
		wantErr     string
		wantRoute   string
		wantPurpose string
	}{
		{
			name:   "both absent is valid",
			sender: EmailSender{ID: senderID1, Email: "a@example.com", Name: "A", IsDefault: true},
		},
		{
			name:        "both set are kept",
			sender:      EmailSender{ID: senderID1, Email: "a@example.com", Name: "A", Route: "Postal, mail-dispatch.org", Purpose: "Old-brand domains"},
			wantRoute:   "Postal, mail-dispatch.org",
			wantPurpose: "Old-brand domains",
		},
		{
			name:        "surrounding whitespace is trimmed",
			sender:      EmailSender{ID: senderID1, Email: "a@example.com", Name: "A", Route: "  UniOne EU1\t\n", Purpose: "\n Official domain  "},
			wantRoute:   "UniOne EU1",
			wantPurpose: "Official domain",
		},
		{
			name:   "whitespace only becomes empty",
			sender: EmailSender{ID: senderID1, Email: "a@example.com", Name: "A", Route: "   ", Purpose: "\t"},
		},
		{
			name:        "exactly the limit is valid",
			sender:      EmailSender{ID: senderID1, Email: "a@example.com", Name: "A", Route: strings.Repeat("r", MaxSenderNoteLength), Purpose: strings.Repeat("p", MaxSenderNoteLength)},
			wantRoute:   strings.Repeat("r", MaxSenderNoteLength),
			wantPurpose: strings.Repeat("p", MaxSenderNoteLength),
		},
		{
			name:        "the limit counts characters, not bytes",
			sender:      EmailSender{ID: senderID1, Email: "a@example.com", Name: "A", Route: multibyte200, Purpose: multibyte200},
			wantRoute:   multibyte200,
			wantPurpose: multibyte200,
		},
		{
			name:        "padding past the limit does not count once trimmed",
			sender:      EmailSender{ID: senderID1, Email: "a@example.com", Name: "A", Route: strings.Repeat(" ", 50) + strings.Repeat("r", MaxSenderNoteLength) + strings.Repeat(" ", 50), Purpose: "ok"},
			wantRoute:   strings.Repeat("r", MaxSenderNoteLength),
			wantPurpose: "ok",
		},
		{
			name:    "route over the limit is refused",
			sender:  EmailSender{ID: senderID1, Email: "a@example.com", Name: "A", Route: strings.Repeat("r", MaxSenderNoteLength+1)},
			wantErr: "sender route must be at most 200 characters for sender at index 0",
		},
		{
			name:    "purpose over the limit is refused",
			sender:  EmailSender{ID: senderID1, Email: "a@example.com", Name: "A", Purpose: strings.Repeat("p", MaxSenderNoteLength+1)},
			wantErr: "sender purpose must be at most 200 characters for sender at index 0",
		},
		{
			name:    "multibyte route over the limit is refused",
			sender:  EmailSender{ID: senderID1, Email: "a@example.com", Name: "A", Route: multibyte200 + "é"},
			wantErr: "sender route must be at most 200 characters",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			provider := providerWithSenders(tt.sender)

			err := provider.Validate(passphrase)

			if tt.wantErr != "" {
				require.Error(t, err)
				assert.Contains(t, err.Error(), tt.wantErr)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.wantRoute, provider.Senders[0].Route)
			assert.Equal(t, tt.wantPurpose, provider.Senders[0].Purpose)
		})
	}
}

func TestEmailProviderValidate_SenderNotesErrorNamesTheSender(t *testing.T) {
	provider := providerWithSenders(
		EmailSender{ID: senderID1, Email: "a@example.com", Name: "A", IsDefault: true, Route: "ok"},
		EmailSender{ID: senderID2, Email: "b@example.com", Name: "B", Purpose: strings.Repeat("p", MaxSenderNoteLength+1)},
	)

	err := provider.Validate("test-passphrase")

	require.Error(t, err)
	assert.Contains(t, err.Error(), "sender purpose must be at most 200 characters for sender at index 1")
}

func TestEmailSender_JSONOmitsEmptyRouteAndPurpose(t *testing.T) {
	t.Run("absent when empty", func(t *testing.T) {
		raw, err := json.Marshal(EmailSender{ID: senderID1, Email: "a@example.com", Name: "A", IsDefault: true})
		require.NoError(t, err)

		assert.JSONEq(t, `{"id":"`+senderID1+`","email":"a@example.com","name":"A","is_default":true}`, string(raw))
		assert.NotContains(t, string(raw), "route")
		assert.NotContains(t, string(raw), "purpose")
	})

	t.Run("written when set, under the names the console reads", func(t *testing.T) {
		raw, err := json.Marshal(EmailSender{ID: senderID1, Email: "a@example.com", Name: "A", Route: "Postal", Purpose: "Archive players"})
		require.NoError(t, err)

		var wire map[string]any
		require.NoError(t, json.Unmarshal(raw, &wire))
		assert.Equal(t, "Postal", wire["route"])
		assert.Equal(t, "Archive players", wire["purpose"])
	})

	t.Run("each is omitted on its own", func(t *testing.T) {
		raw, err := json.Marshal(EmailSender{ID: senderID1, Email: "a@example.com", Name: "A", Route: "Postal"})
		require.NoError(t, err)

		assert.Contains(t, string(raw), `"route":"Postal"`)
		assert.NotContains(t, string(raw), "purpose")
	})
}

// A sender stored before the fields existed carries neither key. It has to load, and saving it back
// has to write exactly what was stored, not a sender with two new empty keys.
func TestEmailSender_StoredWithoutNotesLoadsAndSavesUnchanged(t *testing.T) {
	stored := `[{"id":"int-1","name":"Old","type":"email","email_provider":{"kind":"smtp","senders":[` +
		`{"id":"` + senderID1 + `","email":"a@example.com","name":"A","is_default":true},` +
		`{"id":"` + senderID2 + `","email":"b@example.com","name":"B","is_default":false}],` +
		`"rate_limit_per_minute":25},"created_at":"2026-01-01T00:00:00Z","updated_at":"2026-01-01T00:00:00Z"}]`

	var loaded Integrations
	require.NoError(t, loaded.Scan([]byte(stored)))
	require.Len(t, loaded, 1)
	require.Len(t, loaded[0].EmailProvider.Senders, 2)
	for _, sender := range loaded[0].EmailProvider.Senders {
		assert.Empty(t, sender.Route)
		assert.Empty(t, sender.Purpose)
	}

	saved, err := loaded.Value()
	require.NoError(t, err)

	senders := func(document string) any {
		var integrations []map[string]any
		require.NoError(t, json.Unmarshal([]byte(document), &integrations))
		return integrations[0]["email_provider"].(map[string]any)["senders"]
	}
	assert.Equal(t, senders(stored), senders(string(saved.([]byte))))
	assert.NotContains(t, string(saved.([]byte)), "route")
	assert.NotContains(t, string(saved.([]byte)), "purpose")
}

func TestIntegrations_SenderNotesSurviveTheDatabaseDocument(t *testing.T) {
	integrations := Integrations{{
		ID:   "int-1",
		Name: "Mail",
		Type: IntegrationTypeEmail,
		EmailProvider: providerWithSenders(
			EmailSender{ID: senderID1, Email: "promo@example.com", Name: "Promo", IsDefault: true, Route: "UniOne EU1", Purpose: "Official domain"},
			EmailSender{ID: senderID2, Email: "plain@example.com", Name: "Plain"},
		),
	}}

	value, err := integrations.Value()
	require.NoError(t, err)
	var scanned Integrations
	require.NoError(t, scanned.Scan(value.([]byte)))

	got := scanned[0].EmailProvider.Senders
	require.Len(t, got, 2)
	assert.Equal(t, "UniOne EU1", got[0].Route)
	assert.Equal(t, "Official domain", got[0].Purpose)
	assert.Empty(t, got[1].Route)
	assert.Empty(t, got[1].Purpose)
}

// The integration create and update calls decode the provider from the request body, validate it, and
// store what validation left. So the notes have to come through the request, trimmed.
func TestIntegrationRequests_RoundTripSenderNotes(t *testing.T) {
	const passphrase = "test-passphrase"
	body := func(kind string) string {
		return `{"workspace_id":"ws1","name":"Mail",` + kind + `"provider":{"kind":"smtp","rate_limit_per_minute":25,` +
			`"smtp":{"host":"smtp.example.com","port":587,"username":"u","password":"p","use_tls":true},` +
			`"senders":[` +
			`{"id":"` + senderID1 + `","email":"promo@example.com","name":"Promo","is_default":true,"route":"  UniOne EU1 ","purpose":"Official domain"},` +
			`{"id":"` + senderID2 + `","email":"old@example.com","name":"Old"}]}}`
	}

	assertNotes := func(t *testing.T, senders []EmailSender) {
		t.Helper()
		require.Len(t, senders, 2)
		assert.Equal(t, "UniOne EU1", senders[0].Route)
		assert.Equal(t, "Official domain", senders[0].Purpose)
		assert.Empty(t, senders[1].Route)
		assert.Empty(t, senders[1].Purpose)
	}

	t.Run("create", func(t *testing.T) {
		var req CreateIntegrationRequest
		require.NoError(t, json.Unmarshal([]byte(body(`"type":"email",`)), &req))
		require.NoError(t, req.Validate(passphrase))
		assertNotes(t, req.Provider.Senders)
	})

	t.Run("update", func(t *testing.T) {
		var req UpdateIntegrationRequest
		require.NoError(t, json.Unmarshal([]byte(body(`"integration_id":"int-1",`)), &req))
		require.NoError(t, req.Validate(passphrase))
		assertNotes(t, req.Provider.Senders)
	})

	t.Run("an over-long note is refused with the provider error", func(t *testing.T) {
		var req UpdateIntegrationRequest
		tooLong := strings.Repeat("x", MaxSenderNoteLength+1)
		require.NoError(t, json.Unmarshal([]byte(strings.Replace(body(`"integration_id":"int-1",`), "Official domain", tooLong, 1)), &req))

		err := req.Validate(passphrase)

		require.Error(t, err)
		assert.Contains(t, err.Error(), "invalid provider configuration")
		assert.Contains(t, err.Error(), "sender purpose must be at most 200 characters")
	})
}

func TestWorkspaceValidate_TrimsSenderNotesOfStoredIntegrations(t *testing.T) {
	workspace := Workspace{
		ID:   "ws1",
		Name: "Workspace",
		Settings: WorkspaceSettings{
			Timezone:        "UTC",
			DefaultLanguage: "en",
			Languages:       []string{"en"},
		},
		Integrations: Integrations{{
			ID:   "int-1",
			Name: "Mail",
			Type: IntegrationTypeEmail,
			EmailProvider: providerWithSenders(
				EmailSender{ID: senderID1, Email: "a@example.com", Name: "A", IsDefault: true, Route: " Postal ", Purpose: " Archive "},
			),
		}},
	}

	require.NoError(t, workspace.Validate("test-passphrase"))

	assert.Equal(t, "Postal", workspace.Integrations[0].EmailProvider.Senders[0].Route)
	assert.Equal(t, "Archive", workspace.Integrations[0].EmailProvider.Senders[0].Purpose)
}
