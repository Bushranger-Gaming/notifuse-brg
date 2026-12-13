package http

import (
	"encoding/json"
	"io"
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
	isDemo       bool
}

// NewSendDecisionHandler creates a SendDecisionHandler.
func NewSendDecisionHandler(service domain.SendDecisionService, getJWTSecret func() ([]byte, error), log logger.Logger, isDemo bool) *SendDecisionHandler {
	return &SendDecisionHandler{service: service, logger: log, getJWTSecret: getJWTSecret, isDemo: isDemo}
}

// RegisterRoutes registers GET /api/sendDecision.differences and POST /api/sendDecision.setShadow.
func (h *SendDecisionHandler) RegisterRoutes(mux *http.ServeMux) {
	requireAuth := middleware.NewAuthMiddleware(h.getJWTSecret).RequireAuth()
	mux.Handle("/api/sendDecision.differences", requireAuth(http.HandlerFunc(h.handleDifferences)))
	mux.Handle("/api/sendDecision.setShadow", middleware.RestrictedInDemo(h.isDemo)(requireAuth(http.HandlerFunc(h.handleSetShadow))))
}

// POST /api/sendDecision.setShadow switches the comparison on or off. The body holds workspace_id and decision_shadow and nothing else: one
// with another field is refused whole, so that no other sending rule can seem to have been changed here.
func (h *SendDecisionHandler) handleSetShadow(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		WriteJSONError(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096))
	decoder.DisallowUnknownFields()
	var req domain.SetDecisionShadowRequest
	if err := decoder.Decode(&req); err != nil {
		WriteJSONError(w, "Invalid request body: it holds workspace_id and decision_shadow, and no other field", http.StatusBadRequest)
		return
	}
	if _, err := decoder.Token(); err != io.EOF {
		WriteJSONError(w, "Invalid request body: there is more after the first object", http.StatusBadRequest)
		return
	}
	if err := req.Validate(); err != nil {
		WriteJSONError(w, err.Error(), http.StatusBadRequest)
		return
	}
	change, err := h.service.SetShadow(r.Context(), req)
	if err != nil {
		if writeServiceError(w, err, "Failed to switch the comparison of the send decision") {
			return
		}
		h.logger.WithField("workspace_id", req.WorkspaceID).WithField("error", err.Error()).Error("Failed to switch the comparison of the send decision")
		WriteJSONError(w, "Failed to switch the comparison of the send decision", http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusOK, change)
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
