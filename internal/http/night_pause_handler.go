package http

import (
	"encoding/json"
	"errors"
	"net/http"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/http/middleware"
	"github.com/Notifuse/notifuse/pkg/logger"
)

// NightPauseHandler exposes the night pause settings of a workspace: the one audited route
// that writes a level's own setting, and the list the console reads.
type NightPauseHandler struct {
	service      domain.NightPauseService
	logger       logger.Logger
	getJWTSecret func() ([]byte, error)
	isDemo       bool
}

// NewNightPauseHandler creates a NightPauseHandler.
func NewNightPauseHandler(
	service domain.NightPauseService,
	getJWTSecret func() ([]byte, error),
	logger logger.Logger,
	isDemo bool,
) *NightPauseHandler {
	return &NightPauseHandler{
		service:      service,
		logger:       logger,
		getJWTSecret: getJWTSecret,
		isDemo:       isDemo,
	}
}

// RegisterRoutes registers the night pause endpoints.
func (h *NightPauseHandler) RegisterRoutes(mux *http.ServeMux) {
	authMiddleware := middleware.NewAuthMiddleware(h.getJWTSecret)
	requireAuth := authMiddleware.RequireAuth()
	restrictedInDemo := middleware.RestrictedInDemo(h.isDemo)

	mux.Handle("/api/nightPause.set", restrictedInDemo(requireAuth(http.HandlerFunc(h.handleSet))))
	mux.Handle("/api/nightPause.list", requireAuth(http.HandlerFunc(h.handleList)))
}

// POST /api/nightPause.set writes one level's own setting and answers the setting as it now
// stands ("follow" when the write removed the row) and what is in force for the level now:
// the mode, the hours, which level's setting it is, whether it holds right now and when it
// lets go.
func (h *NightPauseHandler) handleSet(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		WriteJSONError(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	var req domain.SetNightPauseRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		WriteJSONError(w, "Invalid request body", http.StatusBadRequest)
		return
	}
	if err := req.Validate(); err != nil {
		WriteJSONError(w, err.Error(), http.StatusBadRequest)
		return
	}

	answer, err := h.service.Set(r.Context(), req, "")
	if err != nil {
		h.writeError(w, err, req.WorkspaceID, "Failed to write the night pause setting")
		return
	}
	writeJSON(w, http.StatusOK, answer)
}

// GET /api/nightPause.list?workspace_id=... answers the workspace's own rule with what it
// holds right now, and every level with a setting of its own that still sends.
func (h *NightPauseHandler) handleList(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		WriteJSONError(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	workspaceID := r.URL.Query().Get("workspace_id")
	if workspaceID == "" {
		WriteJSONError(w, "workspace_id is required", http.StatusBadRequest)
		return
	}

	answer, err := h.service.List(r.Context(), workspaceID)
	if err != nil {
		h.writeError(w, err, workspaceID, "Failed to list the night pause settings")
		return
	}
	writeJSON(w, http.StatusOK, answer)
}

func (h *NightPauseHandler) writeError(w http.ResponseWriter, err error, workspaceID, fallback string) {
	if writeServiceError(w, err, fallback) {
		return
	}
	var validationErr domain.ValidationError
	if errors.As(err, &validationErr) {
		WriteJSONError(w, validationErr.Message, http.StatusBadRequest)
		return
	}
	var notFound *domain.ErrNotFound
	if errors.As(err, &notFound) {
		WriteJSONError(w, notFound.Error(), http.StatusNotFound)
		return
	}
	var broadcastNotFound *domain.ErrBroadcastNotFound
	if errors.As(err, &broadcastNotFound) {
		WriteJSONError(w, broadcastNotFound.Error(), http.StatusNotFound)
		return
	}
	h.logger.WithField("workspace_id", workspaceID).WithField("error", err.Error()).Error(fallback)
	WriteJSONError(w, fallback, http.StatusInternalServerError)
}
