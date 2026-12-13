package http

import (
	"encoding/json"
	"errors"
	"net/http"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/http/middleware"
	"github.com/Notifuse/notifuse/pkg/logger"
)

// MarketingPauseHandler exposes the switch that pauses all marketing of a workspace.
type MarketingPauseHandler struct {
	service      domain.MarketingPauseService
	logger       logger.Logger
	getJWTSecret func() ([]byte, error)
	isDemo       bool
}

// NewMarketingPauseHandler creates a MarketingPauseHandler.
func NewMarketingPauseHandler(service domain.MarketingPauseService, getJWTSecret func() ([]byte, error), logger logger.Logger, isDemo bool) *MarketingPauseHandler {
	return &MarketingPauseHandler{service: service, logger: logger, getJWTSecret: getJWTSecret, isDemo: isDemo}
}

// RegisterRoutes registers the endpoints of the pause of all marketing.
func (h *MarketingPauseHandler) RegisterRoutes(mux *http.ServeMux) {
	requireAuth := middleware.NewAuthMiddleware(h.getJWTSecret).RequireAuth()
	mux.Handle("/api/marketingPause.set", middleware.RestrictedInDemo(h.isDemo)(requireAuth(http.HandlerFunc(h.handleSet))))
	mux.Handle("/api/marketingPause.get", requireAuth(http.HandlerFunc(h.handleGet)))
}

// POST /api/marketingPause.set switches the pause on or off and answers it with the number of emails waiting.
func (h *MarketingPauseHandler) handleSet(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		WriteJSONError(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var req domain.SetMarketingPauseRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		WriteJSONError(w, "Invalid request body", http.StatusBadRequest)
		return
	}
	answer, err := h.service.Set(r.Context(), req)
	if err != nil {
		h.writeError(w, err, req.WorkspaceID, "Failed to pause or resume all marketing")
		return
	}
	writeJSON(w, http.StatusOK, answer)
}

// GET /api/marketingPause.get?workspace_id=... answers the switch; count=1 adds how many emails wait. Open
// pages ask it once a minute, so it counts only when asked.
func (h *MarketingPauseHandler) handleGet(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		WriteJSONError(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	query := r.URL.Query()
	workspaceID := query.Get("workspace_id")
	if workspaceID == "" {
		WriteJSONError(w, "workspace_id is required", http.StatusBadRequest)
		return
	}
	answer, err := h.service.Get(r.Context(), workspaceID, query.Get("count") == "1")
	if err != nil {
		h.writeError(w, err, workspaceID, "Failed to read the pause of all marketing")
		return
	}
	writeJSON(w, http.StatusOK, answer)
}

func (h *MarketingPauseHandler) writeError(w http.ResponseWriter, err error, workspaceID, fallback string) {
	var validationErr domain.ValidationError
	var unauthorized *domain.ErrUnauthorized
	switch {
	case errors.As(err, &validationErr):
		WriteJSONError(w, validationErr.Message, http.StatusBadRequest)
	case errors.As(err, &unauthorized):
		WriteJSONError(w, unauthorized.Message, http.StatusForbidden)
	case writeServiceError(w, err, fallback):
	default:
		h.logger.WithField("workspace_id", workspaceID).WithField("error", err.Error()).Error(fallback)
		WriteJSONError(w, fallback, http.StatusInternalServerError)
	}
}
