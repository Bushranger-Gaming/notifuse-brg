package http

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/http/middleware"
	"github.com/Notifuse/notifuse/pkg/logger"
	"github.com/Notifuse/notifuse/pkg/tracing"
)

// MessageHistoryHandler handles HTTP requests for message history
type MessageHistoryHandler struct {
	service      domain.MessageHistoryService
	authService  domain.AuthService
	logger       logger.Logger
	getJWTSecret func() ([]byte, error)
	tracer       tracing.Tracer
}

// NewMessageHistoryHandler creates a new message history handler
func NewMessageHistoryHandler(
	service domain.MessageHistoryService,
	authService domain.AuthService,
	getJWTSecret func() ([]byte, error),
	logger logger.Logger,
) *MessageHistoryHandler {
	return &MessageHistoryHandler{
		service:      service,
		authService:  authService,
		logger:       logger,
		getJWTSecret: getJWTSecret,
		tracer:       tracing.GetTracer(),
	}
}

// NewMessageHistoryHandlerWithTracer creates a new message history handler with a custom tracer
func NewMessageHistoryHandlerWithTracer(
	service domain.MessageHistoryService,
	authService domain.AuthService,
	getJWTSecret func() ([]byte, error),
	logger logger.Logger,
	tracer tracing.Tracer,
) *MessageHistoryHandler {
	return &MessageHistoryHandler{
		service:      service,
		authService:  authService,
		logger:       logger,
		getJWTSecret: getJWTSecret,
		tracer:       tracer,
	}
}

// RegisterRoutes registers the message history HTTP endpoints
func (h *MessageHistoryHandler) RegisterRoutes(mux *http.ServeMux) {
	// Create auth middleware
	authMiddleware := middleware.NewAuthMiddleware(h.getJWTSecret)
	requireAuth := authMiddleware.RequireAuth()

	// Register RPC-style endpoints with dot notation
	mux.Handle("/api/messages.list", requireAuth(http.HandlerFunc(h.handleList)))
	mux.Handle("/api/messages.broadcastStats", requireAuth(http.HandlerFunc(h.handleBroadcastStats)))
	mux.Handle("/api/messages.broadcastVariationStats", requireAuth(http.HandlerFunc(h.handleBroadcastVariationStats)))
	mux.Handle("/api/messages.broadcastLinkStats", requireAuth(http.HandlerFunc(h.handleBroadcastLinkStats)))
	mux.Handle("/api/messages.automationStats", requireAuth(http.HandlerFunc(h.handleAutomationStats)))
	mux.Handle("/api/messages.automationLinkStats", requireAuth(http.HandlerFunc(h.handleAutomationLinkStats)))
	mux.Handle("/api/messages.automationsSummary", requireAuth(http.HandlerFunc(h.handleAutomationsSummary)))
}

// handleList handles requests to list message history with pagination and filtering
func (h *MessageHistoryHandler) handleList(w http.ResponseWriter, r *http.Request) {
	// codecov:ignore:start
	ctx, span := h.tracer.StartSpan(r.Context(), "MessageHistoryHandler.handleList")
	defer func() {
		if span != nil {
			h.tracer.EndSpan(span, nil)
		}
	}()
	// codecov:ignore:end

	// Only accept GET requests
	if r.Method != http.MethodGet {
		WriteJSONError(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	// Get workspace ID from query parameters
	workspaceID := r.URL.Query().Get("workspace_id")
	if workspaceID == "" {
		WriteJSONError(w, "Missing workspace ID", http.StatusBadRequest)
		return
	}

	// Authenticate user for the workspace
	var err error
	ctx, _, _, err = h.authService.AuthenticateUserForWorkspace(ctx, workspaceID)
	if err != nil {
		// codecov:ignore:start
		h.logger.Error(err.Error())
		if span != nil {
			h.tracer.MarkSpanError(ctx, err)
		}
		// codecov:ignore:end
		WriteJSONError(w, "Unauthorized", http.StatusUnauthorized)
		return
	}

	// Create and parse query parameters
	var params domain.MessageListParams
	if err := params.FromQuery(r.URL.Query()); err != nil {
		WriteJSONError(w, err.Error(), http.StatusBadRequest)
		return
	}

	// Call service to get the messages with pagination and filtering
	result, err := h.service.ListMessages(ctx, workspaceID, params)
	if err != nil {
		if writePermissionError(w, err) {
			return
		}
		// codecov:ignore:start
		h.logger.Error(err.Error())
		if span != nil {
			h.tracer.MarkSpanError(ctx, err)
		}
		// codecov:ignore:end
		WriteJSONError(w, "Failed to list messages", http.StatusInternalServerError)
		return
	}

	// Return JSON response
	writeJSON(w, http.StatusOK, result)
}

func (h *MessageHistoryHandler) handleBroadcastStats(w http.ResponseWriter, r *http.Request) {
	// codecov:ignore:start
	ctx, span := h.tracer.StartSpan(r.Context(), "MessageHistoryHandler.handleBroadcastStats")
	defer func() {
		if span != nil {
			h.tracer.EndSpan(span, nil)
		}
	}()
	// codecov:ignore:end

	if r.Method != http.MethodGet {
		WriteJSONError(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	broadcastID := r.URL.Query().Get("broadcast_id")
	if broadcastID == "" {
		WriteJSONError(w, "broadcast_id is required", http.StatusBadRequest)
		return
	}

	workspaceID := r.URL.Query().Get("workspace_id")
	if workspaceID == "" {
		WriteJSONError(w, "workspace_id is required", http.StatusBadRequest)
		return
	}

	stats, err := h.service.GetBroadcastStats(ctx, workspaceID, broadcastID)
	if err != nil {
		if writePermissionError(w, err) {
			return
		}
		h.logger.WithField("error", err.Error()).Error("Failed to get stats")
		WriteJSONError(w, "Failed to get stats", http.StatusInternalServerError)
		return
	}

	// The map is built by hand, so the struct's omitempty does not apply: a nil
	// pointer here would serialise as "queue": null, which the console types as
	// impossible. Leave the key out instead, so absent stays absent.
	response := map[string]interface{}{
		"broadcast_id": broadcastID,
		"stats":        stats.Stats,
	}
	if stats.Queue != nil {
		response["queue"] = stats.Queue
	}
	writeJSON(w, http.StatusOK, response)
}

func (h *MessageHistoryHandler) handleBroadcastVariationStats(w http.ResponseWriter, r *http.Request) {
	// codecov:ignore:start
	ctx, span := h.tracer.StartSpan(r.Context(), "MessageHistoryHandler.handleBroadcastVariationStats")
	defer func() {
		if span != nil {
			h.tracer.EndSpan(span, nil)
		}
	}()
	// codecov:ignore:end

	if r.Method != http.MethodGet {
		WriteJSONError(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	broadcastID := r.URL.Query().Get("broadcast_id")
	if broadcastID == "" {
		WriteJSONError(w, "broadcast_id is required", http.StatusBadRequest)
		return
	}

	workspaceID := r.URL.Query().Get("workspace_id")
	if workspaceID == "" {
		WriteJSONError(w, "workspace_id is required", http.StatusBadRequest)
		return
	}

	templateID := r.URL.Query().Get("template_id")
	if templateID == "" {
		WriteJSONError(w, "template_id is required", http.StatusBadRequest)
		return
	}

	stats, err := h.service.GetBroadcastVariationStats(ctx, workspaceID, broadcastID, templateID)
	if err != nil {
		if writePermissionError(w, err) {
			return
		}
		h.logger.WithField("error", err.Error()).Error("Failed to get variation stats")
		WriteJSONError(w, "Failed to get variation stats", http.StatusInternalServerError)
		return
	}

	writeJSON(w, http.StatusOK, map[string]interface{}{
		"broadcast_id": broadcastID,
		"template_id":  templateID,
		"stats":        stats,
	})
}

func (h *MessageHistoryHandler) handleBroadcastLinkStats(w http.ResponseWriter, r *http.Request) {
	// codecov:ignore:start
	ctx, span := h.tracer.StartSpan(r.Context(), "MessageHistoryHandler.handleBroadcastLinkStats")
	defer func() {
		if span != nil {
			h.tracer.EndSpan(span, nil)
		}
	}()
	// codecov:ignore:end

	if r.Method != http.MethodGet {
		WriteJSONError(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	broadcastID := r.URL.Query().Get("broadcast_id")
	if broadcastID == "" {
		WriteJSONError(w, "broadcast_id is required", http.StatusBadRequest)
		return
	}

	workspaceID := r.URL.Query().Get("workspace_id")
	if workspaceID == "" {
		WriteJSONError(w, "workspace_id is required", http.StatusBadRequest)
		return
	}

	// Optional: scope the breakdown to a single A/B variation. Empty ⇒ whole broadcast.
	templateID := r.URL.Query().Get("template_id")

	linkStats, err := h.service.GetBroadcastLinkStats(ctx, workspaceID, broadcastID, templateID)
	if err != nil {
		if writePermissionError(w, err) {
			return
		}
		h.logger.WithField("error", err.Error()).Error("Failed to get link stats")
		WriteJSONError(w, "Failed to get link stats", http.StatusInternalServerError)
		return
	}

	writeJSON(w, http.StatusOK, map[string]interface{}{
		"link_stats": linkStats,
	})
}

// parseOptionalTime reads an RFC3339 timestamp query parameter. Empty means unset
// (nil); a malformed value is a 400 the caller reports.
func parseOptionalTime(query url.Values, name string) (*time.Time, error) {
	value := query.Get(name)
	if value == "" {
		return nil, nil
	}
	parsed, err := time.Parse(time.RFC3339, value)
	if err != nil {
		return nil, fmt.Errorf("invalid %s value: %s", name, value)
	}
	return &parsed, nil
}

// readAutomationParams validates the parameters the automation stats endpoints
// share: workspace_id and automation_id are required, from/to and template_id are
// optional.
func (h *MessageHistoryHandler) readAutomationParams(r *http.Request) (workspaceID, automationID, templateID string, from, to *time.Time, err error) {
	automationID = r.URL.Query().Get("automation_id")
	if automationID == "" {
		return "", "", "", nil, nil, errors.New("automation_id is required")
	}

	workspaceID = r.URL.Query().Get("workspace_id")
	if workspaceID == "" {
		return "", "", "", nil, nil, errors.New("workspace_id is required")
	}

	templateID = r.URL.Query().Get("template_id")
	from, err = parseOptionalTime(r.URL.Query(), "from")
	if err != nil {
		return "", "", "", nil, nil, err
	}
	to, err = parseOptionalTime(r.URL.Query(), "to")
	if err != nil {
		return "", "", "", nil, nil, err
	}
	// An inverted range is a client mistake, not a server fault: 400, not 500. The
	// service repeats the check for any caller that bypasses HTTP.
	if from != nil && to != nil && from.After(*to) {
		return "", "", "", nil, nil, errors.New("from must not be after to")
	}
	return workspaceID, automationID, templateID, from, to, nil
}

func (h *MessageHistoryHandler) handleAutomationStats(w http.ResponseWriter, r *http.Request) {
	// codecov:ignore:start
	ctx, span := h.tracer.StartSpan(r.Context(), "MessageHistoryHandler.handleAutomationStats")
	defer func() {
		if span != nil {
			h.tracer.EndSpan(span, nil)
		}
	}()
	// codecov:ignore:end

	if r.Method != http.MethodGet {
		WriteJSONError(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	workspaceID, automationID, _, from, to, err := h.readAutomationParams(r)
	if err != nil {
		WriteJSONError(w, err.Error(), http.StatusBadRequest)
		return
	}

	result, err := h.service.GetAutomationStats(ctx, workspaceID, automationID, from, to)
	if err != nil {
		if writePermissionError(w, err) {
			return
		}
		h.logger.WithField("error", err.Error()).Error("Failed to get automation stats")
		WriteJSONError(w, "Failed to get automation stats", http.StatusInternalServerError)
		return
	}

	writeJSON(w, http.StatusOK, map[string]interface{}{
		"automation_id": automationID,
		"stats":         result.Totals,
		"steps":         result.Steps,
	})
}

// handleAutomationsSummary answers the message totals of every live automation of the
// workspace in one request: the numbers messages.automationStats gives one flow, for all
// of them. workspace_id is required; from/to (RFC 3339) optionally restrict the messages
// counted to those created in [from, to).
func (h *MessageHistoryHandler) handleAutomationsSummary(w http.ResponseWriter, r *http.Request) {
	// codecov:ignore:start
	ctx, span := h.tracer.StartSpan(r.Context(), "MessageHistoryHandler.handleAutomationsSummary")
	defer func() {
		if span != nil {
			h.tracer.EndSpan(span, nil)
		}
	}()
	// codecov:ignore:end

	if r.Method != http.MethodGet {
		WriteJSONError(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	workspaceID := r.URL.Query().Get("workspace_id")
	if workspaceID == "" {
		WriteJSONError(w, "workspace_id is required", http.StatusBadRequest)
		return
	}
	from, err := parseOptionalTime(r.URL.Query(), "from")
	if err != nil {
		WriteJSONError(w, err.Error(), http.StatusBadRequest)
		return
	}
	to, err := parseOptionalTime(r.URL.Query(), "to")
	if err != nil {
		WriteJSONError(w, err.Error(), http.StatusBadRequest)
		return
	}
	if from != nil && to != nil && from.After(*to) {
		WriteJSONError(w, "from must not be after to", http.StatusBadRequest)
		return
	}

	// Authenticate against the requested workspace before anything is read: a caller
	// who is not a member of it gets 401 here, the same answer messages.list gives.
	// The service repeats the check, with the permission test, from the context this
	// puts the user in.
	ctx, _, _, err = h.authService.AuthenticateUserForWorkspace(ctx, workspaceID)
	if err != nil {
		// codecov:ignore:start
		h.logger.Error(err.Error())
		if span != nil {
			h.tracer.MarkSpanError(ctx, err)
		}
		// codecov:ignore:end
		WriteJSONError(w, "Unauthorized", http.StatusUnauthorized)
		return
	}

	summaries, err := h.service.GetAutomationsSummary(ctx, workspaceID, from, to)
	if err != nil {
		if writePermissionError(w, err) {
			return
		}
		h.logger.WithField("error", err.Error()).Error("Failed to get automations summary")
		WriteJSONError(w, "Failed to get automations summary", http.StatusInternalServerError)
		return
	}
	// A workspace with no live flow answers [], never null.
	if summaries == nil {
		summaries = []domain.AutomationMessageSummary{}
	}

	writeJSON(w, http.StatusOK, map[string]interface{}{
		"automations": summaries,
	})
}

func (h *MessageHistoryHandler) handleAutomationLinkStats(w http.ResponseWriter, r *http.Request) {
	// codecov:ignore:start
	ctx, span := h.tracer.StartSpan(r.Context(), "MessageHistoryHandler.handleAutomationLinkStats")
	defer func() {
		if span != nil {
			h.tracer.EndSpan(span, nil)
		}
	}()
	// codecov:ignore:end

	if r.Method != http.MethodGet {
		WriteJSONError(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	workspaceID, automationID, templateID, from, to, err := h.readAutomationParams(r)
	if err != nil {
		WriteJSONError(w, err.Error(), http.StatusBadRequest)
		return
	}

	linkStats, err := h.service.GetAutomationLinkStats(ctx, workspaceID, automationID, templateID, from, to)
	if err != nil {
		if writePermissionError(w, err) {
			return
		}
		h.logger.WithField("error", err.Error()).Error("Failed to get automation link stats")
		WriteJSONError(w, "Failed to get automation link stats", http.StatusInternalServerError)
		return
	}

	writeJSON(w, http.StatusOK, map[string]interface{}{
		"link_stats": linkStats,
	})
}
