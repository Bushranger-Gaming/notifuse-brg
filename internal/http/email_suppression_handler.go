package http

import (
	"encoding/json"
	"errors"
	"net/http"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/http/middleware"
	"github.com/Notifuse/notifuse/pkg/logger"
)

// EmailSuppressionHandler serves emailSuppressions.lift, the operator's way to undo a
// suppression that contactLists.suppress wrote.
type EmailSuppressionHandler struct {
	service      domain.EmailSuppressionService
	getJWTSecret func() ([]byte, error)
	logger       logger.Logger
}

// NewEmailSuppressionHandler creates the handler.
func NewEmailSuppressionHandler(service domain.EmailSuppressionService, getJWTSecret func() ([]byte, error), logger logger.Logger) *EmailSuppressionHandler {
	return &EmailSuppressionHandler{service: service, getJWTSecret: getJWTSecret, logger: logger}
}

// RegisterRoutes registers the email suppression endpoints.
func (h *EmailSuppressionHandler) RegisterRoutes(mux *http.ServeMux) {
	authMiddleware := middleware.NewAuthMiddleware(h.getJWTSecret)
	requireAuth := authMiddleware.RequireAuth()

	mux.Handle("/api/emailSuppressions.lift", requireAuth(http.HandlerFunc(h.handleLift)))
}

// handleLift deletes the address's suppression and answers with the audit row it wrote. An
// address with no suppression is a 404, so a script that lifts twice can tell. A block set by hand
// is a 409 unless the request names its source (the field source), and so is a source that is not the
// block's own.
func (h *EmailSuppressionHandler) handleLift(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		WriteJSONError(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	var req domain.LiftEmailSuppressionRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		h.logger.WithField("error", err.Error()).Error("Failed to decode request body")
		WriteJSONError(w, "Invalid request body", http.StatusBadRequest)
		return
	}

	workspaceID, email, reason, err := req.Validate()
	if err != nil {
		WriteJSONError(w, err.Error(), http.StatusBadRequest)
		return
	}

	lift, err := h.service.Lift(r.Context(), workspaceID, email, reason, req.Source)
	if err != nil {
		if errors.Is(err, domain.ErrEmailSuppressionNotFound) {
			WriteJSONError(w, "This address has no suppression", http.StatusNotFound)
			return
		}
		// A block set by hand, or a source that is not the block's: nothing was changed. The answer
		// carries the stored source so a caller can show it and name it.
		var wrongSource *domain.EmailSuppressionSourceError
		if errors.As(err, &wrongSource) {
			writeJSON(w, http.StatusConflict, map[string]interface{}{
				"error":   wrongSource.Error(),
				"source":  wrongSource.Source,
				"by_hand": wrongSource.ByHand,
			})
			return
		}
		if writeServiceError(w, err, "You do not have access to this workspace") {
			return
		}
		h.logger.WithField("error", err.Error()).Error("Failed to lift an email suppression")
		WriteJSONError(w, "Internal server error", http.StatusInternalServerError)
		return
	}

	writeJSON(w, http.StatusOK, map[string]interface{}{
		"success": true,
		"lift":    lift,
	})
}
