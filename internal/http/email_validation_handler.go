package http

import (
	"encoding/json"
	"net/http"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/http/middleware"
	"github.com/Notifuse/notifuse/pkg/logger"
)

// EmailValidationHandler serves the email validation routes: the connection test of the
// integration, the status of the probe, the upload jobs and the "check a list" page.
type EmailValidationHandler struct {
	service      domain.EmailValidationService
	getJWTSecret func() ([]byte, error)
	logger       logger.Logger
	isDemo       bool
}

// NewEmailValidationHandler creates the handler.
func NewEmailValidationHandler(service domain.EmailValidationService, getJWTSecret func() ([]byte, error), logger logger.Logger, isDemo bool) *EmailValidationHandler {
	return &EmailValidationHandler{service: service, getJWTSecret: getJWTSecret, logger: logger, isDemo: isDemo}
}

// RegisterRoutes registers the email validation endpoints.
func (h *EmailValidationHandler) RegisterRoutes(mux *http.ServeMux) {
	authMiddleware := middleware.NewAuthMiddleware(h.getJWTSecret)
	requireAuth := authMiddleware.RequireAuth()
	restrictedInDemo := middleware.RestrictedInDemo(h.isDemo)

	mux.Handle("/api/emailValidation.testConnection", restrictedInDemo(requireAuth(http.HandlerFunc(h.handleTestConnection))))
}

// POST /api/emailValidation.testConnection checks the fixed test address through the endpoint and
// token in the body (or the stored integration's) and answers what the probe said. A refused
// token, an unreachable endpoint and a verdict are all a 200 with the outcome in the body.
func (h *EmailValidationHandler) handleTestConnection(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		WriteJSONError(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var req domain.TestEmailValidationRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		WriteJSONError(w, "Invalid request body", http.StatusBadRequest)
		return
	}
	if err := req.Validate(); err != nil {
		WriteJSONError(w, err.Error(), http.StatusBadRequest)
		return
	}

	result, err := h.service.TestConnection(r.Context(), req)
	if err != nil {
		if writeServiceError(w, err, "You do not have access to this workspace") {
			return
		}
		// The request carries a token: the line names the failure, not the request.
		h.logger.WithField("error", err.Error()).Error("Failed to test the email validation connection")
		WriteJSONError(w, "Failed to test the connection", http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusOK, result)
}
