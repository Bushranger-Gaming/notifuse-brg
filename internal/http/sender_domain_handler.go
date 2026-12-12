package http

import (
	"encoding/json"
	"errors"
	"net/http"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/http/middleware"
	"github.com/Notifuse/notifuse/pkg/logger"
)

// SenderDomainHandler exposes the sender domains of a workspace: the page the console
// reads and the one audited route the warm-up controller and the domain checkers write
// through.
type SenderDomainHandler struct {
	service      domain.SenderDomainService
	logger       logger.Logger
	getJWTSecret func() ([]byte, error)
	isDemo       bool
}

// NewSenderDomainHandler creates a SenderDomainHandler.
func NewSenderDomainHandler(
	service domain.SenderDomainService,
	getJWTSecret func() ([]byte, error),
	logger logger.Logger,
	isDemo bool,
) *SenderDomainHandler {
	return &SenderDomainHandler{
		service:      service,
		logger:       logger,
		getJWTSecret: getJWTSecret,
		isDemo:       isDemo,
	}
}

// RegisterRoutes registers the sender domain endpoints.
func (h *SenderDomainHandler) RegisterRoutes(mux *http.ServeMux) {
	authMiddleware := middleware.NewAuthMiddleware(h.getJWTSecret)
	requireAuth := authMiddleware.RequireAuth()
	restrictedInDemo := middleware.RestrictedInDemo(h.isDemo)

	mux.Handle("/api/senderDomains.list", requireAuth(http.HandlerFunc(h.handleList)))
	mux.Handle("/api/senderDomains.update", restrictedInDemo(requireAuth(http.HandlerFunc(h.handleUpdate))))
}

// GET /api/senderDomains.list?workspace_id=... answers every sending domain of the
// workspace, with its record, the integrations that use it and its last 24 hours.
func (h *SenderDomainHandler) handleList(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		WriteJSONError(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	workspaceID := r.URL.Query().Get("workspace_id")
	if workspaceID == "" {
		WriteJSONError(w, "workspace_id is required", http.StatusBadRequest)
		return
	}

	views, err := h.service.List(r.Context(), workspaceID)
	if err != nil {
		h.writeError(w, err, workspaceID, "Failed to list sender domains")
		return
	}
	if views == nil {
		views = []domain.SenderDomainView{}
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{
		"sender_domains": views,
	})
}

// POST /api/senderDomains.update writes the fields the request names of one domain's
// record. The blocklist fields and vendor_info are written by API keys only. A write that
// releases held mail answers, under release, the numbers of the cancelling it did first;
// a preview request answers the same numbers and writes nothing.
func (h *SenderDomainHandler) handleUpdate(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		WriteJSONError(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	var req domain.UpdateSenderDomainRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		WriteJSONError(w, "Invalid request body", http.StatusBadRequest)
		return
	}
	if err := req.Validate(); err != nil {
		WriteJSONError(w, err.Error(), http.StatusBadRequest)
		return
	}

	record, release, err := h.service.Update(r.Context(), req)
	if err != nil {
		h.writeError(w, err, req.WorkspaceID, "Failed to update the sender domain")
		return
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{
		"sender_domain": record,
		"release":       release,
	})
}

func (h *SenderDomainHandler) writeError(w http.ResponseWriter, err error, workspaceID, fallback string) {
	if writeServiceError(w, err, fallback) {
		return
	}
	// A refusal the request's own fields cannot see (a cap over the warm-up target) is
	// still the caller's to fix, not the server's.
	var validationErr domain.ValidationError
	if errors.As(err, &validationErr) {
		WriteJSONError(w, validationErr.Message, http.StatusBadRequest)
		return
	}
	h.logger.WithField("workspace_id", workspaceID).WithField("error", err.Error()).Error(fallback)
	WriteJSONError(w, fallback, http.StatusInternalServerError)
}
