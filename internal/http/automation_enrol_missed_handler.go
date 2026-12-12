package http

import (
	"encoding/json"
	"errors"
	"net/http"

	"github.com/Notifuse/notifuse/internal/domain"
)

// handleEnrolMissed answers automations.enrolMissed: count, start, steer or read the run that
// enrols the people who joined a flow's list while the flow was paused.
func (h *AutomationHandler) handleEnrolMissed(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		WriteJSONError(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	var req domain.EnrolMissedRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		h.logger.WithField("error", err.Error()).Error("Failed to decode request body")
		WriteJSONError(w, "Invalid request body", http.StatusBadRequest)
		return
	}
	if err := req.Validate(); err != nil {
		WriteJSONError(w, err.Error(), http.StatusBadRequest)
		return
	}

	result, err := h.service.EnrolMissed(r.Context(), &req)
	if err != nil {
		if writePermissionError(w, err) {
			return
		}
		// The automation cannot have a run (not live, not a list trigger, no run to steer), or
		// its trigger conditions cannot be applied: the caller's input, not a failure.
		var refused *domain.EnrolMissedRefusedError
		if errors.As(err, &refused) {
			WriteJSONError(w, refused.Error(), http.StatusBadRequest)
			return
		}
		var conditionErr *domain.TriggerConditionError
		if errors.As(err, &conditionErr) {
			WriteJSONError(w, conditionErr.Error(), http.StatusBadRequest)
			return
		}
		// A run of this automation is already in progress: nothing is broken, and the run that
		// exists is what the caller wants to look at.
		var running *domain.EnrolMissedRunningError
		if errors.As(err, &running) {
			writeJSON(w, http.StatusConflict, map[string]interface{}{
				"error":   running.Error(),
				"task_id": running.TaskID,
			})
			return
		}
		h.logger.WithField("error", err.Error()).Error("Failed to enrol the missed members")
		WriteJSONError(w, "Failed to enrol the missed members", http.StatusInternalServerError)
		return
	}

	writeJSON(w, http.StatusOK, result)
}
