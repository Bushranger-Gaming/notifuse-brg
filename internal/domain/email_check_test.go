package domain

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParseEmailCheckMode(t *testing.T) {
	for _, tc := range []struct {
		in   string
		want EmailCheckMode
	}{
		{"", EmailCheckEnforce},
		{"  ", EmailCheckEnforce},
		{"mark_only", EmailCheckMarkOnly},
		{" mark_only ", EmailCheckMarkOnly},
	} {
		got, err := ParseEmailCheckMode(tc.in)
		require.NoError(t, err, tc.in)
		assert.Equal(t, tc.want, got, tc.in)
	}

	for _, bad := range []string{"enforce", "MARK_ONLY", "off", "true"} {
		_, err := ParseEmailCheckMode(bad)
		require.Error(t, err, bad)
		assert.Contains(t, err.Error(), "mark_only")
	}
}

func TestLiftEmailSuppressionRequest_Validate(t *testing.T) {
	t.Run("normalizes the address and trims the reason", func(t *testing.T) {
		req := LiftEmailSuppressionRequest{WorkspaceID: "ws1", Email: "  Player@Example.COM ", Reason: "  fixed their mailbox  "}
		workspaceID, email, reason, err := req.Validate()
		require.NoError(t, err)
		assert.Equal(t, "ws1", workspaceID)
		assert.Equal(t, "player@example.com", email)
		assert.Equal(t, "fixed their mailbox", reason)
	})

	for name, req := range map[string]LiftEmailSuppressionRequest{
		"no workspace":      {Email: "a@example.com", Reason: "why"},
		"no email":          {WorkspaceID: "ws1", Reason: "why"},
		"no at sign":        {WorkspaceID: "ws1", Email: "example.com", Reason: "why"},
		"two at signs":      {WorkspaceID: "ws1", Email: "a@b@example.com", Reason: "why"},
		"no reason":         {WorkspaceID: "ws1", Email: "a@example.com"},
		"blank reason":      {WorkspaceID: "ws1", Email: "a@example.com", Reason: "   "},
		"reason too long":   {WorkspaceID: "ws1", Email: "a@example.com", Reason: strings.Repeat("x", MaxLiftReasonLen+1)},
		"reason in a field": {WorkspaceID: "ws1", Email: "", Reason: "a@example.com"},
	} {
		t.Run(name, func(t *testing.T) {
			_, _, _, err := req.Validate()
			assert.Error(t, err)
		})
	}

	t.Run("a reason of exactly the limit is taken", func(t *testing.T) {
		req := LiftEmailSuppressionRequest{WorkspaceID: "ws1", Email: "a@example.com", Reason: strings.Repeat("é", MaxLiftReasonLen)}
		_, _, _, err := req.Validate()
		assert.NoError(t, err, "the limit counts characters, not bytes")
	})
}

func TestSuppressContactListsRequest_Meta(t *testing.T) {
	t.Run("a call with neither field has no meta, so it reaches the repository as it always did", func(t *testing.T) {
		req := SuppressContactListsRequest{WorkspaceID: "ws1"}
		meta, err := req.Meta()
		require.NoError(t, err)
		assert.Empty(t, meta)
	})

	t.Run("the source and the date are carried, the date in UTC", func(t *testing.T) {
		seen := time.Date(2026, 11, 2, 18, 30, 0, 0, time.FixedZone("AEDT", 11*3600))
		req := SuppressContactListsRequest{Source: " bounce_sync ", SeenAt: &seen}
		meta, err := req.Meta()
		require.NoError(t, err)
		require.Len(t, meta, 1)
		assert.Equal(t, "bounce_sync", meta[0].Source)
		assert.True(t, seen.Equal(meta[0].SeenAt), "the same instant")
		assert.Equal(t, time.UTC, meta[0].SeenAt.Location())
	})

	t.Run("a source alone leaves the date to the repository", func(t *testing.T) {
		req := SuppressContactListsRequest{Source: "unione_validation"}
		meta, err := req.Meta()
		require.NoError(t, err)
		require.Len(t, meta, 1)
		assert.True(t, meta[0].SeenAt.IsZero())
	})

	t.Run("a source that is too long is refused", func(t *testing.T) {
		req := SuppressContactListsRequest{Source: strings.Repeat("s", MaxSuppressionSourceLen+1)}
		_, err := req.Meta()
		assert.Error(t, err)
	})

	t.Run("it reads from JSON", func(t *testing.T) {
		var req SuppressContactListsRequest
		require.NoError(t, json.Unmarshal([]byte(`{"workspace_id":"w","emails":["a@b.com"],"status":"bounced","source":"bounce_sync","seen_at":"2026-11-02T08:30:00Z"}`), &req))
		meta, err := req.Meta()
		require.NoError(t, err)
		require.Len(t, meta, 1)
		assert.Equal(t, time.Date(2026, 11, 2, 8, 30, 0, 0, time.UTC), meta[0].SeenAt)
	})
}

// A row whose address itself fails to parse keeps the address in the placeholder the import
// receives, so the address check can name it in the rejected rows. A row that fails for another
// reason keeps nothing: storing a contact with only its email would drop the rest of the row.
func TestBatchImportContactsRequest_Validate_KeepsTheAddressOfARowWhoseAddressIsTheFault(t *testing.T) {
	req := BatchImportContactsRequest{
		WorkspaceID: "ws1",
		Contacts: json.RawMessage(`[
			{"email": "ok@example.com"},
			{"email": "  Not An Address  "},
			{"email": "fine@example.com", "created_at": "not a date"},
			{"first_name": "No email at all"},
			{"email": ""}
		]`),
	}

	contacts, workspaceID, err := req.Validate()

	require.NoError(t, err)
	assert.Equal(t, "ws1", workspaceID)
	require.Len(t, contacts, 5, "positions are kept, so a row number is the position in the request")
	assert.Equal(t, "ok@example.com", contacts[0].Email)
	assert.Equal(t, "not an address", contacts[1].Email, "the unparseable address is kept, lower-cased and trimmed")
	assert.Equal(t, "", contacts[2].Email, "a row that failed for another field is not stored under its email")
	assert.Equal(t, "", contacts[3].Email)
	assert.Equal(t, "", contacts[4].Email)
}

func TestBatchImportContactsResponse_AnswersWithAnArrayOfRejectedRows(t *testing.T) {
	body, err := json.Marshal(&BatchImportContactsResponse{
		Operations: []*UpsertContactOperation{},
		Rejected:   []RejectedContact{{Row: 3, Email: "a@gmial.com", ReasonCode: "typo_domain", Reason: "r", Suggestion: "a@gmail.com"}},
	})
	require.NoError(t, err)
	assert.JSONEq(t, `{"operations":[],"rejected":[{"row":3,"email":"a@gmial.com","reason_code":"typo_domain","reason":"r","suggestion":"a@gmail.com"}]}`, string(body))

	// Every key of a rejected row is always present, an empty suggestion included.
	body, err = json.Marshal(RejectedContact{Row: 1, Email: "x@mailinator.com", ReasonCode: "disposable", Reason: "r"})
	require.NoError(t, err)
	assert.JSONEq(t, `{"row":1,"email":"x@mailinator.com","reason_code":"disposable","reason":"r","suggestion":""}`, string(body))
}

// A block an owner set by hand (a source that starts with "manual", any case) is lifted only by a
// request that names exactly its source; any other block by one that names none or its own.
func TestCheckLiftSource(t *testing.T) {
	for _, tc := range []struct {
		stored, named string
		ok            bool
	}{
		{"manual-owner", "", false},
		{"manual-owner", "manual-owner", true},
		{"manual-owner", "Manual-Owner", false},
		{"manual-owner", "bounce_sync", false},
		{"Manual", "Manual", true},
		{"MANUAL import", "MANUAL import", true},
		{"MANUAL import", "", false},
		{"manual", "", false},
		{"bounce_sync", "", true},
		{"bounce_sync", "bounce_sync", true},
		{"bounce_sync", "unione_validation", false},
		{"", "", true},
		{"", "manual", false},
		{"man", "", true},
		{"a manual one", "", true},
	} {
		err := CheckLiftSource(tc.stored, tc.named)
		if tc.ok {
			assert.NoError(t, err, "stored %q, named %q", tc.stored, tc.named)
			continue
		}
		var wrong *EmailSuppressionSourceError
		require.ErrorAs(t, err, &wrong, "stored %q, named %q", tc.stored, tc.named)
		assert.Equal(t, tc.stored, wrong.Source)
		assert.Equal(t, strings.HasPrefix(strings.ToLower(tc.stored), "manual"), wrong.ByHand)
	}
	assert.Equal(t, "This address was blocked by hand (manual-owner). Name that source to lift it.",
		CheckLiftSource("manual-owner", "").Error())
}
