package http

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Notifuse/notifuse/config"
	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/domain/mocks"
	pkgDatabase "github.com/Notifuse/notifuse/pkg/database"
	"github.com/Notifuse/notifuse/pkg/logger"
	"github.com/Notifuse/notifuse/pkg/ratelimiter"
	"github.com/golang/mock/gomock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNotificationCenterHandler_RegisterRoutes(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockService := mocks.NewMockNotificationCenterService(ctrl)
	mockListService := mocks.NewMockListService(ctrl)
	mockLogger := &mockLogger{}
	handler := NewNotificationCenterHandler(mockService, &listServiceStub{MockListService: mockListService}, mockLogger, nil)

	mux := http.NewServeMux()
	handler.RegisterRoutes(mux)

	// Test that the endpoints are registered by making test requests
	// and checking that the request doesn't return 404

	// Test notification center endpoint
	req := httptest.NewRequest(http.MethodGet, "/preferences", nil)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	assert.NotEqual(t, http.StatusNotFound, rec.Code)

	// Test subscribe endpoint
	req = httptest.NewRequest(http.MethodPost, "/subscribe", nil)
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	assert.NotEqual(t, http.StatusNotFound, rec.Code)

	// Test unsubscribe endpoint
	req = httptest.NewRequest(http.MethodPost, "/unsubscribe-oneclick", nil)
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	assert.NotEqual(t, http.StatusNotFound, rec.Code)
}

func TestNotificationCenterHandler_handleNotificationCenter(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockService := mocks.NewMockNotificationCenterService(ctrl)
	mockListService := mocks.NewMockListService(ctrl)
	mockLogger := &mockLogger{}
	handler := NewNotificationCenterHandler(mockService, &listServiceStub{MockListService: mockListService}, mockLogger, nil)

	tests := []struct {
		name               string
		method             string
		queryParams        string
		setupMock          func()
		expectedStatusCode int
		expectedResponse   string
	}{
		{
			name:               "method not allowed",
			method:             http.MethodPut,
			queryParams:        "",
			setupMock:          func() {},
			expectedStatusCode: http.StatusMethodNotAllowed,
			expectedResponse:   `{"error":"Method not allowed"}`,
		},
		{
			name:               "missing required parameters",
			method:             http.MethodGet,
			queryParams:        "",
			setupMock:          func() {},
			expectedStatusCode: http.StatusBadRequest,
			expectedResponse:   `{"error":"email is required"}`,
		},
		{
			name:        "service returns error - invalid verification",
			method:      http.MethodGet,
			queryParams: "?email=test@example.com&email_hmac=invalid&workspace_id=ws123",
			setupMock: func() {
				mockService.EXPECT().
					GetContactPreferences(gomock.Any(), "ws123", "test@example.com", "invalid").
					Return(nil, errors.New("invalid email verification"))
			},
			expectedStatusCode: http.StatusUnauthorized,
			expectedResponse:   `{"error":"Unauthorized: invalid verification"}`,
		},
		{
			name:        "service returns error - contact not found",
			method:      http.MethodGet,
			queryParams: "?email=test@example.com&email_hmac=valid&workspace_id=ws123",
			setupMock: func() {
				mockService.EXPECT().
					GetContactPreferences(gomock.Any(), "ws123", "test@example.com", "valid").
					Return(nil, errors.New("contact not found"))
			},
			expectedStatusCode: http.StatusNotFound,
			expectedResponse:   `{"error":"Contact not found"}`,
		},
		{
			name:        "service returns error - other error",
			method:      http.MethodGet,
			queryParams: "?email=test@example.com&email_hmac=valid&workspace_id=ws123",
			setupMock: func() {
				mockService.EXPECT().
					GetContactPreferences(gomock.Any(), "ws123", "test@example.com", "valid").
					Return(nil, errors.New("database error"))
			},
			expectedStatusCode: http.StatusInternalServerError,
			expectedResponse:   `{"error":"Failed to get contact preferences"}`,
		},
		{
			name:        "successful request",
			method:      http.MethodGet,
			queryParams: "?email=test@example.com&email_hmac=valid&workspace_id=ws123",
			setupMock: func() {
				response := &domain.ContactPreferencesResponse{
					Contact:      &domain.Contact{Email: "test@example.com"},
					PublicLists:  []*domain.List{{ID: "list1", Name: "Public List"}},
					ContactLists: []*domain.ContactList{{Email: "test@example.com", ListID: "list1"}},
					LogoURL:      "https://example.com/logo.png",
					WebsiteURL:   "https://example.com",
				}
				mockService.EXPECT().
					GetContactPreferences(gomock.Any(), "ws123", "test@example.com", "valid").
					Return(response, nil)
			},
			expectedStatusCode: http.StatusOK,
			// We'll do a partial match for the response
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			tc.setupMock()

			req := httptest.NewRequest(tc.method, "/preferences"+tc.queryParams, nil)
			rec := httptest.NewRecorder()

			handler.handlePreferences(rec, req)

			assert.Equal(t, tc.expectedStatusCode, rec.Code)

			if tc.expectedResponse != "" {
				assert.JSONEq(t, tc.expectedResponse, rec.Body.String())
			} else if tc.expectedStatusCode == http.StatusOK {
				// For successful requests, verify that the response contains expected fields
				var response domain.ContactPreferencesResponse
				err := json.Unmarshal(rec.Body.Bytes(), &response)
				require.NoError(t, err)
				assert.Equal(t, "test@example.com", response.Contact.Email)
				assert.Len(t, response.PublicLists, 1)
				assert.Equal(t, "list1", response.PublicLists[0].ID)
				assert.Len(t, response.ContactLists, 1)
				assert.Equal(t, "test@example.com", response.ContactLists[0].Email)
				assert.Equal(t, "https://example.com/logo.png", response.LogoURL)
				assert.Equal(t, "https://example.com", response.WebsiteURL)
			}
		})
	}
}

// TestNotificationCenterHandler_PreferencesScopedToUnsubscribeLink pins the server
// side of the unsubscribe page: the preferences API answers an unsubscribe link with
// the one list the link names and nothing else - not through the contact's other
// rows, not through contact.contact_lists, not through the public lists - so the page
// cannot show (and a hostile caller cannot read) lists the email was not sent for.
// A link that names no list is answered with no lists at all.
func TestNotificationCenterHandler_PreferencesScopedToUnsubscribeLink(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	newHandlerWithMocks := func() (*NotificationCenterHandler, *mocks.MockNotificationCenterService, *mocks.MockListService) {
		mockService := mocks.NewMockNotificationCenterService(ctrl)
		mockListService := mocks.NewMockListService(ctrl)
		handler := NewNotificationCenterHandler(mockService, &listServiceStub{MockListService: mockListService}, &mockLogger{}, nil)
		return handler, mockService, mockListService
	}

	// Both lists public, contact active on both: the answer the general page is built
	// from, which the scoped answer must be cut down from.
	fullResponse := func() *domain.ContactPreferencesResponse {
		contact := &domain.Contact{
			Email: "test@example.com",
			ContactLists: []*domain.ContactList{
				{Email: "test@example.com", ListID: "list1", ListName: "Kanga welcome"},
				{Email: "test@example.com", ListID: "list2", ListName: "Partner offers"},
			},
		}
		return &domain.ContactPreferencesResponse{
			Contact:     contact,
			PublicLists: []*domain.List{{ID: "list1", Name: "Kanga welcome"}, {ID: "list2", Name: "Partner offers"}},
			// The service sets ContactLists and Contact.ContactLists to the same rows;
			// both carry the leak the handler has to close
			ContactLists: contact.ContactLists,
		}
	}

	t.Run("unsubscribe link with a list returns only that list", func(t *testing.T) {
		handler, mockService, _ := newHandlerWithMocks()
		mockService.EXPECT().
			GetContactPreferences(gomock.Any(), "ws123", "test@example.com", "valid").
			Return(fullResponse(), nil)

		req := httptest.NewRequest(http.MethodGet,
			"/preferences?workspace_id=ws123&email=test@example.com&email_hmac=valid&action=unsubscribe&lid=list1", nil)
		rec := httptest.NewRecorder()
		handler.handleGetPreferences(rec, req)

		require.Equal(t, http.StatusOK, rec.Code)
		var response domain.ContactPreferencesResponse
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &response))
		require.Len(t, response.PublicLists, 1)
		assert.Equal(t, "list1", response.PublicLists[0].ID)
		require.Len(t, response.ContactLists, 1)
		assert.Equal(t, "list1", response.ContactLists[0].ListID)
		require.Len(t, response.Contact.ContactLists, 1)
		assert.Equal(t, "list1", response.Contact.ContactLists[0].ListID)
		// The public list is already named in the answer; no extra lookup happens
		require.NotNil(t, response.UnsubscribeList)
		assert.Equal(t, "list1", response.UnsubscribeList.ID)
		assert.NotContains(t, rec.Body.String(), "Partner offers")
		assert.NotContains(t, rec.Body.String(), "list2")
	})

	t.Run("confirm_unsubscribe link is scoped the same way", func(t *testing.T) {
		handler, mockService, _ := newHandlerWithMocks()
		mockService.EXPECT().
			GetContactPreferences(gomock.Any(), "ws123", "test@example.com", "valid").
			Return(fullResponse(), nil)

		req := httptest.NewRequest(http.MethodGet,
			"/preferences?workspace_id=ws123&email=test@example.com&email_hmac=valid&action=confirm_unsubscribe&lid=list2", nil)
		rec := httptest.NewRecorder()
		handler.handleGetPreferences(rec, req)

		require.Equal(t, http.StatusOK, rec.Code)
		var response domain.ContactPreferencesResponse
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &response))
		require.Len(t, response.PublicLists, 1)
		assert.Equal(t, "list2", response.PublicLists[0].ID)
		require.Len(t, response.ContactLists, 1)
		assert.Equal(t, "list2", response.ContactLists[0].ListID)
		assert.NotContains(t, rec.Body.String(), "Kanga welcome")
	})

	t.Run("names a private list with no row through the list service", func(t *testing.T) {
		handler, mockService, mockListService := newHandlerWithMocks()
		// The contact has rows only on other lists, and the linked list is private
		contact := &domain.Contact{
			Email: "test@example.com",
			ContactLists: []*domain.ContactList{
				{Email: "test@example.com", ListID: "list2", ListName: "Partner offers"},
			},
		}
		mockService.EXPECT().
			GetContactPreferences(gomock.Any(), "ws123", "test@example.com", "valid").
			Return(&domain.ContactPreferencesResponse{
				Contact:     contact,
				PublicLists: nil,
				ContactLists: contact.ContactLists,
			}, nil)
		mockListService.EXPECT().
			GetListNameByID(gomock.Any(), "ws123", "private1").
			Return(&domain.List{ID: "private1", Name: "Kanga Pokies news"}, nil)

		req := httptest.NewRequest(http.MethodGet,
			"/preferences?workspace_id=ws123&email=test@example.com&email_hmac=valid&action=confirm_unsubscribe&lid=private1", nil)
		rec := httptest.NewRecorder()
		handler.handleGetPreferences(rec, req)

		require.Equal(t, http.StatusOK, rec.Code)
		var response domain.ContactPreferencesResponse
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &response))
		assert.Empty(t, response.PublicLists)
		assert.Empty(t, response.ContactLists)
		assert.Empty(t, response.Contact.ContactLists)
		// The link named this list, so its name is the contact's to see - and the
		// only thing about it that is
		require.NotNil(t, response.UnsubscribeList)
		assert.Equal(t, "private1", response.UnsubscribeList.ID)
		assert.Equal(t, "Kanga Pokies news", response.UnsubscribeList.Name)
		assert.NotContains(t, rec.Body.String(), "Partner offers")
	})

	t.Run("a deleted linked list is scoped without a name and without an error", func(t *testing.T) {
		handler, mockService, mockListService := newHandlerWithMocks()
		mockService.EXPECT().
			GetContactPreferences(gomock.Any(), "ws123", "test@example.com", "valid").
			Return(fullResponse(), nil)
		// Not public, so the handler asks the list service, which no longer knows it
		deleted := &domain.ErrListNotFound{Message: "list not found"}
		mockListService.EXPECT().
			GetListNameByID(gomock.Any(), "ws123", "gone").
			Return(nil, deleted)

		req := httptest.NewRequest(http.MethodGet,
			"/preferences?workspace_id=ws123&email=test@example.com&email_hmac=valid&action=unsubscribe&lid=gone", nil)
		rec := httptest.NewRecorder()
		handler.handleGetPreferences(rec, req)

		assert.Equal(t, http.StatusOK, rec.Code)
		var response domain.ContactPreferencesResponse
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &response))
		assert.Nil(t, response.UnsubscribeList)
		assert.Empty(t, response.PublicLists)
		assert.Empty(t, response.ContactLists)
	})

	t.Run("unsubscribe link without a list returns no lists", func(t *testing.T) {
		handler, mockService, _ := newHandlerWithMocks()
		mockService.EXPECT().
			GetContactPreferences(gomock.Any(), "ws123", "test@example.com", "valid").
			Return(fullResponse(), nil)

		req := httptest.NewRequest(http.MethodGet,
			"/preferences?workspace_id=ws123&email=test@example.com&email_hmac=valid&action=unsubscribe", nil)
		rec := httptest.NewRecorder()
		handler.handleGetPreferences(rec, req)

		require.Equal(t, http.StatusOK, rec.Code)
		var response domain.ContactPreferencesResponse
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &response))
		assert.Empty(t, response.PublicLists)
		assert.Empty(t, response.ContactLists)
		assert.Empty(t, response.Contact.ContactLists)
		assert.Nil(t, response.UnsubscribeList)
		assert.NotContains(t, rec.Body.String(), "Kanga welcome")
		assert.NotContains(t, rec.Body.String(), "Partner offers")
	})

	t.Run("any other action keeps the full answer", func(t *testing.T) {
		handler, mockService, _ := newHandlerWithMocks()
		mockService.EXPECT().
			GetContactPreferences(gomock.Any(), "ws123", "test@example.com", "valid").
			Return(fullResponse(), nil)

		req := httptest.NewRequest(http.MethodGet,
			"/preferences?workspace_id=ws123&email=test@example.com&email_hmac=valid&action=tracking", nil)
		rec := httptest.NewRecorder()
		handler.handleGetPreferences(rec, req)

		require.Equal(t, http.StatusOK, rec.Code)
		var response domain.ContactPreferencesResponse
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &response))
		assert.Len(t, response.PublicLists, 2)
		assert.Len(t, response.ContactLists, 2)
		assert.Nil(t, response.UnsubscribeList)
	})

	t.Run("no action keeps the full answer", func(t *testing.T) {
		handler, mockService, _ := newHandlerWithMocks()
		mockService.EXPECT().
			GetContactPreferences(gomock.Any(), "ws123", "test@example.com", "valid").
			Return(fullResponse(), nil)

		req := httptest.NewRequest(http.MethodGet,
			"/preferences?workspace_id=ws123&email=test@example.com&email_hmac=valid", nil)
		rec := httptest.NewRecorder()
		handler.handleGetPreferences(rec, req)

		require.Equal(t, http.StatusOK, rec.Code)
		var response domain.ContactPreferencesResponse
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &response))
		assert.Len(t, response.PublicLists, 2)
		assert.Len(t, response.ContactLists, 2)
	})
}

func TestNotificationCenterHandler_handleSubscribe(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockService := mocks.NewMockNotificationCenterService(ctrl)
	mockListService := mocks.NewMockListService(ctrl)
	mockLogger := &mockLogger{}
	handler := NewNotificationCenterHandler(mockService, &listServiceStub{MockListService: mockListService}, mockLogger, nil)

	validRequest := domain.SubscribeToListsRequest{
		WorkspaceID: "ws123",
		Contact: domain.Contact{
			Email: "test@example.com",
		},
		ListIDs: []string{"list1", "list2"},
	}

	tests := []struct {
		name               string
		method             string
		requestBody        interface{}
		setupMock          func()
		expectedStatusCode int
		expectedResponse   string
	}{
		{
			name:               "method not allowed",
			method:             http.MethodGet,
			requestBody:        nil,
			setupMock:          func() {},
			expectedStatusCode: http.StatusMethodNotAllowed,
			expectedResponse:   `{"error":"Method not allowed"}`,
		},
		{
			name:               "invalid request body - not JSON",
			method:             http.MethodPost,
			requestBody:        "invalid json",
			setupMock:          func() {},
			expectedStatusCode: http.StatusBadRequest,
			expectedResponse:   `{"error":"Invalid request body"}`,
		},
		{
			name:               "invalid request body - missing fields",
			method:             http.MethodPost,
			requestBody:        map[string]interface{}{},
			setupMock:          func() {},
			expectedStatusCode: http.StatusBadRequest,
			expectedResponse:   `{"error":"workspace_id is required"}`,
		},
		{
			name:        "service returns error",
			method:      http.MethodPost,
			requestBody: validRequest,
			setupMock: func() {
				mockListService.EXPECT().
					SubscribeToLists(gomock.Any(), gomock.Any(), false).
					Return(errors.New("subscription failed"))
			},
			expectedStatusCode: http.StatusInternalServerError,
			expectedResponse:   `{"error":"Failed to subscribe to lists"}`,
		},
		{
			name:        "service returns non-public list error",
			method:      http.MethodPost,
			requestBody: validRequest,
			setupMock: func() {
				mockListService.EXPECT().
					SubscribeToLists(gomock.Any(), gomock.Any(), false).
					Return(errors.New("list is not public"))
			},
			expectedStatusCode: http.StatusBadRequest,
			expectedResponse:   `{"error":"list is not public"}`,
		},
		{
			name:        "successful request",
			method:      http.MethodPost,
			requestBody: validRequest,
			setupMock: func() {
				mockListService.EXPECT().
					SubscribeToLists(gomock.Any(), gomock.Any(), false).
					Return(nil)
			},
			expectedStatusCode: http.StatusOK,
			expectedResponse:   `{"success":true}`,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			tc.setupMock()

			var body []byte
			var err error
			if tc.requestBody != nil {
				switch v := tc.requestBody.(type) {
				case string:
					body = []byte(v)
				default:
					body, err = json.Marshal(tc.requestBody)
					require.NoError(t, err)
				}
			}

			req := httptest.NewRequest(tc.method, "/subscribe", bytes.NewBuffer(body))
			req.Header.Set("Content-Type", "application/json")
			rec := httptest.NewRecorder()

			handler.handleSubscribe(rec, req)

			assert.Equal(t, tc.expectedStatusCode, rec.Code)
			assert.JSONEq(t, tc.expectedResponse, rec.Body.String())
		})
	}
}

// The public form runs the address check, and answers a refusal with one generic sentence: no
// reason code, no reason, no suggested fix, and not the address, whatever the check found. Those
// are the operator's tools; on an open endpoint they would tell anyone why an address was refused.
// The exception is a suppressed address, which is answered like a success.
func TestNotificationCenterHandler_handleSubscribe_AddressCheck(t *testing.T) {
	const generic = `{"error":"Please check your email address."}`

	run := func(t *testing.T, body interface{}, stub func(*listServiceStub, *mocks.MockListService)) (*listServiceStub, *httptest.ResponseRecorder) {
		t.Helper()
		ctrl := gomock.NewController(t)
		t.Cleanup(ctrl.Finish)
		listService := mocks.NewMockListService(ctrl)
		lists := &listServiceStub{MockListService: listService}
		stub(lists, listService)
		handler := NewNotificationCenterHandler(mocks.NewMockNotificationCenterService(ctrl), lists, &mockLogger{}, nil)

		raw, err := json.Marshal(body)
		require.NoError(t, err)
		req := httptest.NewRequest(http.MethodPost, "/subscribe", bytes.NewReader(raw))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		handler.handleSubscribe(rec, req)
		return lists, rec
	}
	request := func(email string) map[string]interface{} {
		return map[string]interface{}{
			"workspace_id": "ws123",
			"contact":      map[string]interface{}{"email": email},
			"list_ids":     []string{"list1"},
		}
	}

	refusals := []struct {
		name   string
		email  string
		reject domain.RejectedContact
	}{
		{"a typo domain", "sam@gmial.com", domain.RejectedContact{Row: 1, Email: "sam@gmial.com", ReasonCode: "typo_domain", Reason: "The domain looks like a typo", Suggestion: "sam@gmail.com"}},
		{"a disposable domain", "x@mailinator.com", domain.RejectedContact{Row: 1, Email: "x@mailinator.com", ReasonCode: "disposable", Reason: "The domain mailinator.com is a disposable email service"}},
		{"a domain with no mail server", "ghost@dead.example", domain.RejectedContact{Row: 1, Email: "ghost@dead.example", ReasonCode: "no_mail_domain", Reason: "The domain dead.example cannot receive email"}},
	}
	for _, refusal := range refusals {
		t.Run(refusal.name+" is refused with the one generic message", func(t *testing.T) {
			lists, rec := run(t, request(refusal.email), func(l *listServiceStub, m *mocks.MockListService) {
				l.rejected = []domain.RejectedContact{refusal.reject}
				// The stub delegates to SubscribeToLists for its error: the call must happen once,
				// unauthenticated.
				m.EXPECT().SubscribeToLists(gomock.Any(), gomock.Any(), false).Return(nil)
			})

			assert.Equal(t, http.StatusBadRequest, rec.Code)
			assert.JSONEq(t, generic, rec.Body.String())
			for _, leaked := range []string{refusal.reject.ReasonCode, refusal.reject.Reason, refusal.reject.Suggestion, refusal.email, "suggestion", "reason"} {
				if leaked != "" {
					assert.NotContains(t, rec.Body.String(), leaked, "the public answer must not carry %q", leaked)
				}
			}
			require.Len(t, lists.modes, 1)
			assert.Empty(t, lists.modes[0], "the public form runs the check in its own mode")
		})
	}

	// A suppressed address is not refused: it is answered exactly like a success, and the service
	// has written nothing for it. A refusal would tell anyone whether an address is on this
	// workspace's suppression list.
	for _, code := range []string{"suppressed_bounced", "suppressed_complained"} {
		t.Run("a "+code+" address is answered like a success", func(t *testing.T) {
			rejected := domain.RejectedContact{Row: 1, Email: "gone@example.com", ReasonCode: code, Reason: "This address bounced before"}
			lists, rec := run(t, request("gone@example.com"), func(l *listServiceStub, m *mocks.MockListService) {
				l.rejected = []domain.RejectedContact{rejected}
				m.EXPECT().SubscribeToLists(gomock.Any(), gomock.Any(), false).Return(nil)
			})
			_, success := run(t, request("player@example.com"), func(l *listServiceStub, m *mocks.MockListService) {
				m.EXPECT().SubscribeToLists(gomock.Any(), gomock.Any(), false).Return(nil)
			})

			assert.Equal(t, http.StatusOK, rec.Code)
			assert.JSONEq(t, `{"success":true}`, rec.Body.String())
			assert.Equal(t, success.Code, rec.Code, "the status of a normal success")
			assert.Equal(t, success.Body.String(), rec.Body.String(), "the bytes of a normal success")
			assert.Equal(t, success.Header().Get("Content-Type"), rec.Header().Get("Content-Type"))
			assert.NotContains(t, rec.Body.String(), "suppress")
			require.Len(t, lists.modes, 1)
			assert.Empty(t, lists.modes[0])
		})
	}

	// A malformed address is no longer a 400 of its own ("invalid contact: invalid email format"):
	// it reaches the check, and the visitor gets the one generic sentence like any other refusal.
	t.Run("a malformed address gets the generic message too", func(t *testing.T) {
		lists, rec := run(t, request("not an address"), func(l *listServiceStub, m *mocks.MockListService) {
			l.rejected = []domain.RejectedContact{{Row: 1, Email: "not an address", ReasonCode: "syntax", Reason: "Not a valid email address"}}
			m.EXPECT().SubscribeToLists(gomock.Any(), gomock.Any(), false).Return(nil)
		})

		assert.Equal(t, http.StatusBadRequest, rec.Code)
		assert.JSONEq(t, generic, rec.Body.String())
		require.Len(t, lists.modes, 1, "the request reached the check")
	})

	t.Run("a visitor cannot ask for mark_only", func(t *testing.T) {
		body := request("sam@gmial.com")
		body["email_check"] = "mark_only"
		lists, rec := run(t, body, func(l *listServiceStub, m *mocks.MockListService) {
			l.rejected = []domain.RejectedContact{refusals[0].reject}
			m.EXPECT().SubscribeToLists(gomock.Any(), gomock.Any(), false).Return(nil)
		})

		assert.Equal(t, http.StatusBadRequest, rec.Code)
		assert.JSONEq(t, generic, rec.Body.String())
		require.Len(t, lists.modes, 1)
		assert.Empty(t, lists.modes[0], "the request's email_check is not read on the public path")
	})

	t.Run("an address that passes subscribes as before", func(t *testing.T) {
		_, rec := run(t, request("player@example.com"), func(l *listServiceStub, m *mocks.MockListService) {
			m.EXPECT().SubscribeToLists(gomock.Any(), gomock.Any(), false).Return(nil)
		})

		assert.Equal(t, http.StatusOK, rec.Code)
		assert.JSONEq(t, `{"success":true}`, rec.Body.String())
	})
}

// TestNotificationCenterHandler_handleUnsubscribeOneClick exercises the RFC 8058
// one-click unsubscribe contract. Mail providers (Gmail, Yahoo, Apple) issue this
// POST from their own infrastructure, so the endpoint must NOT apply browser-style
// bot detection: a legitimate caller here is always automated. The request is
// authorized by the HMAC in the query string; the RFC 8058 "List-Unsubscribe=One-Click"
// body token is required as defense-in-depth against bare prefetch/scanner POSTs.
// A GET or HEAD on the same URL (a person, or a scanner, opening the link) never
// unsubscribes: it lands on the notification center's confirmation.
func TestNotificationCenterHandler_handleUnsubscribeOneClick(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockService := mocks.NewMockNotificationCenterService(ctrl)
	mockListService := mocks.NewMockListService(ctrl)
	mockLogger := &mockLogger{}
	handler := NewNotificationCenterHandler(mockService, &listServiceStub{MockListService: mockListService}, mockLogger, nil)

	// Query string carries the identifying params + HMAC, as BuildTemplateData emits them.
	const validQuery = "wid=ws123&email=test%40example.com&email_hmac=deadbeef&lids=list1&mid=msg-1"
	const oneClickBody = "List-Unsubscribe=One-Click"

	// handlerWithoutExpectations has its own mocks with no expectation set, so any service
	// call fails the subtest - whatever expectations other subtests leave on the shared mocks.
	handlerWithoutExpectations := func(t *testing.T) *NotificationCenterHandler {
		ctrl := gomock.NewController(t)
		t.Cleanup(ctrl.Finish)
		return NewNotificationCenterHandler(mocks.NewMockNotificationCenterService(ctrl),
			&listServiceStub{MockListService: mocks.NewMockListService(ctrl)}, mockLogger, nil)
	}

	// A mail client that does not offer one-click opens this URL in a browser, and so do
	// people; anti-spam software fetches it on its own. None of those may unsubscribe
	// anyone: the request is redirected to the notification center, which asks the visitor
	// to confirm.
	for _, method := range []string{http.MethodGet, http.MethodHead} {
		t.Run(method+" redirects to the confirmation page without unsubscribing", func(t *testing.T) {
			req := httptest.NewRequest(method, "/unsubscribe-oneclick?"+validQuery, nil)
			rec := httptest.NewRecorder()
			handlerWithoutExpectations(t).handleUnsubscribeOneClick(rec, req)

			assert.Equal(t, http.StatusSeeOther, rec.Code)
			location, err := url.Parse(rec.Header().Get("Location"))
			require.NoError(t, err)
			assert.Empty(t, location.Host, "host-relative: the visitor stays on the domain the email linked to")
			assert.Equal(t, "/notification-center", location.Path)
			assert.Equal(t, url.Values{
				"action":     {"confirm_unsubscribe"},
				"wid":        {"ws123"},
				"email":      {"test@example.com"},
				"email_hmac": {"deadbeef"},
				"lid":        {"list1"},
				"mid":        {"msg-1"},
			}, location.Query())
		})
	}

	t.Run("GET without mid leaves it out of the confirmation URL", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet,
			"/unsubscribe-oneclick?wid=ws123&email=test%40example.com&email_hmac=deadbeef&lids=list1", nil)
		rec := httptest.NewRecorder()
		handlerWithoutExpectations(t).handleUnsubscribeOneClick(rec, req)

		assert.Equal(t, http.StatusSeeOther, rec.Code)
		location, err := url.Parse(rec.Header().Get("Location"))
		require.NoError(t, err)
		assert.NotContains(t, location.Query(), "mid")
		assert.Equal(t, "list1", location.Query().Get("lid"))
	})

	t.Run("GET on a malformed link is a 400, not a redirect", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/unsubscribe-oneclick?email=test%40example.com", nil)
		rec := httptest.NewRecorder()
		handlerWithoutExpectations(t).handleUnsubscribeOneClick(rec, req)

		assert.Equal(t, http.StatusBadRequest, rec.Code)
		assert.Empty(t, rec.Header().Get("Location"))
	})

	for _, method := range []string{http.MethodPut, http.MethodPatch, http.MethodDelete} {
		t.Run("rejects "+method, func(t *testing.T) {
			req := httptest.NewRequest(method, "/unsubscribe-oneclick?"+validQuery, strings.NewReader(oneClickBody))
			rec := httptest.NewRecorder()
			handler.handleUnsubscribeOneClick(rec, req)
			assert.Equal(t, http.StatusMethodNotAllowed, rec.Code)
			assert.JSONEq(t, `{"error":"Method not allowed"}`, rec.Body.String())
		})
	}

	// The unsubscribe must succeed for ANY User-Agent as long as the RFC 8058 token is
	// present - including automated callers (curl, Go stdlib, empty UA, even a security
	// scanner) that mail-provider backends use. This is the regression guard for the
	// bot-detection silent-no-op found in review: curl/empty/stdlib UAs were dropped,
	// returning 200 while leaving the contact subscribed (issue #362).
	uaCases := []struct{ name, ua, contentType string }{
		{"browser UA", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36", "application/x-www-form-urlencoded"},
		{"curl UA (issue #362 reproduction)", "curl/8.4.0", "application/x-www-form-urlencoded"},
		{"Go stdlib UA", "Go-http-client/1.1", "application/x-www-form-urlencoded"},
		{"empty UA (provider backend)", "", "application/x-www-form-urlencoded"},
		{"email security scanner UA", "Proofpoint Email Security Scanner", "application/x-www-form-urlencoded"},
		{"text/plain body carrying the token", "Mozilla/5.0", "text/plain"},
	}
	for _, uc := range uaCases {
		t.Run("unsubscribes regardless of UA: "+uc.name, func(t *testing.T) {
			var captured *domain.UnsubscribeFromListsRequest
			mockListService.EXPECT().
				UnsubscribeFromLists(gomock.Any(), gomock.Any(), false).
				DoAndReturn(func(_ context.Context, p *domain.UnsubscribeFromListsRequest, _ bool) error {
					captured = p
					return nil
				})

			req := httptest.NewRequest(http.MethodPost, "/unsubscribe-oneclick?"+validQuery, strings.NewReader(oneClickBody))
			req.Header.Set("Content-Type", uc.contentType)
			if uc.ua != "" {
				req.Header.Set("User-Agent", uc.ua)
			}
			rec := httptest.NewRecorder()

			handler.handleUnsubscribeOneClick(rec, req)

			assert.Equal(t, http.StatusOK, rec.Code)
			assert.JSONEq(t, `{"success":true}`, rec.Body.String())
			require.NotNil(t, captured, "service must be called - the contact must actually be unsubscribed")
			assert.Equal(t, "ws123", captured.WorkspaceID)
			assert.Equal(t, "test@example.com", captured.Email)
			assert.Equal(t, "deadbeef", captured.EmailHMAC)
			assert.Equal(t, []string{"list1"}, captured.ListIDs)
			assert.Equal(t, "msg-1", captured.MessageID)
		})
	}

	// multipart/form-data is the encoding RFC 8058 section 3.2 says receivers SHOULD use:
	// the pair arrives as a part named "List-Unsubscribe" whose content is "One-Click", so
	// the body never contains the literal "List-Unsubscribe=One-Click".
	t.Run("unsubscribes on an RFC 8058 multipart/form-data POST", func(t *testing.T) {
		var captured *domain.UnsubscribeFromListsRequest
		mockListService.EXPECT().
			UnsubscribeFromLists(gomock.Any(), gomock.Any(), false).
			DoAndReturn(func(_ context.Context, p *domain.UnsubscribeFromListsRequest, _ bool) error {
				captured = p
				return nil
			})

		var body bytes.Buffer
		form := multipart.NewWriter(&body)
		require.NoError(t, form.WriteField("List-Unsubscribe", "One-Click"))
		require.NoError(t, form.Close())

		req := httptest.NewRequest(http.MethodPost, "/unsubscribe-oneclick?"+validQuery, &body)
		req.Header.Set("Content-Type", form.FormDataContentType())
		rec := httptest.NewRecorder()
		handler.handleUnsubscribeOneClick(rec, req)

		assert.Equal(t, http.StatusOK, rec.Code)
		assert.JSONEq(t, `{"success":true}`, rec.Body.String())
		require.NotNil(t, captured, "service must be called - the contact must actually be unsubscribed")
		assert.Equal(t, "ws123", captured.WorkspaceID)
		assert.Equal(t, "test@example.com", captured.Email)
		assert.Equal(t, "deadbeef", captured.EmailHMAC)
		assert.Equal(t, []string{"list1"}, captured.ListIDs)
		assert.Equal(t, "msg-1", captured.MessageID)
	})

	// RFC 8058 (section 3.1) requires the body to carry "List-Unsubscribe=One-Click".
	// A POST without it (a bare prefetch/scanner POST, or empty body) is rejected with
	// 400 - never a silent 200 that leaves the contact subscribed. The service is never
	// called, asserted by the absence of a mock expectation (gomock fails on any call).
	rejectCases := []struct{ name, contentType, body string }{
		{"empty body", "application/x-www-form-urlencoded", ""},
		{"wrong token value", "application/x-www-form-urlencoded", "List-Unsubscribe=Two-Click"},
		{"empty multipart body", "multipart/form-data; boundary=b", ""},
		{"multipart with the wrong value", "multipart/form-data; boundary=b",
			"--b\r\nContent-Disposition: form-data; name=\"List-Unsubscribe\"\r\n\r\nTwo-Click\r\n--b--\r\n"},
	}
	for _, rc := range rejectCases {
		t.Run("rejects POST missing the RFC 8058 token: "+rc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "/unsubscribe-oneclick?"+validQuery, strings.NewReader(rc.body))
			req.Header.Set("Content-Type", rc.contentType)
			req.Header.Set("User-Agent", "Mozilla/5.0")
			rec := httptest.NewRecorder()
			handler.handleUnsubscribeOneClick(rec, req)
			assert.Equal(t, http.StatusBadRequest, rec.Code)
		})
	}

	t.Run("rejects request missing required query params", func(t *testing.T) {
		// Token present, but wid and lids are missing -> malformed link -> 400, no service call.
		req := httptest.NewRequest(http.MethodPost, "/unsubscribe-oneclick?email=test%40example.com",
			strings.NewReader(oneClickBody))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("User-Agent", "Mozilla/5.0")
		rec := httptest.NewRecorder()
		handler.handleUnsubscribeOneClick(rec, req)
		assert.Equal(t, http.StatusBadRequest, rec.Code)
	})

	// Backward-compat shim: the SPA now posts to the dedicated /unsubscribe endpoint, but
	// this endpoint still accepts a JSON body (no query string, no RFC 8058 token) so any
	// already-cached widget bundle keeps working, authorized by the email_hmac the body
	// carries (verified by ListService).
	t.Run("accepts JSON body as backward-compat shim", func(t *testing.T) {
		var captured *domain.UnsubscribeFromListsRequest
		mockListService.EXPECT().
			UnsubscribeFromLists(gomock.Any(), gomock.Any(), false).
			DoAndReturn(func(_ context.Context, p *domain.UnsubscribeFromListsRequest, _ bool) error {
				captured = p
				return nil
			})

		body := `{"wid":"ws123","email":"test@example.com","email_hmac":"deadbeef","lids":["list1"],"mid":"msg-1"}`
		req := httptest.NewRequest(http.MethodPost, "/unsubscribe-oneclick", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()

		handler.handleUnsubscribeOneClick(rec, req)

		assert.Equal(t, http.StatusOK, rec.Code)
		assert.JSONEq(t, `{"success":true}`, rec.Body.String())
		require.NotNil(t, captured, "service must be called - the contact must actually be unsubscribed")
		assert.Equal(t, "ws123", captured.WorkspaceID)
		assert.Equal(t, "test@example.com", captured.Email)
		assert.Equal(t, "deadbeef", captured.EmailHMAC)
		assert.Equal(t, []string{"list1"}, captured.ListIDs)
		assert.Equal(t, "msg-1", captured.MessageID)
	})

	// A charset parameter on the JSON Content-Type still routes to the SPA branch.
	t.Run("unsubscribes via SPA JSON body with charset content-type", func(t *testing.T) {
		mockListService.EXPECT().
			UnsubscribeFromLists(gomock.Any(), gomock.Any(), false).
			Return(nil)

		body := `{"wid":"ws123","email":"test@example.com","email_hmac":"deadbeef","lids":["list1"]}`
		req := httptest.NewRequest(http.MethodPost, "/unsubscribe-oneclick", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json; charset=utf-8")
		rec := httptest.NewRecorder()

		handler.handleUnsubscribeOneClick(rec, req)

		assert.Equal(t, http.StatusOK, rec.Code)
	})

	// A JSON body that does not structurally identify a contact + list(s) is a 400 with no
	// service call - the same guarantee as a malformed one-click link. The service has no
	// mock expectation here, so gomock fails the test if it is called.
	jsonRejectCases := []struct{ name, body string }{
		{"empty object", `{}`},
		{"missing wid", `{"email":"test@example.com","lids":["list1"]}`},
		{"missing email", `{"wid":"ws123","lids":["list1"]}`},
		{"missing lids", `{"wid":"ws123","email":"test@example.com"}`},
		{"malformed json", `{"wid":`},
	}
	for _, jc := range jsonRejectCases {
		t.Run("rejects invalid SPA JSON body: "+jc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "/unsubscribe-oneclick", strings.NewReader(jc.body))
			req.Header.Set("Content-Type", "application/json")
			rec := httptest.NewRecorder()
			handler.handleUnsubscribeOneClick(rec, req)
			assert.Equal(t, http.StatusBadRequest, rec.Code)
		})
	}

	t.Run("service error returns 500", func(t *testing.T) {
		mockListService.EXPECT().
			UnsubscribeFromLists(gomock.Any(), gomock.Any(), false).
			Return(errors.New("unsubscribe failed"))

		req := httptest.NewRequest(http.MethodPost, "/unsubscribe-oneclick?"+validQuery, strings.NewReader(oneClickBody))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("User-Agent", "Mozilla/5.0")
		rec := httptest.NewRecorder()
		handler.handleUnsubscribeOneClick(rec, req)
		assert.Equal(t, http.StatusInternalServerError, rec.Code)
		assert.JSONEq(t, `{"error":"Failed to unsubscribe from lists"}`, rec.Body.String())
	})
}

// TestCarriesOneClickToken pins the RFC 8058 token match across the encodings receivers
// send, including the RFC's own multipart example (section 8.3), whose delimiter lines
// do not match its declared boundary, so a strict multipart parser cannot read it.
func TestCarriesOneClickToken(t *testing.T) {
	const rfc8058Example = "---FormBoundaryjWmhtjORrn\r\n" +
		"Content-Disposition: form-data; name=\"List-Unsubscribe\"\r\n\r\n" +
		"One-Click\r\n" +
		"---FormBoundaryjWmhtjORrn--\r\n"

	testCases := []struct {
		name        string
		contentType string
		body        string
		want        bool
	}{
		{"url-encoded, RFC 8058 section 8.1", "application/x-www-form-urlencoded", "List-Unsubscribe=One-Click", true},
		{"text/plain carrying the pair", "text/plain", "List-Unsubscribe=One-Click", true},
		{"no content type carrying the pair", "", "List-Unsubscribe=One-Click", true},
		{"multipart, RFC 8058 section 8.3 verbatim", "multipart/form-data; boundary=---FormBoundaryjWmhtjORrn", rfc8058Example, true},
		{"multipart, unquoted part name", "multipart/form-data; boundary=b",
			"--b\r\nContent-Disposition: form-data; name=List-Unsubscribe\r\n\r\nOne-Click\r\n--b--\r\n", true},
		{"empty body", "application/x-www-form-urlencoded", "", false},
		{"url-encoded, wrong value", "application/x-www-form-urlencoded", "List-Unsubscribe=Two-Click", false},
		{"multipart, wrong value", "multipart/form-data; boundary=b",
			"--b\r\nContent-Disposition: form-data; name=\"List-Unsubscribe\"\r\n\r\nTwo-Click\r\n--b--\r\n", false},
		{"multipart, other part name", "multipart/form-data; boundary=b",
			"--b\r\nContent-Disposition: form-data; name=\"confirm\"\r\n\r\nOne-Click\r\n--b--\r\n", false},
		{"split pair outside multipart", "text/plain", "List-Unsubscribe: One-Click", false},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, carriesOneClickToken(tc.contentType, []byte(tc.body)))
		})
	}
}

func TestNotificationCenterHandler_handleUnsubscribe(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockService := mocks.NewMockNotificationCenterService(ctrl)
	mockListService := mocks.NewMockListService(ctrl)
	mockLogger := &mockLogger{}
	handler := NewNotificationCenterHandler(mockService, &listServiceStub{MockListService: mockListService}, mockLogger, nil)

	t.Run("rejects non-POST methods", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/unsubscribe", nil)
		rec := httptest.NewRecorder()
		handler.handleUnsubscribe(rec, req)
		assert.Equal(t, http.StatusMethodNotAllowed, rec.Code)
		assert.JSONEq(t, `{"error":"Method not allowed"}`, rec.Body.String())
	})

	// The first-party notification center SPA (widget + console) posts the identifying
	// params as a JSON body; the email_hmac authorizes the request (verified by
	// ListService). This is the dedicated sibling of /subscribe.
	t.Run("unsubscribes from the SPA JSON body", func(t *testing.T) {
		var captured *domain.UnsubscribeFromListsRequest
		mockListService.EXPECT().
			UnsubscribeFromLists(gomock.Any(), gomock.Any(), false).
			DoAndReturn(func(_ context.Context, p *domain.UnsubscribeFromListsRequest, _ bool) error {
				captured = p
				return nil
			})

		body := `{"wid":"ws123","email":"test@example.com","email_hmac":"deadbeef","lids":["list1"],"mid":"msg-1"}`
		req := httptest.NewRequest(http.MethodPost, "/unsubscribe", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()

		handler.handleUnsubscribe(rec, req)

		assert.Equal(t, http.StatusOK, rec.Code)
		assert.JSONEq(t, `{"success":true}`, rec.Body.String())
		require.NotNil(t, captured, "service must be called - the contact must actually be unsubscribed")
		assert.Equal(t, "ws123", captured.WorkspaceID)
		assert.Equal(t, "test@example.com", captured.Email)
		assert.Equal(t, "deadbeef", captured.EmailHMAC)
		assert.Equal(t, []string{"list1"}, captured.ListIDs)
		assert.Equal(t, "msg-1", captured.MessageID)
	})

	// An unsubscribe link that names no list posts all=true with no lids: the server
	// finds the contact's subscriptions, so the request carries none.
	t.Run("unsubscribes from everything on the SPA all body", func(t *testing.T) {
		var captured *domain.UnsubscribeFromListsRequest
		mockListService.EXPECT().
			UnsubscribeFromLists(gomock.Any(), gomock.Any(), false).
			DoAndReturn(func(_ context.Context, p *domain.UnsubscribeFromListsRequest, _ bool) error {
				captured = p
				return nil
			})

		body := `{"wid":"ws123","email":"test@example.com","email_hmac":"deadbeef","all":true,"mid":"msg-1"}`
		req := httptest.NewRequest(http.MethodPost, "/unsubscribe", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()

		handler.handleUnsubscribe(rec, req)

		assert.Equal(t, http.StatusOK, rec.Code)
		require.NotNil(t, captured)
		assert.True(t, captured.All)
		assert.Empty(t, captured.ListIDs)
		assert.Equal(t, "test@example.com", captured.Email)
		assert.Equal(t, "deadbeef", captured.EmailHMAC)
	})

	// A JSON body that does not structurally identify a contact + list(s) is a 400 with
	// no service call (gomock fails the test if the service is called).
	rejectCases := []struct{ name, body string }{
		{"empty object", `{}`},
		{"missing wid", `{"email":"test@example.com","lids":["list1"]}`},
		{"missing email", `{"wid":"ws123","lids":["list1"]}`},
		{"missing lids", `{"wid":"ws123","email":"test@example.com"}`},
		{"malformed json", `{"wid":`},
	}
	for _, rc := range rejectCases {
		t.Run("rejects invalid JSON body: "+rc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "/unsubscribe", strings.NewReader(rc.body))
			req.Header.Set("Content-Type", "application/json")
			rec := httptest.NewRecorder()
			handler.handleUnsubscribe(rec, req)
			assert.Equal(t, http.StatusBadRequest, rec.Code)
		})
	}

	t.Run("service error returns 500", func(t *testing.T) {
		mockListService.EXPECT().
			UnsubscribeFromLists(gomock.Any(), gomock.Any(), false).
			Return(errors.New("unsubscribe failed"))

		body := `{"wid":"ws123","email":"test@example.com","email_hmac":"deadbeef","lids":["list1"]}`
		req := httptest.NewRequest(http.MethodPost, "/unsubscribe", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		handler.handleUnsubscribe(rec, req)
		assert.Equal(t, http.StatusInternalServerError, rec.Code)
		assert.JSONEq(t, `{"error":"Failed to unsubscribe from lists"}`, rec.Body.String())
	})
}

// Mock logger for testing
type mockLogger struct {
}

func (l *mockLogger) Debug(msg string) {}
func (l *mockLogger) Info(msg string)  {}
func (l *mockLogger) Warn(msg string)  {}
func (l *mockLogger) Error(msg string) {}
func (l *mockLogger) Fatal(msg string) {}

func (l *mockLogger) WithField(key string, value interface{}) logger.Logger {
	return l
}

func (l *mockLogger) WithFields(fields map[string]interface{}) logger.Logger {
	return l
}

func (l *mockLogger) WithError(err error) logger.Logger {
	return l
}

func (l *mockLogger) GetLevel() string {
	return "debug"
}

func (l *mockLogger) SetLevel(level string) {}

// Test NewNotificationCenterHandler function
func TestNewNotificationCenterHandler(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockService := mocks.NewMockNotificationCenterService(ctrl)
	mockListService := mocks.NewMockListService(ctrl)
	mockLogger := &mockLogger{}

	handler := NewNotificationCenterHandler(mockService, &listServiceStub{MockListService: mockListService}, mockLogger, nil)

	assert.NotNil(t, handler)
	assert.Equal(t, mockService, handler.service)
	assert.Equal(t, mockListService, handler.listService.(*listServiceStub).MockListService)
	assert.Equal(t, mockLogger, handler.logger)
}

func TestNotificationCenterHandler_handleUpdatePreferences(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockService := mocks.NewMockNotificationCenterService(ctrl)
	mockListService := mocks.NewMockListService(ctrl)
	mockLogger := &mockLogger{}
	handler := NewNotificationCenterHandler(mockService, &listServiceStub{MockListService: mockListService}, mockLogger, nil)

	tests := []struct {
		name               string
		requestBody        interface{}
		setupMock          func()
		expectedStatusCode int
		expectedResponse   string
	}{
		{
			name:               "invalid JSON body",
			requestBody:        "not json",
			setupMock:          func() {},
			expectedStatusCode: http.StatusBadRequest,
			expectedResponse:   `{"error":"Invalid request body"}`,
		},
		{
			name:               "validation failure - missing fields",
			requestBody:        map[string]interface{}{"language": "fr"},
			setupMock:          func() {},
			expectedStatusCode: http.StatusBadRequest,
			expectedResponse:   `{"error":"workspace_id is required"}`,
		},
		{
			name: "validation failure - no language or timezone",
			requestBody: map[string]interface{}{
				"workspace_id": "ws123",
				"email":        "test@example.com",
				"email_hmac":   "hmac",
			},
			setupMock:          func() {},
			expectedStatusCode: http.StatusBadRequest,
			expectedResponse:   `{"error":"at least one of language, timezone, tracking_opens_consent or tracking_clicks_consent must be provided"}`,
		},
		{
			name: "service returns HMAC error",
			requestBody: domain.UpdateContactPreferencesRequest{
				WorkspaceID: "ws123",
				Email:       "test@example.com",
				EmailHMAC:   "invalid",
				Language:    "fr",
			},
			setupMock: func() {
				mockService.EXPECT().
					UpdateContactPreferences(gomock.Any(), gomock.Any()).
					Return(errors.New("invalid email verification"))
			},
			expectedStatusCode: http.StatusUnauthorized,
			expectedResponse:   `{"error":"Unauthorized: invalid verification"}`,
		},
		{
			name: "service returns other error",
			requestBody: domain.UpdateContactPreferencesRequest{
				WorkspaceID: "ws123",
				Email:       "test@example.com",
				EmailHMAC:   "valid",
				Language:    "fr",
			},
			setupMock: func() {
				mockService.EXPECT().
					UpdateContactPreferences(gomock.Any(), gomock.Any()).
					Return(errors.New("database error"))
			},
			expectedStatusCode: http.StatusInternalServerError,
			expectedResponse:   `{"error":"Failed to update contact preferences"}`,
		},
		{
			name: "contact not found answers 404",
			requestBody: domain.UpdateContactPreferencesRequest{
				WorkspaceID: "ws123",
				Email:       "deleted@example.com",
				EmailHMAC:   "valid",
				Language:    "fr",
			},
			setupMock: func() {
				mockService.EXPECT().
					UpdateContactPreferences(gomock.Any(), gomock.Any()).
					Return(domain.ErrContactNotFound)
			},
			expectedStatusCode: http.StatusNotFound,
			expectedResponse:   `{"error":"Contact not found"}`,
		},
		{
			name: "tracking consent alone is a valid update",
			requestBody: domain.UpdateContactPreferencesRequest{
				WorkspaceID:           "ws123",
				Email:                 "test@example.com",
				EmailHMAC:             "valid",
				TrackingOpensConsent:  domain.TrackingConsentDenied,
				TrackingClicksConsent: domain.TrackingConsentDenied,
				ConsentSource:         domain.TrackingConsentSourceEmailLink,
			},
			setupMock: func() {
				mockService.EXPECT().
					UpdateContactPreferences(gomock.Any(), gomock.Any()).
					DoAndReturn(func(_ context.Context, req *domain.UpdateContactPreferencesRequest) error {
						assert.Equal(t, domain.TrackingConsentSourceEmailLink, req.ConsentSource)
						return nil
					})
			},
			expectedStatusCode: http.StatusOK,
			expectedResponse:   `{"success":true}`,
		},
		{
			name: "unknown is not accepted from the public endpoint",
			requestBody: domain.UpdateContactPreferencesRequest{
				WorkspaceID:          "ws123",
				Email:                "test@example.com",
				EmailHMAC:            "valid",
				TrackingOpensConsent: "unknown",
			},
			setupMock:          func() {},
			expectedStatusCode: http.StatusBadRequest,
			expectedResponse:   `{"error":"tracking_opens_consent: invalid tracking consent \"unknown\": must be \"granted\" or \"denied\""}`,
		},
		{
			name: "successful update",
			requestBody: domain.UpdateContactPreferencesRequest{
				WorkspaceID: "ws123",
				Email:       "test@example.com",
				EmailHMAC:   "valid",
				Language:    "fr",
				Timezone:    "Europe/Paris",
			},
			setupMock: func() {
				mockService.EXPECT().
					UpdateContactPreferences(gomock.Any(), gomock.Any()).
					Return(nil)
			},
			expectedStatusCode: http.StatusOK,
			expectedResponse:   `{"success":true}`,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			tc.setupMock()

			var body []byte
			var err error
			switch v := tc.requestBody.(type) {
			case string:
				body = []byte(v)
			default:
				body, err = json.Marshal(tc.requestBody)
				require.NoError(t, err)
			}

			req := httptest.NewRequest(http.MethodPost, "/preferences", bytes.NewBuffer(body))
			req.Header.Set("Content-Type", "application/json")
			rec := httptest.NewRecorder()

			handler.handlePreferences(rec, req)

			assert.Equal(t, tc.expectedStatusCode, rec.Code)
			assert.JSONEq(t, tc.expectedResponse, rec.Body.String())
		})
	}
}

func TestNotificationCenterHandler_handleUpdatePreferences_RateLimiting(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockService := mocks.NewMockNotificationCenterService(ctrl)
	mockListService := mocks.NewMockListService(ctrl)
	mockLogger := &mockLogger{}

	rl := ratelimiter.NewRateLimiter()
	defer rl.Stop()
	// Allow only 1 request per 60s window
	rl.SetPolicy("preferences:email", 1, 60*time.Second)
	rl.SetPolicy("preferences:ip", 1, 60*time.Second)

	handler := NewNotificationCenterHandler(mockService, &listServiceStub{MockListService: mockListService}, mockLogger, rl)

	validReq := domain.UpdateContactPreferencesRequest{
		WorkspaceID: "ws123",
		Email:       "ratelimit@example.com",
		EmailHMAC:   "valid",
		Language:    "fr",
	}

	// First request should succeed
	mockService.EXPECT().
		UpdateContactPreferences(gomock.Any(), gomock.Any()).
		Return(nil)

	body, err := json.Marshal(validReq)
	require.NoError(t, err)

	req := httptest.NewRequest(http.MethodPost, "/preferences", bytes.NewBuffer(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	handler.handlePreferences(rec, req)
	assert.Equal(t, http.StatusOK, rec.Code)

	// Second request should be rate limited
	body, err = json.Marshal(validReq)
	require.NoError(t, err)

	req = httptest.NewRequest(http.MethodPost, "/preferences", bytes.NewBuffer(body))
	req.Header.Set("Content-Type", "application/json")
	rec = httptest.NewRecorder()
	handler.handlePreferences(rec, req)
	assert.Equal(t, http.StatusTooManyRequests, rec.Code)
	assert.NotEmpty(t, rec.Header().Get("Retry-After"))
}

func TestNotificationCenterHandler_handleHealth(t *testing.T) {
	// Test NotificationCenterHandler.handleHealth - this was at 0% coverage
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockService := mocks.NewMockNotificationCenterService(ctrl)
	mockListService := mocks.NewMockListService(ctrl)
	mockLogger := &mockLogger{}
	handler := NewNotificationCenterHandler(mockService, &listServiceStub{MockListService: mockListService}, mockLogger, nil)

	// Initialize connection manager for testing
	cfg := &config.Config{
		Database: config.DatabaseConfig{
			MaxConnections:      100,
			MaxConnectionsPerDB: 10,
		},
	}
	mockDB, _, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = mockDB.Close() }()

	err = pkgDatabase.InitializeConnectionManager(cfg, mockDB)
	require.NoError(t, err)
	defer pkgDatabase.ResetConnectionManager()

	t.Run("successful health check", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/health", nil)
		w := httptest.NewRecorder()

		handler.handleHealth(w, req)

		assert.Equal(t, http.StatusOK, w.Code)
		var response map[string]interface{}
		err := json.Unmarshal(w.Body.Bytes(), &response)
		require.NoError(t, err)
		assert.Contains(t, response, "max_connections")
		assert.Contains(t, response, "system_connections")
	})

	t.Run("method not allowed", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, "/health", nil)
		w := httptest.NewRecorder()

		handler.handleHealth(w, req)

		assert.Equal(t, http.StatusMethodNotAllowed, w.Code)
	})
}

func TestNotificationCenterHandler_handleHealthz(t *testing.T) {
	// Test NotificationCenterHandler.handleHealthz - this was at 0% coverage
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockService := mocks.NewMockNotificationCenterService(ctrl)
	mockListService := mocks.NewMockListService(ctrl)
	mockLogger := &mockLogger{}
	handler := NewNotificationCenterHandler(mockService, &listServiceStub{MockListService: mockListService}, mockLogger, nil)

	// Initialize connection manager for testing
	cfg := &config.Config{
		Database: config.DatabaseConfig{
			MaxConnections:      100,
			MaxConnectionsPerDB: 10,
		},
	}
	mockDB, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = mockDB.Close() }()

	// Mock ping query for healthz check
	mock.ExpectPing()

	err = pkgDatabase.InitializeConnectionManager(cfg, mockDB)
	require.NoError(t, err)
	defer pkgDatabase.ResetConnectionManager()

	t.Run("successful healthz check", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/healthz", nil)
		w := httptest.NewRecorder()

		handler.handleHealthz(w, req)

		// May return OK or ServiceUnavailable depending on DB ping
		assert.True(t, w.Code == http.StatusOK || w.Code == http.StatusServiceUnavailable)
	})

	t.Run("method not allowed", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, "/healthz", nil)
		w := httptest.NewRecorder()

		handler.handleHealthz(w, req)

		assert.Equal(t, http.StatusMethodNotAllowed, w.Code)
	})
}

// TestNotificationCenterHandler_PreferencesScopedByUnsubscribeToken pins the
// server side for links that carry the list-scoped token: the answer is scoped to
// the one list the token signs whatever the unsigned action parameter says (or
// omits), an invalid token is 401 with no fallback to the full answer, and a
// private linked list is still named - read through the repository, not the
// authenticated service a public request cannot satisfy.
func TestNotificationCenterHandler_PreferencesScopedByUnsubscribeToken(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	newHandlerWithMocks := func() (*NotificationCenterHandler, *mocks.MockNotificationCenterService, *mocks.MockListService) {
		mockService := mocks.NewMockNotificationCenterService(ctrl)
		mockListService := mocks.NewMockListService(ctrl)
		handler := NewNotificationCenterHandler(mockService, &listServiceStub{MockListService: mockListService}, &mockLogger{}, nil)
		return handler, mockService, mockListService
	}

	fullResponse := func() *domain.ContactPreferencesResponse {
		contact := &domain.Contact{
			Email: "test@example.com",
			ContactLists: []*domain.ContactList{
				{Email: "test@example.com", ListID: "list1", ListName: "Kanga welcome"},
				{Email: "test@example.com", ListID: "list2", ListName: "Partner offers"},
			},
		}
		return &domain.ContactPreferencesResponse{
			Contact:      contact,
			PublicLists:  []*domain.List{{ID: "list1", Name: "Kanga welcome"}, {ID: "list2", Name: "Partner offers"}},
			ContactLists: contact.ContactLists,
		}
	}

	const ut = "token-for-list1"
	const utQuery = "workspace_id=ws123&email=test%40example.com&ut=" + ut + "&lid=list1"

	scopedAnswer := func(t *testing.T, rec *httptest.ResponseRecorder) {
		require.Equal(t, http.StatusOK, rec.Code)
		var response domain.ContactPreferencesResponse
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &response))
		require.Len(t, response.PublicLists, 1)
		assert.Equal(t, "list1", response.PublicLists[0].ID)
		require.Len(t, response.ContactLists, 1)
		assert.Equal(t, "list1", response.ContactLists[0].ListID)
		require.Len(t, response.Contact.ContactLists, 1)
		assert.Equal(t, "list1", response.Contact.ContactLists[0].ListID)
		require.NotNil(t, response.UnsubscribeList)
		assert.Equal(t, "list1", response.UnsubscribeList.ID)
		assert.NotContains(t, rec.Body.String(), "Partner offers")
		assert.NotContains(t, rec.Body.String(), "list2")
	}

	expectTokenPreferences := func(mockService *mocks.MockNotificationCenterService) {
		mockService.EXPECT().
			GetContactPreferencesForUnsubscribeToken(gomock.Any(), "ws123", "test@example.com", "list1", ut).
			Return(fullResponse(), nil)
	}

	// The action parameter is unsigned and client-chosen: with a token it must not
	// matter. Dropping it, or setting it to something else, keeps the scoped answer.
	for _, action := range []string{"", "unsubscribe", "confirm_unsubscribe", "tracking", "preferences"} {
		query := utQuery
		if action != "" {
			query += "&action=" + action
		}
		t.Run("action="+action+" stays scoped to the signed list", func(t *testing.T) {
			handler, mockService, _ := newHandlerWithMocks()
			expectTokenPreferences(mockService)

			req := httptest.NewRequest(http.MethodGet, "/preferences?"+query, nil)
			rec := httptest.NewRecorder()
			handler.handleGetPreferences(rec, req)

			scopedAnswer(t, rec)
		})
	}

	t.Run("an invalid token is 401, never a fallback to the full answer", func(t *testing.T) {
		handler, mockService, _ := newHandlerWithMocks()
		mockService.EXPECT().
			GetContactPreferencesForUnsubscribeToken(gomock.Any(), "ws123", "test@example.com", "list1", "wrong-token").
			Return(nil, errors.New("invalid email verification"))

		req := httptest.NewRequest(http.MethodGet,
			"/preferences?workspace_id=ws123&email=test%40example.com&ut=wrong-token&lid=list1", nil)
		rec := httptest.NewRecorder()
		handler.handleGetPreferences(rec, req)

		assert.Equal(t, http.StatusUnauthorized, rec.Code)
		assert.JSONEq(t, `{"error":"Unauthorized: invalid verification"}`, rec.Body.String())
	})

	t.Run("a token without the list it signs is a 400", func(t *testing.T) {
		handler, _, _ := newHandlerWithMocks()

		req := httptest.NewRequest(http.MethodGet,
			"/preferences?workspace_id=ws123&email=test%40example.com&ut=token-for-list1", nil)
		rec := httptest.NewRecorder()
		handler.handleGetPreferences(rec, req)

		assert.Equal(t, http.StatusBadRequest, rec.Code)
	})

	t.Run("names a private linked list through the repository read", func(t *testing.T) {
		handler, mockService, mockListService := newHandlerWithMocks()
		contact := &domain.Contact{
			Email: "test@example.com",
			ContactLists: []*domain.ContactList{
				{Email: "test@example.com", ListID: "list2", ListName: "Partner offers"},
			},
		}
		mockService.EXPECT().
			GetContactPreferencesForUnsubscribeToken(gomock.Any(), "ws123", "test@example.com", "private1", "token-for-private1").
			Return(&domain.ContactPreferencesResponse{
				Contact:      contact,
				PublicLists:  nil,
				ContactLists: contact.ContactLists,
			}, nil)
		// The unauthenticated name read, not GetListByID: gomock fails the test if
		// the handler reaches for the console-authenticated service
		mockListService.EXPECT().
			GetListNameByID(gomock.Any(), "ws123", "private1").
			Return(&domain.List{ID: "private1", Name: "Kanga Pokies news"}, nil)

		req := httptest.NewRequest(http.MethodGet,
			"/preferences?workspace_id=ws123&email=test%40example.com&ut=token-for-private1&lid=private1", nil)
		rec := httptest.NewRecorder()
		handler.handleGetPreferences(rec, req)

		require.Equal(t, http.StatusOK, rec.Code)
		var response domain.ContactPreferencesResponse
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &response))
		assert.Empty(t, response.PublicLists)
		assert.Empty(t, response.ContactLists)
		require.NotNil(t, response.UnsubscribeList)
		assert.Equal(t, "Kanga Pokies news", response.UnsubscribeList.Name)
		assert.NotContains(t, rec.Body.String(), "Partner offers")
	})
}

// TestNotificationCenterHandler_handleUnsubscribe_Token pins the token rules on the
// SPA unsubscribe endpoint: one list - the one the token signs - and never all,
// never two, never the legacy HMAC alongside.
func TestNotificationCenterHandler_handleUnsubscribe_Token(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockService := mocks.NewMockNotificationCenterService(ctrl)
	mockListService := mocks.NewMockListService(ctrl)
	handler := NewNotificationCenterHandler(mockService, &listServiceStub{MockListService: mockListService}, &mockLogger{}, nil)

	post := func(body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/unsubscribe", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		handler.handleUnsubscribe(rec, req)
		return rec
	}

	t.Run("a valid token reaches the service for its one list", func(t *testing.T) {
		var captured *domain.UnsubscribeFromListsRequest
		mockListService.EXPECT().
			UnsubscribeFromLists(gomock.Any(), gomock.Any(), false).
			DoAndReturn(func(_ context.Context, p *domain.UnsubscribeFromListsRequest, _ bool) error {
				captured = p
				return nil
			})

		rec := post(`{"wid":"ws123","email":"test@example.com","ut":"token","lids":["list1"],"mid":"msg-1"}`)
		assert.Equal(t, http.StatusOK, rec.Code)
		require.NotNil(t, captured)
		assert.Equal(t, "token", captured.UnsubscribeToken)
		assert.Empty(t, captured.EmailHMAC)
		assert.Equal(t, []string{"list1"}, captured.ListIDs)
	})

	// Structural refusals happen in the handler: no service call (gomock fails the
	// test if one happens), so the token is never even verified for a wider ask.
	structuralRejects := []struct{ name, body string }{
		{"token with all", `{"wid":"ws123","email":"test@example.com","ut":"token","all":true}`},
		{"token with lids and all", `{"wid":"ws123","email":"test@example.com","ut":"token","lids":["list1"],"all":true}`},
		{"token with two lids", `{"wid":"ws123","email":"test@example.com","ut":"token","lids":["list1","list2"]}`},
		{"token without lids", `{"wid":"ws123","email":"test@example.com","ut":"token"}`},
		{"token with the legacy email HMAC", `{"wid":"ws123","email":"test@example.com","ut":"token","email_hmac":"deadbeef","lids":["list1"]}`},
		// all names no list: with lids it is refused, never read as all (the service ignored lids)
		{"email HMAC with lids and all", `{"wid":"ws123","email":"test@example.com","email_hmac":"deadbeef","lids":["list1"],"all":true}`},
	}
	for _, rc := range structuralRejects {
		t.Run("rejects "+rc.name, func(t *testing.T) {
			rec := post(rc.body)
			assert.Equal(t, http.StatusBadRequest, rec.Code)
		})
	}

	t.Run("a token that does not sign the posted list is 401", func(t *testing.T) {
		mockListService.EXPECT().
			UnsubscribeFromLists(gomock.Any(), gomock.Any(), false).
			Return(errors.New("invalid unsubscribe token"))

		rec := post(`{"wid":"ws123","email":"test@example.com","ut":"token","lids":["other-list"]}`)
		assert.Equal(t, http.StatusUnauthorized, rec.Code)
		assert.JSONEq(t, `{"error":"Unauthorized: invalid verification"}`, rec.Body.String())
	})
}

// TestNotificationCenterHandler_OneClickNeverAll pins the RFC 8058 rule from the
// round-2 review: one-click is a single-list action by construction (the header
// URL names one list), so no credential - email HMAC or list-scoped token - and no
// request shape may turn it into an unsubscribe-all.
func TestNotificationCenterHandler_OneClickNeverAll(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	mockService := mocks.NewMockNotificationCenterService(ctrl)
	mockListService := mocks.NewMockListService(ctrl)
	handler := NewNotificationCenterHandler(mockService, &listServiceStub{MockListService: mockListService}, &mockLogger{}, nil)

	// The JSON shim branch read the body with FromJSONBody, which accepted all:
	// every all-shaped body must now be a 400 with no service call (gomock fails
	// the test if one happens).
	jsonRejects := []struct{ name, body string }{
		{"all with the email HMAC", `{"wid":"ws123","email":"test@example.com","email_hmac":"deadbeef","all":true}`},
		{"lids and all with the email HMAC", `{"wid":"ws123","email":"test@example.com","email_hmac":"deadbeef","lids":["list1"],"all":true}`},
		{"all with the list-scoped token", `{"wid":"ws123","email":"test@example.com","ut":"token","all":true}`},
		{"lids and all with the token", `{"wid":"ws123","email":"test@example.com","ut":"token","lids":["list1"],"all":true}`},
	}
	for _, jc := range jsonRejects {
		t.Run("rejects JSON "+jc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "/unsubscribe-oneclick", strings.NewReader(jc.body))
			req.Header.Set("Content-Type", "application/json")
			rec := httptest.NewRecorder()
			handler.handleUnsubscribeOneClick(rec, req)
			assert.Equal(t, http.StatusBadRequest, rec.Code)
		})
	}

	// A one-click POST on a link that carries the token still works, and still
	// names exactly one list.
	t.Run("token one-click POST unsubscribes its one list", func(t *testing.T) {
		var captured *domain.UnsubscribeFromListsRequest
		mockListService.EXPECT().
			UnsubscribeFromLists(gomock.Any(), gomock.Any(), false).
			DoAndReturn(func(_ context.Context, p *domain.UnsubscribeFromListsRequest, _ bool) error {
				captured = p
				return nil
			})

		req := httptest.NewRequest(http.MethodPost,
			"/unsubscribe-oneclick?wid=ws123&email=test%40example.com&ut=token&lids=list1&mid=msg-1",
			strings.NewReader("List-Unsubscribe=One-Click"))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		rec := httptest.NewRecorder()
		handler.handleUnsubscribeOneClick(rec, req)

		assert.Equal(t, http.StatusOK, rec.Code)
		require.NotNil(t, captured)
		assert.Equal(t, "token", captured.UnsubscribeToken)
		assert.Empty(t, captured.EmailHMAC)
		assert.Equal(t, []string{"list1"}, captured.ListIDs)
	})

	// The form path (RFC 8058) must refuse all too, wherever it is carried: its
	// form field used to be ignored, so the request passed as a one-list unsubscribe.
	formRejects := []struct{ name, query, contentType, body string }{
		{"all in the form body with the email HMAC", "wid=ws123&email=test%40example.com&email_hmac=deadbeef&lids=list1",
			"application/x-www-form-urlencoded", "List-Unsubscribe=One-Click&all=true"},
		{"all in the form body with the token", "wid=ws123&email=test%40example.com&ut=token&lids=list1",
			"application/x-www-form-urlencoded", "List-Unsubscribe=One-Click&all=true"},
		{"all in the query", "wid=ws123&email=test%40example.com&email_hmac=deadbeef&lids=list1&all=true",
			"application/x-www-form-urlencoded", "List-Unsubscribe=One-Click"},
		{"all in a multipart body", "wid=ws123&email=test%40example.com&ut=token&lids=list1",
			"multipart/form-data; boundary=XX",
			"--XX\r\nContent-Disposition: form-data; name=\"List-Unsubscribe\"\r\n\r\nOne-Click\r\n--XX\r\nContent-Disposition: form-data; name=\"all\"\r\n\r\ntrue\r\n--XX--\r\n"},
		{"all in a multipart body, unquoted name", "wid=ws123&email=test%40example.com&email_hmac=deadbeef&lids=list1",
			"multipart/form-data; boundary=XX",
			"--XX\r\nContent-Disposition: form-data; name=\"List-Unsubscribe\"\r\n\r\nOne-Click\r\n--XX\r\nContent-Disposition: form-data; name=all\r\n\r\ntrue\r\n--XX--\r\n"},
	}
	for _, fc := range formRejects {
		t.Run("rejects form "+fc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "/unsubscribe-oneclick?"+fc.query, strings.NewReader(fc.body))
			req.Header.Set("Content-Type", fc.contentType)
			rec := httptest.NewRecorder()
			handler.handleUnsubscribeOneClick(rec, req)
			assert.Equal(t, http.StatusBadRequest, rec.Code)
		})
	}

	t.Run("token one-click POST with two lids is a 400", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost,
			"/unsubscribe-oneclick?wid=ws123&email=test%40example.com&ut=token&lids=list1&lids=list2",
			strings.NewReader("List-Unsubscribe=One-Click"))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		rec := httptest.NewRecorder()
		handler.handleUnsubscribeOneClick(rec, req)
		assert.Equal(t, http.StatusBadRequest, rec.Code)
	})

	// A GET on a token link redirects to the confirmation page carrying the token
	// (not the email HMAC), so the page authenticates the same way the email did.
	t.Run("GET on a token link forwards the token to the confirmation page", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet,
			"/unsubscribe-oneclick?wid=ws123&email=test%40example.com&ut=token&lids=list1&mid=msg-1", nil)
		rec := httptest.NewRecorder()
		handler.handleUnsubscribeOneClick(rec, req)

		assert.Equal(t, http.StatusSeeOther, rec.Code)
		location, err := url.Parse(rec.Header().Get("Location"))
		require.NoError(t, err)
		assert.Equal(t, "/notification-center", location.Path)
		assert.Equal(t, "token", location.Query().Get("ut"))
		assert.Equal(t, "list1", location.Query().Get("lid"))
		assert.Equal(t, "confirm_unsubscribe", location.Query().Get("action"))
		assert.Empty(t, location.Query().Get("email_hmac"))
	})
}
