package http

import (
	"encoding/json"
	"errors"
	"net/http"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/http/middleware"
	"github.com/Notifuse/notifuse/pkg/logger"
)

// IntegrationSlowdownHandler exposes the temporary slowdowns of an email integration's
// destination groups. Both endpoints answer the slowdowns in force afterwards.
type IntegrationSlowdownHandler struct {
	service      domain.IntegrationSlowdownServiceInterface
	logger       logger.Logger
	getJWTSecret func() ([]byte, error)
	isDemo       bool
}

// NewIntegrationSlowdownHandler creates an IntegrationSlowdownHandler
func NewIntegrationSlowdownHandler(
	service domain.IntegrationSlowdownServiceInterface,
	getJWTSecret func() ([]byte, error),
	logger logger.Logger,
	isDemo bool,
) *IntegrationSlowdownHandler {
	return &IntegrationSlowdownHandler{
		service:      service,
		logger:       logger,
		getJWTSecret: getJWTSecret,
		isDemo:       isDemo,
	}
}

// RegisterRoutes registers the slowdown endpoints
func (h *IntegrationSlowdownHandler) RegisterRoutes(mux *http.ServeMux) {
	authMiddleware := middleware.NewAuthMiddleware(h.getJWTSecret)
	requireAuth := authMiddleware.RequireAuth()
	restrictedInDemo := middleware.RestrictedInDemo(h.isDemo)

	mux.Handle("/api/integrations.setDestinationSlowdown", restrictedInDemo(requireAuth(http.HandlerFunc(h.handleSet))))
	mux.Handle("/api/integrations.clearDestinationSlowdown", restrictedInDemo(requireAuth(http.HandlerFunc(h.handleClear))))
}

func (h *IntegrationSlowdownHandler) handleSet(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		WriteJSONError(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	var req domain.SetDestinationSlowdownRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		WriteJSONError(w, "Invalid request body", http.StatusBadRequest)
		return
	}
	if err := req.Validate(); err != nil {
		WriteJSONError(w, err.Error(), http.StatusBadRequest)
		return
	}

	slowdowns, err := h.service.SetDestinationSlowdown(r.Context(), req)
	if err != nil {
		h.writeError(w, err, "Failed to set destination slowdown")
		return
	}
	h.writeSlowdowns(w, slowdowns)
}

func (h *IntegrationSlowdownHandler) handleClear(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		WriteJSONError(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	var req domain.ClearDestinationSlowdownRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		WriteJSONError(w, "Invalid request body", http.StatusBadRequest)
		return
	}
	if err := req.Validate(); err != nil {
		WriteJSONError(w, err.Error(), http.StatusBadRequest)
		return
	}

	slowdowns, err := h.service.ClearDestinationSlowdown(r.Context(), req)
	if err != nil {
		h.writeError(w, err, "Failed to clear destination slowdown")
		return
	}
	h.writeSlowdowns(w, slowdowns)
}

func (h *IntegrationSlowdownHandler) writeSlowdowns(w http.ResponseWriter, slowdowns []domain.DestinationSlowdown) {
	// [] rather than null when none is left, so a client can read the list unconditionally.
	if slowdowns == nil {
		slowdowns = []domain.DestinationSlowdown{}
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{
		"success":   true,
		"slowdowns": slowdowns,
	})
}

func (h *IntegrationSlowdownHandler) writeError(w http.ResponseWriter, err error, fallback string) {
	if writeServiceError(w, err, fallback) {
		return
	}
	if errors.Is(err, domain.ErrIntegrationNotFound) {
		WriteJSONError(w, "Integration not found", http.StatusNotFound)
		return
	}
	if errors.Is(err, domain.ErrNotEmailIntegration) {
		WriteJSONError(w, "Integration is not an email integration", http.StatusBadRequest)
		return
	}
	h.logger.WithField("error", err.Error()).Error(fallback)
	WriteJSONError(w, fallback, http.StatusInternalServerError)
}
