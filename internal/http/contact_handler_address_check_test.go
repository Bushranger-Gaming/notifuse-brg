package http

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/golang/mock/gomock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func postJSON(t *testing.T, handler http.HandlerFunc, path string, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, path, bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")
	rr := httptest.NewRecorder()
	handler(rr, req)
	return rr
}

// An import answers with `rejected` next to its operations, and an import in which every row is
// rejected is still a 200 whose operations are empty and whose rejected array holds every row.
func TestContactHandler_HandleImport_AnswersWithTheRejectedRows(t *testing.T) {
	mockService, _, handler := setupContactHandlerTest(t)
	rejected := []domain.RejectedContact{
		{Row: 1, Email: "a@gmial.com", ReasonCode: "typo_domain", Reason: "The domain gmial.com looks like a typo of gmail.com", Suggestion: "a@gmail.com"},
		{Row: 2, Email: "b@mailinator.com", ReasonCode: "disposable", Reason: "The domain mailinator.com is a disposable email service"},
	}
	mockService.EXPECT().
		BatchImportContacts(gomock.Any(), "workspace123", gomock.Any(), gomock.Any()).
		Return(&domain.BatchImportContactsResponse{Operations: []*domain.UpsertContactOperation{}, Rejected: rejected})

	rr := postJSON(t, handler.handleImport, "/api/contacts.import",
		`{"workspace_id":"workspace123","contacts":[{"email":"a@gmial.com"},{"email":"b@mailinator.com"}]}`)

	require.Equal(t, http.StatusOK, rr.Code)
	var got struct {
		Operations []domain.UpsertContactOperation `json:"operations"`
		Rejected   []domain.RejectedContact        `json:"rejected"`
	}
	require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &got))
	assert.Empty(t, got.Operations)
	require.Len(t, got.Rejected, 2)
	assert.Equal(t, rejected[0], got.Rejected[0])
	assert.Equal(t, "", got.Rejected[1].Suggestion)
}

func TestContactHandler_HandleImport_EmailCheckMode(t *testing.T) {
	t.Run("without email_check the service is called without a mode: the check enforces", func(t *testing.T) {
		mockService, _, handler := setupContactHandlerTest(t)
		mockService.EXPECT().
			BatchImportContacts(gomock.Any(), "workspace123", gomock.Any(), gomock.Any()).
			Return(&domain.BatchImportContactsResponse{})

		rr := postJSON(t, handler.handleImport, "/api/contacts.import",
			`{"workspace_id":"workspace123","contacts":[{"email":"a@example.com"}]}`)
		assert.Equal(t, http.StatusOK, rr.Code)
	})

	t.Run("mark_only reaches the service", func(t *testing.T) {
		mockService, _, handler := setupContactHandlerTest(t)
		mockService.EXPECT().
			BatchImportContacts(gomock.Any(), "workspace123", gomock.Any(), []string{"casino"}, domain.EmailCheckMarkOnly).
			Return(&domain.BatchImportContactsResponse{})

		rr := postJSON(t, handler.handleImport, "/api/contacts.import",
			`{"workspace_id":"workspace123","email_check":"mark_only","subscribe_to_lists":["casino"],"contacts":[{"email":"a@example.com"}]}`)
		assert.Equal(t, http.StatusOK, rr.Code)
	})

	t.Run("an unknown mode is refused before anything is imported", func(t *testing.T) {
		_, _, handler := setupContactHandlerTest(t)

		rr := postJSON(t, handler.handleImport, "/api/contacts.import",
			`{"workspace_id":"workspace123","email_check":"skip","contacts":[{"email":"a@example.com"}]}`)

		assert.Equal(t, http.StatusBadRequest, rr.Code)
		assert.Contains(t, rr.Body.String(), "email_check")
	})
}

func TestContactHandler_HandleUpsert_AddressCheck(t *testing.T) {
	t.Run("a rejected address is a 200 with action rejected and the row", func(t *testing.T) {
		mockService, _, handler := setupContactHandlerTest(t)
		mockService.EXPECT().
			UpsertContactChecked(gomock.Any(), "workspace123", gomock.Any()).
			Return(domain.UpsertContactOperation{
				Email:  "sam@gmial.com",
				Action: domain.UpsertContactOperationRejected,
				Rejected: []domain.RejectedContact{
					{Row: 1, Email: "sam@gmial.com", ReasonCode: "typo_domain", Reason: "r", Suggestion: "sam@gmail.com"},
				},
			})

		rr := postJSON(t, handler.handleUpsert, "/api/contacts.upsert",
			`{"workspace_id":"workspace123","contact":{"email":"sam@gmial.com"}}`)

		require.Equal(t, http.StatusOK, rr.Code)
		var got domain.UpsertContactOperation
		require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &got))
		assert.Equal(t, domain.UpsertContactOperationRejected, got.Action)
		require.Len(t, got.Rejected, 1)
		assert.Equal(t, "sam@gmail.com", got.Rejected[0].Suggestion)
	})

	// An address that is not an address is not a malformed request: it reaches the service, which
	// answers with the check's rejection (reason `syntax`) in a 200, as it does for an import row.
	for _, tc := range []struct {
		name string
		body string
		args []interface{}
	}{
		{"enforce", `{"workspace_id":"workspace123","contact":{"email":"Not An Address","first_name":"Sam"}}`, nil},
		{"mark_only", `{"workspace_id":"workspace123","email_check":"mark_only","contact":{"email":"Not An Address"}}`, []interface{}{domain.EmailCheckMarkOnly}},
	} {
		t.Run("a malformed address is answered by the check, not by a generic 400 ("+tc.name+")", func(t *testing.T) {
			mockService, _, handler := setupContactHandlerTest(t)
			var served *domain.Contact
			mockService.EXPECT().
				UpsertContactChecked(gomock.Any(), "workspace123", gomock.Any(), tc.args...).
				DoAndReturn(func(_ context.Context, _ string, contact *domain.Contact, _ ...domain.EmailCheckMode) domain.UpsertContactOperation {
					served = contact
					return domain.UpsertContactOperation{
						Email:  contact.Email,
						Action: domain.UpsertContactOperationRejected,
						Rejected: []domain.RejectedContact{
							{Row: 1, Email: contact.Email, ReasonCode: "syntax", Reason: "Not a valid email address"},
						},
					}
				})

			rr := postJSON(t, handler.handleUpsert, "/api/contacts.upsert", tc.body)

			require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
			require.NotNil(t, served, "the request reached the service")
			assert.Equal(t, "not an address", served.Email, "with the address, normalised, for the check to name")
			var got domain.UpsertContactOperation
			require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &got))
			assert.Equal(t, domain.UpsertContactOperationRejected, got.Action)
			require.Len(t, got.Rejected, 1)
			assert.Equal(t, "syntax", got.Rejected[0].ReasonCode)
		})
	}

	t.Run("a contact with no address is still a 400", func(t *testing.T) {
		_, _, handler := setupContactHandlerTest(t)

		rr := postJSON(t, handler.handleUpsert, "/api/contacts.upsert",
			`{"workspace_id":"workspace123","contact":{"first_name":"Sam"}}`)

		assert.Equal(t, http.StatusBadRequest, rr.Code)
	})

	t.Run("mark_only reaches the service", func(t *testing.T) {
		mockService, _, handler := setupContactHandlerTest(t)
		mockService.EXPECT().
			UpsertContactChecked(gomock.Any(), "workspace123", gomock.Any(), domain.EmailCheckMarkOnly).
			Return(domain.UpsertContactOperation{Email: "a@example.com", Action: domain.UpsertContactOperationCreate})

		rr := postJSON(t, handler.handleUpsert, "/api/contacts.upsert",
			`{"workspace_id":"workspace123","email_check":"mark_only","contact":{"email":"a@example.com"}}`)

		assert.Equal(t, http.StatusOK, rr.Code)
	})

	t.Run("an unknown mode is refused", func(t *testing.T) {
		_, _, handler := setupContactHandlerTest(t)

		rr := postJSON(t, handler.handleUpsert, "/api/contacts.upsert",
			`{"workspace_id":"workspace123","email_check":"nope","contact":{"email":"a@example.com"}}`)

		assert.Equal(t, http.StatusBadRequest, rr.Code)
	})

	t.Run("a refusal of the call itself is still an error, not a rejection", func(t *testing.T) {
		mockService, _, handler := setupContactHandlerTest(t)
		mockService.EXPECT().
			UpsertContactChecked(gomock.Any(), "workspace123", gomock.Any()).
			Return(domain.UpsertContactOperation{Action: domain.UpsertContactOperationError, Error: "failed to check the email address: boom"})

		rr := postJSON(t, handler.handleUpsert, "/api/contacts.upsert",
			`{"workspace_id":"workspace123","contact":{"email":"a@example.com"}}`)

		assert.Equal(t, http.StatusBadRequest, rr.Code)
	})
}

func TestListHandler_HandleSubscribe_AddressCheck(t *testing.T) {
	t.Run("a rejected address is a 200 that says so and subscribes nothing", func(t *testing.T) {
		mockService, _, handler := setupListHandlerTest(t)
		stub := handler.service.(*listServiceStub)
		stub.results = []*domain.ContactList{}
		stub.rejected = []domain.RejectedContact{{Row: 1, Email: "sam@gmial.com", ReasonCode: "typo_domain", Reason: "r", Suggestion: "sam@gmail.com"}}
		mockService.EXPECT().SubscribeToLists(gomock.Any(), gomock.Any(), true).Return(nil)

		rr := postJSON(t, handler.handleSubscribe, "/api/lists.subscribe",
			`{"workspace_id":"workspace123","contact":{"email":"sam@gmial.com"},"list_ids":["news"]}`)

		require.Equal(t, http.StatusOK, rr.Code)
		var got struct {
			Success      bool                     `json:"success"`
			ContactLists []*domain.ContactList    `json:"contact_lists"`
			Rejected     []domain.RejectedContact `json:"rejected"`
		}
		require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &got))
		assert.True(t, got.Success)
		assert.Empty(t, got.ContactLists)
		require.Len(t, got.Rejected, 1)
		assert.Equal(t, "sam@gmail.com", got.Rejected[0].Suggestion)
		assert.Equal(t, [][]domain.EmailCheckMode{nil}, stub.modes, "no email_check: the service enforces")
	})

	t.Run("a malformed address is answered by the check, not by a generic 400", func(t *testing.T) {
		mockService, _, handler := setupListHandlerTest(t)
		stub := handler.service.(*listServiceStub)
		stub.results = []*domain.ContactList{}
		stub.rejected = []domain.RejectedContact{{Row: 1, Email: "not an address", ReasonCode: "syntax", Reason: "Not a valid email address"}}
		mockService.EXPECT().SubscribeToLists(gomock.Any(), gomock.Any(), true).Return(nil)

		rr := postJSON(t, handler.handleSubscribe, "/api/lists.subscribe",
			`{"workspace_id":"workspace123","contact":{"email":"not an address"},"list_ids":["news"]}`)

		require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
		var got struct {
			Rejected []domain.RejectedContact `json:"rejected"`
		}
		require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &got))
		require.Len(t, got.Rejected, 1)
		assert.Equal(t, "syntax", got.Rejected[0].ReasonCode)
	})

	t.Run("mark_only reaches the service", func(t *testing.T) {
		mockService, _, handler := setupListHandlerTest(t)
		stub := handler.service.(*listServiceStub)
		mockService.EXPECT().SubscribeToLists(gomock.Any(), gomock.Any(), true).Return(nil)

		rr := postJSON(t, handler.handleSubscribe, "/api/lists.subscribe",
			`{"workspace_id":"workspace123","email_check":"mark_only","contact":{"email":"a@example.com"},"list_ids":["news"]}`)

		require.Equal(t, http.StatusOK, rr.Code)
		assert.Equal(t, [][]domain.EmailCheckMode{{domain.EmailCheckMarkOnly}}, stub.modes)
	})

	t.Run("an unknown mode is refused", func(t *testing.T) {
		_, _, handler := setupListHandlerTest(t)

		rr := postJSON(t, handler.handleSubscribe, "/api/lists.subscribe",
			`{"workspace_id":"workspace123","email_check":"nope","contact":{"email":"a@example.com"},"list_ids":["news"]}`)

		assert.Equal(t, http.StatusBadRequest, rr.Code)
	})
}

// A suppression carries where it came from and when it happened to email_suppressions; a call
// without them reaches the service exactly as it always did.
func TestContactListHandler_HandleSuppress_PassesTheSourceAndDate(t *testing.T) {
	t.Run("source and seen_at reach the service", func(t *testing.T) {
		mockService, _, handler := setupContactListHandlerTest(t)
		seen := time.Date(2026, 11, 2, 8, 30, 0, 0, time.UTC)
		mockService.EXPECT().
			SuppressEmails(gomock.Any(), "workspace123", []string{"a@example.com"}, domain.ContactListStatusBounced, domain.SuppressionMeta{Source: "bounce_sync", SeenAt: seen}).
			Return(&domain.SuppressContactListsResult{Updated: 0, Emails: 1}, nil)

		rr := postJSON(t, handler.handleSuppress, "/api/contactLists.suppress",
			`{"workspace_id":"workspace123","emails":["a@example.com"],"status":"bounced","source":"bounce_sync","seen_at":"2026-11-02T08:30:00Z"}`)

		assert.Equal(t, http.StatusOK, rr.Code)
	})

	t.Run("a source that is too long is refused", func(t *testing.T) {
		_, _, handler := setupContactListHandlerTest(t)

		rr := postJSON(t, handler.handleSuppress, "/api/contactLists.suppress",
			`{"workspace_id":"workspace123","emails":["a@example.com"],"status":"bounced","source":"`+strings.Repeat("s", domain.MaxSuppressionSourceLen+1)+`"}`)

		assert.Equal(t, http.StatusBadRequest, rr.Code)
	})
}
