package http

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/domain/mocks"
	"github.com/golang/mock/gomock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Link scanners (Microsoft Safe Links, Proofpoint, Mimecast) and headless renderers open every
// link of a message with a GET or HEAD, and then load what the page it lands on asks for. No
// such request may change a subscription - not an unsubscribe link, not the double opt-in
// confirmation link: only a person's POST does. This registers the public routes on a mux, as
// the server does, and sends each of them the requests a scanner can send with the parameters
// of a real footer link and of a real confirmation link, with a list service that fails the
// test on any call - an unsubscribe or a subscribe has no expectation to meet.
func TestNotificationCenterHandler_GetAndHeadNeverChangeASubscription(t *testing.T) {
	const ut = "token-for-list1"
	// What notification_center/src/App.tsx asks for while it loads, and the link's own
	// parameters for the endpoints that are not for a GET at all
	footerQuery := url.Values{
		"workspace_id": {"ws123"}, "wid": {"ws123"}, "email": {"qa+get-safe@example.test"},
		"ut": {ut}, "lid": {"list1"}, "lids": {"list1"}, "mid": {"msg-1"},
	}
	preferencesQuery := func(action string) string {
		q := url.Values{}
		for k, v := range footerQuery {
			q[k] = v
		}
		q.Set("action", action)
		return q.Encode()
	}

	// The double opt-in link carries the email HMAC, not a list-scoped token
	const hmac = "hmac-of-the-address"
	confirmQuery := url.Values{
		"workspace_id": {"ws123"}, "wid": {"ws123"}, "email": {"qa+get-safe@example.test"},
		"email_hmac": {hmac}, "lid": {"list1"}, "lids": {"list1"}, "mid": {"msg-1"}, "action": {"confirm"},
	}.Encode()

	routes := []struct {
		name   string
		method string
		target string
		want   int
	}{
		{"the page's preferences request, footer link", http.MethodGet, "/preferences?" + preferencesQuery("unsubscribe"), http.StatusOK},
		{"the page's preferences request, header link", http.MethodGet, "/preferences?" + preferencesQuery("confirm_unsubscribe"), http.StatusOK},
		{"the page's preferences request, a token link edited to action=confirm", http.MethodGet, "/preferences?" + preferencesQuery("confirm"), http.StatusOK},
		{"the page's preferences request, double opt-in confirmation link", http.MethodGet, "/preferences?" + confirmQuery, http.StatusOK},
		{"the page's preferences request, HEAD", http.MethodHead, "/preferences?" + preferencesQuery("unsubscribe"), http.StatusMethodNotAllowed},
		{"the List-Unsubscribe URL, GET", http.MethodGet, "/unsubscribe-oneclick?" + footerQuery.Encode(), http.StatusSeeOther},
		{"the List-Unsubscribe URL, HEAD", http.MethodHead, "/unsubscribe-oneclick?" + footerQuery.Encode(), http.StatusSeeOther},
		{"unsubscribe, GET", http.MethodGet, "/unsubscribe?" + footerQuery.Encode(), http.StatusMethodNotAllowed},
		{"unsubscribe, HEAD", http.MethodHead, "/unsubscribe?" + footerQuery.Encode(), http.StatusMethodNotAllowed},
		{"subscribe, GET", http.MethodGet, "/subscribe?" + footerQuery.Encode(), http.StatusMethodNotAllowed},
		{"subscribe, HEAD", http.MethodHead, "/subscribe?" + footerQuery.Encode(), http.StatusMethodNotAllowed},
	}

	for _, route := range routes {
		t.Run(route.name, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			defer ctrl.Finish()
			mockService := mocks.NewMockNotificationCenterService(ctrl)
			// No expectation on the list service: UnsubscribeFromLists, SubscribeToLists and
			// every other call fail the test
			mockListService := mocks.NewMockListService(ctrl)
			handler := NewNotificationCenterHandler(mockService, &listServiceStub{MockListService: mockListService}, &mockLogger{}, nil)
			mux := http.NewServeMux()
			handler.RegisterRoutes(mux)

			// The preferences read is the one call the page's load makes into the service: with
			// the list-scoped token of an unsubscribe link, or with the email HMAC of the
			// double opt-in link
			if route.want == http.StatusOK {
				answer := &domain.ContactPreferencesResponse{
					Contact:      &domain.Contact{Email: "qa+get-safe@example.test"},
					PublicLists:  []*domain.List{{ID: "list1", Name: "Kanga welcome"}},
					ContactLists: []*domain.ContactList{{Email: "qa+get-safe@example.test", ListID: "list1", Status: domain.ContactListStatusPending}},
				}
				if strings.Contains(route.target, "email_hmac=") {
					mockService.EXPECT().
						GetContactPreferences(gomock.Any(), "ws123", "qa+get-safe@example.test", hmac).
						Return(answer, nil)
				} else {
					mockService.EXPECT().
						GetContactPreferencesForUnsubscribeToken(gomock.Any(), "ws123", "qa+get-safe@example.test", "list1", ut).
						Return(answer, nil)
				}
			}

			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, httptest.NewRequest(route.method, route.target, nil))

			assert.Equal(t, route.want, rec.Code)
			if route.want == http.StatusSeeOther {
				location, err := url.Parse(rec.Header().Get("Location"))
				require.NoError(t, err)
				assert.Equal(t, "/notification-center", location.Path)
				assert.Equal(t, "confirm_unsubscribe", location.Query().Get("action"),
					"the redirect lands on the page that asks first")
			}
		})
	}
}
