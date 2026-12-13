package http

import (
	"net/http"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/http/middleware"
	"github.com/Notifuse/notifuse/pkg/logger"
)

// SendDecisionHandler exposes the counts of the comparison of the send decision (docs/send-decision-shadow.md), for Ops and the checker.
type SendDecisionHandler struct {
	service      domain.SendDecisionService
	logger       logger.Logger
	getJWTSecret func() ([]byte, error)
}

// NewSendDecisionHandler creates a SendDecisionHandler.
func NewSendDecisionHandler(service domain.SendDecisionService, getJWTSecret func() ([]byte, error), log logger.Logger) *SendDecisionHandler {
	return &SendDecisionHandler{service: service, logger: log, getJWTSecret: getJWTSecret}
}

// RegisterRoutes registers GET /api/sendDecision.differences.
func (h *SendDecisionHandler) RegisterRoutes(mux *http.ServeMux) {
	requireAuth := middleware.NewAuthMiddleware(h.getJWTSecret).RequireAuth()
	mux.Handle("/api/sendDecision.differences", requireAuth(http.HandlerFunc(h.handleDifferences)))
}

// GET /api/sendDecision.differences?workspace_id=... answers the last 14 days of the comparison by hour, the totals by name, the newest
// example of every unexplained kind and the hours with no question while emails were sent. It reads two small tables.
func (h *SendDecisionHandler) handleDifferences(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		WriteJSONError(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	workspaceID := r.URL.Query().Get("workspace_id")
	if workspaceID == "" {
		WriteJSONError(w, "workspace_id is required", http.StatusBadRequest)
		return
	}
	report, err := h.service.Differences(r.Context(), workspaceID)
	if err != nil {
		if writeServiceError(w, err, "Failed to read the differences of the send decision") {
			return
		}
		h.logger.WithField("workspace_id", workspaceID).WithField("error", err.Error()).Error("Failed to read the differences of the send decision")
		WriteJSONError(w, "Failed to read the differences of the send decision", http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusOK, report)
}
