package http

import (
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/http/middleware"
	"github.com/Notifuse/notifuse/pkg/logger"
)

// SettingChangeHandler exposes the record of changes: who changed which sending setting, from what to what, newest first.
type SettingChangeHandler struct {
	service      domain.SettingChangeService
	logger       logger.Logger
	getJWTSecret func() ([]byte, error)
}

// NewSettingChangeHandler creates a SettingChangeHandler.
func NewSettingChangeHandler(service domain.SettingChangeService, getJWTSecret func() ([]byte, error), log logger.Logger) *SettingChangeHandler {
	return &SettingChangeHandler{service: service, logger: log, getJWTSecret: getJWTSecret}
}

// RegisterRoutes registers GET /api/settingChanges.list.
func (h *SettingChangeHandler) RegisterRoutes(mux *http.ServeMux) {
	requireAuth := middleware.NewAuthMiddleware(h.getJWTSecret).RequireAuth()
	mux.Handle("/api/settingChanges.list", requireAuth(http.HandlerFunc(h.handleList)))
}

// GET /api/settingChanges.list?workspace_id=&what=&which=&who=&from=&to=&cursor=&limit= answers a page of the record, newest first. It
// reads two small tables and writes nothing.
func (h *SettingChangeHandler) handleList(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		WriteJSONError(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	query := r.URL.Query()
	req := domain.ListSettingChangesRequest{
		WorkspaceID: query.Get("workspace_id"),
		What:        query.Get("what"),
		Which:       query.Get("which"),
		Who:         query.Get("who"),
		Cursor:      query.Get("cursor"),
	}
	if req.WorkspaceID == "" {
		WriteJSONError(w, "workspace_id is required", http.StatusBadRequest)
		return
	}
	if word := query.Get("limit"); word != "" {
		limit, err := strconv.Atoi(word)
		if err != nil || limit < 1 {
			WriteJSONError(w, "limit must be a whole number from 1 to "+strconv.Itoa(domain.SettingChangeMaxLimit), http.StatusBadRequest)
			return
		}
		req.Limit = limit
	}
	for name, target := range map[string]**time.Time{"from": &req.From, "to": &req.To} {
		if word := query.Get(name); word != "" {
			at, err := time.Parse(time.RFC3339Nano, word)
			if err != nil {
				WriteJSONError(w, name+" must be a time like 2026-12-14T09:30:00Z", http.StatusBadRequest)
				return
			}
			*target = &at
		}
	}

	page, err := h.service.List(r.Context(), req)
	if err != nil {
		var validation domain.ValidationError
		if errors.As(err, &validation) {
			WriteJSONError(w, validation.Message, http.StatusBadRequest)
			return
		}
		if writeServiceError(w, err, "Failed to read the record of changes") {
			return
		}
		h.logger.WithField("workspace_id", req.WorkspaceID).WithField("error", err.Error()).Error("Failed to read the record of changes")
		WriteJSONError(w, "Failed to read the record of changes", http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusOK, page)
}
