package http

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/http/middleware"
	"github.com/Notifuse/notifuse/pkg/logger"
)

// maxEmailValidationBody bounds the body of a "check a list" request (a pasted or uploaded CSV).
const maxEmailValidationBody = 32 << 20

// maxEmailValidationActionBody bounds the body of the small actions (pause, resume, cancel, start the
// Microsoft lane again): a workspace id, a job id, a reason.
const maxEmailValidationActionBody = 64 << 10

// EmailValidationHandler serves the email validation routes: the connection test of the
// integration, the status of the probe, the upload jobs and their reports, and the "check a
// list" page. The addresses these routes carry are in no log line.
type EmailValidationHandler struct {
	service      domain.EmailValidationService
	getJWTSecret func() ([]byte, error)
	logger       logger.Logger
	isDemo       bool
}

// NewEmailValidationHandler creates the handler.
func NewEmailValidationHandler(service domain.EmailValidationService, getJWTSecret func() ([]byte, error), logger logger.Logger, isDemo bool) *EmailValidationHandler {
	return &EmailValidationHandler{service: service, getJWTSecret: getJWTSecret, logger: logger, isDemo: isDemo}
}

// RegisterRoutes registers the email validation endpoints.
func (h *EmailValidationHandler) RegisterRoutes(mux *http.ServeMux) {
	authMiddleware := middleware.NewAuthMiddleware(h.getJWTSecret)
	requireAuth := authMiddleware.RequireAuth()
	restrictedInDemo := middleware.RestrictedInDemo(h.isDemo)

	mux.Handle("/api/emailValidation.testConnection", restrictedInDemo(requireAuth(http.HandlerFunc(h.handleTestConnection))))
	mux.Handle("/api/emailValidation.status", requireAuth(http.HandlerFunc(h.handleStatus)))
	mux.Handle("/api/emailValidation.check", restrictedInDemo(requireAuth(http.HandlerFunc(h.handleCheck))))
	mux.Handle("/api/emailValidation.jobs", requireAuth(http.HandlerFunc(h.handleJobs)))
	mux.Handle("/api/emailValidation.job", requireAuth(http.HandlerFunc(h.handleJob)))
	mux.Handle("/api/emailValidation.jobRows", requireAuth(http.HandlerFunc(h.handleJobRows)))
	mux.Handle("/api/emailValidation.feed", requireAuth(http.HandlerFunc(h.handleFeed)))
	mux.Handle("/api/emailValidation.jobReport", requireAuth(http.HandlerFunc(h.handleJobReport)))
	mux.Handle("/api/emailValidation.totals", requireAuth(http.HandlerFunc(h.handleTotals)))
	mux.Handle("/api/emailValidation.pauseJob", restrictedInDemo(requireAuth(http.HandlerFunc(h.jobAction("pause")))))
	mux.Handle("/api/emailValidation.resumeJob", restrictedInDemo(requireAuth(http.HandlerFunc(h.jobAction("resume")))))
	mux.Handle("/api/emailValidation.restartMicrosoftLane", restrictedInDemo(requireAuth(http.HandlerFunc(h.handleRestartMicrosoftLane))))
	mux.Handle("/api/emailValidation.cancelJob", restrictedInDemo(requireAuth(http.HandlerFunc(h.jobAction("cancel")))))
}

// writeVerifiedError maps the errors of the verified pipeline to a status. It returns false for an
// error it does not know, which the caller reports as a server fault.
func writeVerifiedError(w http.ResponseWriter, err error) bool {
	var invalid domain.ValidationError
	switch {
	case errors.Is(err, domain.ErrEmailValidationJobNotFound):
		WriteJSONError(w, "Job not found", http.StatusNotFound)
		return true
	case errors.Is(err, domain.ErrEmailValidationLaneNotStopped):
		WriteJSONError(w, "The Microsoft lane is not stopped", http.StatusConflict)
		return true
	case errors.Is(err, domain.ErrEmailValidationJobState):
		WriteJSONError(w, "The job is not in a state this applies to", http.StatusConflict)
		return true
	case errors.As(err, &invalid):
		WriteJSONError(w, invalid.Message, http.StatusBadRequest)
		return true
	}
	return writeServiceError(w, err, "You do not have access to this workspace")
}

func (h *EmailValidationHandler) fail(w http.ResponseWriter, r *http.Request, err error, what string) {
	if writeVerifiedError(w, err) {
		return
	}
	// The line names the failure, not the request: a request here may carry addresses and a token.
	logger.Failure(r.Context(), h.logger.WithField("error", err.Error()), "Failed to "+what)
	WriteJSONError(w, "Failed to "+what, http.StatusInternalServerError)
}

// workspaceAndJob reads the two query parameters most routes take.
func workspaceAndJob(w http.ResponseWriter, r *http.Request, needJob bool) (workspaceID, jobID string, ok bool) {
	if r.Method != http.MethodGet {
		WriteJSONError(w, "Method not allowed", http.StatusMethodNotAllowed)
		return "", "", false
	}
	workspaceID = r.URL.Query().Get("workspace_id")
	jobID = r.URL.Query().Get("job_id")
	if workspaceID == "" || (needJob && jobID == "") {
		msg := "workspace_id is required"
		if needJob {
			msg = "workspace_id and job_id are required"
		}
		WriteJSONError(w, msg, http.StatusBadRequest)
		return "", "", false
	}
	return workspaceID, jobID, true
}

// POST /api/emailValidation.restartMicrosoftLane starts a Microsoft lane again after it stopped
// itself (too many checks without an answer, or refusals): the browser lane ("web"), the mail-server lane
// ("ms_mail"), or without a lane every one that is stopped. Only a workspace owner may, with a reason of at
// least ten characters; an API key may not. Who and when are kept per lane; only checks after it count.
func (h *EmailValidationHandler) handleRestartMicrosoftLane(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		WriteJSONError(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		WorkspaceID string `json:"workspace_id"`
		Reason      string `json:"reason"`
		// Lane is "web" or "ms_mail"; without it every stopped Microsoft lane is started.
		Lane string `json:"lane"`
		// Server is the checker server whose lane is started: 1 (the default) or an id of the list.
		Server int `json:"server"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxEmailValidationActionBody)).Decode(&req); err != nil {
		WriteJSONError(w, "Invalid request body", http.StatusBadRequest)
		return
	}
	if req.WorkspaceID == "" {
		WriteJSONError(w, "workspace_id is required", http.StatusBadRequest)
		return
	}
	if err := h.service.RestartMicrosoftLane(r.Context(), req.WorkspaceID, req.Reason, req.Lane, req.Server); err != nil {
		h.fail(w, r, err, "start the Microsoft lane again")
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"success": true})
}

// POST /api/emailValidation.testConnection checks the fixed test address through the endpoint and
// token in the body (or the stored integration's) and answers what the probe said. A refused
// token, an unreachable endpoint and a verdict are all a 200 with the outcome in the body.
func (h *EmailValidationHandler) handleTestConnection(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		WriteJSONError(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var req domain.TestEmailValidationRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		WriteJSONError(w, "Invalid request body", http.StatusBadRequest)
		return
	}
	if err := req.Validate(); err != nil {
		WriteJSONError(w, err.Error(), http.StatusBadRequest)
		return
	}

	result, err := h.service.TestConnection(r.Context(), req)
	if err != nil {
		h.fail(w, r, err, "test the connection")
		return
	}
	writeJSON(w, http.StatusOK, result)
}

// GET /api/emailValidation.status?workspace_id=... is the validator's status block.
func (h *EmailValidationHandler) handleStatus(w http.ResponseWriter, r *http.Request) {
	workspaceID, _, ok := workspaceAndJob(w, r, false)
	if !ok {
		return
	}
	status, err := h.service.Status(r.Context(), workspaceID)
	if err != nil {
		h.fail(w, r, err, "read the validator status")
		return
	}
	writeJSON(w, http.StatusOK, status)
}

// POST /api/emailValidation.check stages a pasted or uploaded list for checking. Nothing is inserted.
// With dry_run it answers the new / already-checked split and stages nothing.
func (h *EmailValidationHandler) handleCheck(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		WriteJSONError(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var req domain.EmailValidationStageRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxEmailValidationBody)).Decode(&req); err != nil {
		WriteJSONError(w, "Invalid request body", http.StatusBadRequest)
		return
	}
	result, err := h.service.Check(r.Context(), req)
	if err != nil {
		h.fail(w, r, err, "stage the list")
		return
	}
	writeJSON(w, http.StatusOK, result)
}

// GET /api/emailValidation.jobs?workspace_id=...&kind=upload|check&limit=50 is the job history.
func (h *EmailValidationHandler) handleJobs(w http.ResponseWriter, r *http.Request) {
	workspaceID, _, ok := workspaceAndJob(w, r, false)
	if !ok {
		return
	}
	kind := r.URL.Query().Get("kind")
	if kind != "" && kind != domain.EmailValidationJobUpload && kind != domain.EmailValidationJobCheck {
		WriteJSONError(w, "kind must be upload or check", http.StatusBadRequest)
		return
	}
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	jobs, err := h.service.ListJobs(r.Context(), workspaceID, kind, limit)
	if err != nil {
		h.fail(w, r, err, "list the jobs")
		return
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{"jobs": jobs})
}

// GET /api/emailValidation.job?workspace_id=...&job_id=... is the small status a page polls.
func (h *EmailValidationHandler) handleJob(w http.ResponseWriter, r *http.Request) {
	workspaceID, jobID, ok := workspaceAndJob(w, r, true)
	if !ok {
		return
	}
	status, err := h.service.GetJob(r.Context(), workspaceID, jobID)
	if err != nil {
		h.fail(w, r, err, "read the job")
		return
	}
	writeJSON(w, http.StatusOK, status)
}

// commaList reads a comma separated query parameter; nil when it names nothing.
func commaList(value string) []string {
	var out []string
	for _, one := range strings.Split(value, ",") {
		if one = strings.TrimSpace(one); one != "" {
			out = append(out, one)
		}
	}
	return out
}

// GET /api/emailValidation.jobRows?workspace_id=...&job_id=...&after_id=0&limit=200&state=passed,rejected&result=safe,risky
func (h *EmailValidationHandler) handleJobRows(w http.ResponseWriter, r *http.Request) {
	workspaceID, jobID, ok := workspaceAndJob(w, r, true)
	if !ok {
		return
	}
	query := r.URL.Query()
	afterID, _ := strconv.ParseInt(query.Get("after_id"), 10, 64)
	limit, _ := strconv.Atoi(query.Get("limit"))
	rows, err := h.service.JobRows(r.Context(), workspaceID, jobID, afterID, limit, commaList(query.Get("state")), commaList(query.Get("result")))
	if err != nil {
		h.fail(w, r, err, "read the rows")
		return
	}
	var next int64
	if len(rows) > 0 {
		next = rows[len(rows)-1].ID
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{"rows": rows, "next_after_id": next})
}

// GET /api/emailValidation.feed?workspace_id=...&job_id=... is the last 50 validations of a running job.
func (h *EmailValidationHandler) handleFeed(w http.ResponseWriter, r *http.Request) {
	workspaceID, jobID, ok := workspaceAndJob(w, r, true)
	if !ok {
		return
	}
	feed, err := h.service.Feed(r.Context(), workspaceID, jobID)
	if err != nil {
		h.fail(w, r, err, "read the feed")
		return
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{"feed": feed})
}

// GET /api/emailValidation.jobReport?workspace_id=...&job_id=... downloads the job's CSV report;
// &only=rejected narrows it to the rejected rows, with the same columns.
func (h *EmailValidationHandler) handleJobReport(w http.ResponseWriter, r *http.Request) {
	workspaceID, jobID, ok := workspaceAndJob(w, r, true)
	if !ok {
		return
	}
	// Built whole before the first byte is sent: a failure is then a status, not a truncated file.
	var body bytes.Buffer
	var name string
	var err error
	if only := r.URL.Query().Get("only"); only != "" {
		name, err = h.service.ReportOnly(r.Context(), workspaceID, jobID, only, &body)
	} else {
		name, err = h.service.Report(r.Context(), workspaceID, jobID, &body)
	}
	if err != nil {
		h.fail(w, r, err, "build the report")
		return
	}
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="`+name+`"`)
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(body.Bytes())
}

// GET /api/emailValidation.totals?workspace_id=...&days=30
func (h *EmailValidationHandler) handleTotals(w http.ResponseWriter, r *http.Request) {
	workspaceID, _, ok := workspaceAndJob(w, r, false)
	if !ok {
		return
	}
	days, _ := strconv.Atoi(r.URL.Query().Get("days"))
	totals, err := h.service.Totals(r.Context(), workspaceID, days)
	if err != nil {
		h.fail(w, r, err, "read the totals")
		return
	}
	writeJSON(w, http.StatusOK, totals)
}

// jobAction is the handler of pauseJob, resumeJob and cancelJob.
func (h *EmailValidationHandler) jobAction(action string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			WriteJSONError(w, "Method not allowed", http.StatusMethodNotAllowed)
			return
		}
		var req struct {
			WorkspaceID string `json:"workspace_id"`
			JobID       string `json:"job_id"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxEmailValidationActionBody)).Decode(&req); err != nil || req.WorkspaceID == "" || req.JobID == "" {
			WriteJSONError(w, "workspace_id and job_id are required", http.StatusBadRequest)
			return
		}
		var err error
		switch action {
		case "pause":
			err = h.service.PauseJob(r.Context(), req.WorkspaceID, req.JobID)
		case "resume":
			err = h.service.ResumeJob(r.Context(), req.WorkspaceID, req.JobID)
		default:
			err = h.service.CancelJob(r.Context(), req.WorkspaceID, req.JobID)
		}
		if err != nil {
			h.fail(w, r, err, action+" the job")
			return
		}
		writeJSON(w, http.StatusOK, map[string]interface{}{"success": true})
	}
}
