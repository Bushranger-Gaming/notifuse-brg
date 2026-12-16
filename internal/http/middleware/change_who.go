package middleware

import (
	"net/http"

	"github.com/google/uuid"

	"github.com/Notifuse/notifuse/internal/domain"
)

// ChangeRequestIDHeader carries the id of a request in and out.
const ChangeRequestIDHeader = "X-Request-ID"

// maxChangeRouteLength bounds the route a record holds.
const maxChangeRouteLength = 200

// NewChangeWhoMiddleware starts, for every request, what the record of changes says about a change made by it: the route and the request id.
// The authentication adds the user or the key once it knows them (RequireAuth), and the service adds the user's email when it has loaded
// the user. A request id the client sent is kept when it is at most 64 plain characters; otherwise the server makes one, and puts it in
// the request's own header, so everything further in the chain, and the response, name the same one.
func NewChangeWhoMiddleware() func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			requestID := r.Header.Get(ChangeRequestIDHeader)
			if !domain.ValidChangeRequestID(requestID) {
				requestID = uuid.New().String()
				r.Header.Set(ChangeRequestIDHeader, requestID)
			}
			w.Header().Set(ChangeRequestIDHeader, requestID)

			route := r.URL.Path
			if len(route) > maxChangeRouteLength {
				route = route[:maxChangeRouteLength]
			}
			ctx := domain.WithChangeWho(r.Context(), domain.ChangeWho{Route: route, RequestID: requestID})
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}
