package http

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/http/middleware"
	"github.com/Notifuse/notifuse/pkg/logger"
	"github.com/Notifuse/notifuse/pkg/tracing"
)

// DeliverabilityHandler serves the console's Deliverability page.
type DeliverabilityHandler struct {
	service      domain.DeliverabilityServiceInterface
	getJWTSecret func() ([]byte, error)
	logger       logger.Logger
	tracer       tracing.Tracer
}

// NewDeliverabilityHandler creates a DeliverabilityHandler.
func NewDeliverabilityHandler(service domain.DeliverabilityServiceInterface, getJWTSecret func() ([]byte, error), logger logger.Logger) *DeliverabilityHandler {
	return &DeliverabilityHandler{
		service:      service,
		getJWTSecret: getJWTSecret,
		logger:       logger,
		tracer:       tracing.GetTracer(),
	}
}

// RegisterRoutes registers the deliverability HTTP endpoints.
func (h *DeliverabilityHandler) RegisterRoutes(mux *http.ServeMux) {
	authMiddleware := middleware.NewAuthMiddleware(h.getJWTSecret)
	requireAuth := authMiddleware.RequireAuth()

	mux.Handle("/api/deliverability.dailyStats", requireAuth(http.HandlerFunc(h.handleDailyStats)))
	mux.Handle("/api/deliverability.topBounceReasons", requireAuth(http.HandlerFunc(h.handleTopBounceReasons)))
	mux.Handle("/api/deliverability.suppressedList", requireAuth(http.HandlerFunc(h.handleSuppressedList)))
	mux.Handle("/api/deliverability.reenable", requireAuth(http.HandlerFunc(h.handleReenable)))
}

// parseStatsRange reads the shared from/to query parameters as dates of the timezone
// parameter (an IANA name), UTC when it is absent. from is required; to defaults to from when
// absent, so a single day needs one parameter.
func parseStatsRange(queryValues map[string][]string) (domain.DeliverabilityStatsParams, error) {
	var params domain.DeliverabilityStatsParams
	from, err := time.Parse("2006-01-02", firstQueryValue(queryValues, "from"))
	if err != nil {
		return params, errRange("from", "YYYY-MM-DD")
	}
	params.From = from
	if zone := firstQueryValue(queryValues, "timezone"); zone != "" {
		if !domain.IsValidTimezone(zone) {
			return params, fmt.Errorf("timezone must be an IANA time zone, e.g. Australia/Brisbane")
		}
		params.Timezone = zone
	}
	to := firstQueryValue(queryValues, "to")
	if to == "" {
		to = firstQueryValue(queryValues, "from")
	}
	parsedTo, err := time.Parse("2006-01-02", to)
	if err != nil {
		return params, errRange("to", "YYYY-MM-DD")
	}
	params.To = parsedTo
	if params.To.Before(params.From) {
		return params, errRange("to", "on or after from")
	}
	return params, nil
}

func firstQueryValue(queryValues map[string][]string, key string) string {
	if values, ok := queryValues[key]; ok && len(values) > 0 {
		return values[0]
	}
	return ""
}

func errRange(field, expected string) error {
	return fmt.Errorf("%s must be a date %s", field, expected)
}

func (h *DeliverabilityHandler) handleDailyStats(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		WriteJSONError(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	workspaceID := r.URL.Query().Get("workspace_id")
	if workspaceID == "" {
		WriteJSONError(w, "workspace_id is required", http.StatusBadRequest)
		return
	}
	params, err := parseStatsRange(r.URL.Query())
	if err != nil {
		WriteJSONError(w, err.Error(), http.StatusBadRequest)
		return
	}

	days, err := h.service.DailyStats(r.Context(), workspaceID, params)
	if err != nil {
		if writeServiceError(w, err, "You do not have permission to read deliverability") {
			return
		}
		h.logger.WithField("error", err.Error()).Error("Failed to read daily deliverability")
		WriteJSONError(w, "Failed to read daily deliverability", http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{"days": days})
}

func (h *DeliverabilityHandler) handleTopBounceReasons(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		WriteJSONError(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	workspaceID := r.URL.Query().Get("workspace_id")
	if workspaceID == "" {
		WriteJSONError(w, "workspace_id is required", http.StatusBadRequest)
		return
	}
	params, err := parseStatsRange(r.URL.Query())
	if err != nil {
		WriteJSONError(w, err.Error(), http.StatusBadRequest)
		return
	}
	limit := 10
	if raw := r.URL.Query().Get("limit"); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil {
			WriteJSONError(w, "limit must be a number", http.StatusBadRequest)
			return
		}
		limit = parsed
	}

	reasons, err := h.service.TopBounceReasons(r.Context(), workspaceID, params, limit)
	if err != nil {
		if writeServiceError(w, err, "You do not have permission to read deliverability") {
			return
		}
		h.logger.WithField("error", err.Error()).Error("Failed to read top bounce reasons")
		WriteJSONError(w, "Failed to read top bounce reasons", http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{"reasons": reasons})
}

func (h *DeliverabilityHandler) handleSuppressedList(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		WriteJSONError(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var params domain.SuppressedListParams
	if err := params.FromQuery(r.URL.Query()); err != nil {
		WriteJSONError(w, "Invalid parameters: "+err.Error(), http.StatusBadRequest)
		return
	}

	// One entry per address, its lists inside it, when asked for
	if params.Group == domain.SuppressedGroupByEmail {
		grouped, err := h.service.ListSuppressedByAddress(r.Context(), params.WorkspaceID, params)
		if err != nil {
			if writeServiceError(w, err, "You do not have permission to read deliverability") {
				return
			}
			h.logger.WithField("error", err.Error()).Error("Failed to read suppressed addresses")
			WriteJSONError(w, "Failed to read suppressed contacts", http.StatusInternalServerError)
			return
		}
		writeJSON(w, http.StatusOK, grouped)
		return
	}

	result, err := h.service.ListSuppressed(r.Context(), params.WorkspaceID, params)
	if err != nil {
		if writeServiceError(w, err, "You do not have permission to read deliverability") {
			return
		}
		h.logger.WithField("error", err.Error()).Error("Failed to read suppressed contacts")
		WriteJSONError(w, "Failed to read suppressed contacts", http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusOK, result)
}

func (h *DeliverabilityHandler) handleReenable(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		WriteJSONError(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var req domain.ReenableSuppressedRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		WriteJSONError(w, "Invalid request body", http.StatusBadRequest)
		return
	}
	if err := req.Validate(); err != nil {
		WriteJSONError(w, err.Error(), http.StatusBadRequest)
		return
	}

	// The lists are judged one by one: a list that cannot be re-enabled (it is no longer
	// bounced, it is gone) is reported in its own result and never fails the others, so
	// the answer is 200 whenever the call itself was allowed and success says whether
	// every list was re-enabled.
	results, err := h.service.ReenableBounced(r.Context(), req.WorkspaceID, req.Email, req.ListIDs)
	if err != nil {
		if writeServiceError(w, err, "You do not have permission to re-enable contacts") {
			return
		}
		// A server error on a list is a server error, not a list that "changed in the
		// meantime": 500, with the results so the console can say which lists did go
		// through before it.
		var failed *domain.ReenableFailedError
		if errors.As(err, &failed) {
			h.logger.WithField("error", failed.Error()).Error("Failed to re-enable bounced contact")
			writeJSON(w, http.StatusInternalServerError, map[string]interface{}{
				"error":   "Failed to re-enable contact",
				"success": false,
				"results": failed.Results,
			})
			return
		}
		h.logger.WithField("error", err.Error()).Error("Failed to re-enable bounced contact")
		WriteJSONError(w, "Failed to re-enable contact", http.StatusInternalServerError)
		return
	}

	success := len(results) > 0
	for _, result := range results {
		if result.Outcome != domain.ReenableOutcomeReenabled {
			success = false
		}
	}
	writeJSON(w, http.StatusOK, domain.ReenableSuppressedResponse{Success: success, Results: results})
}
