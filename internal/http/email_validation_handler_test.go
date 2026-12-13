package http

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/domain/mocks"
	pkgmocks "github.com/Notifuse/notifuse/pkg/mocks"
	"github.com/golang/mock/gomock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func setupEmailValidationHandlerTest(t *testing.T) (*mocks.MockEmailValidationService, *EmailValidationHandler) {
	ctrl := gomock.NewController(t)
	service := mocks.NewMockEmailValidationService(ctrl)
	logger := pkgmocks.NewMockLogger(ctrl)
	logger.EXPECT().WithField(gomock.Any(), gomock.Any()).Return(logger).AnyTimes()
	logger.EXPECT().Error(gomock.Any()).AnyTimes()
	return service, NewEmailValidationHandler(service, func() ([]byte, error) { return []byte("secret"), nil }, logger, false)
}

func evPost(h http.HandlerFunc, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, "/api/emailValidation.testConnection", bytes.NewBufferString(body))
	rec := httptest.NewRecorder()
	h(rec, req)
	return rec
}

func TestEmailValidationHandler_TestConnection(t *testing.T) {
	t.Run("answers the result of the test as 200, failures included", func(t *testing.T) {
		service, h := setupEmailValidationHandlerTest(t)
		service.EXPECT().TestConnection(gomock.Any(), domain.TestEmailValidationRequest{
			WorkspaceID: "ws1", EndpointURL: "https://v.test", AccessClientID: "id", AccessClientSecret: "s",
		}).Return(&domain.TestEmailValidationResult{ErrorCode: domain.EmailValidationErrorAccessRejected, Error: "Access token rejected", TestAddress: "x@y.test"}, nil)

		rec := evPost(h.handleTestConnection, `{"workspace_id":"ws1","endpoint_url":"https://v.test","access_client_id":"id","access_client_secret":"s"}`)
		require.Equal(t, http.StatusOK, rec.Code)
		var got domain.TestEmailValidationResult
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
		assert.False(t, got.Reachable)
		assert.Equal(t, "Access token rejected", got.Error)
		assert.NotContains(t, rec.Body.String(), `"s"`)
	})

	t.Run("method, body and fields are checked", func(t *testing.T) {
		_, h := setupEmailValidationHandlerTest(t)
		get := httptest.NewRecorder()
		h.handleTestConnection(get, httptest.NewRequest(http.MethodGet, "/api/emailValidation.testConnection", nil))
		assert.Equal(t, http.StatusMethodNotAllowed, get.Code)
		assert.Equal(t, http.StatusBadRequest, evPost(h.handleTestConnection, `nope`).Code)
		assert.Equal(t, http.StatusBadRequest, evPost(h.handleTestConnection, `{"workspace_id":"ws1"}`).Code)
	})

	t.Run("a non-owner is a 403 and an unexpected failure a 500 that does not echo the request", func(t *testing.T) {
		service, h := setupEmailValidationHandlerTest(t)
		service.EXPECT().TestConnection(gomock.Any(), gomock.Any()).Return(nil, &domain.ErrUnauthorized{Message: "user is not an owner of the workspace"})
		assert.Equal(t, http.StatusForbidden, evPost(h.handleTestConnection, `{"workspace_id":"ws1","endpoint_url":"https://v.test"}`).Code)

		service.EXPECT().TestConnection(gomock.Any(), gomock.Any()).Return(nil, errors.New("boom"))
		rec := evPost(h.handleTestConnection, `{"workspace_id":"ws1","endpoint_url":"https://v.test","access_client_secret":"topsecret"}`)
		assert.Equal(t, http.StatusInternalServerError, rec.Code)
		assert.NotContains(t, rec.Body.String(), "topsecret")
	})
}

func evGet(h http.HandlerFunc, query string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodGet, "/api/emailValidation.x?"+query, nil)
	rec := httptest.NewRecorder()
	h(rec, req)
	return rec
}

func TestEmailValidationHandler_Reads(t *testing.T) {
	service, h := setupEmailValidationHandlerTest(t)

	service.EXPECT().Status(gomock.Any(), "ws1").Return(&domain.EmailValidationStatus{Configured: true, On: true, DNSBL: []domain.DNSBLVerdict{}}, nil)
	rec := evGet(h.handleStatus, "workspace_id=ws1")
	assert.Equal(t, http.StatusOK, rec.Code)
	assert.Contains(t, rec.Body.String(), `"configured":true`)

	service.EXPECT().ListJobs(gomock.Any(), "ws1", "upload", 0).Return([]domain.EmailValidationJobView{{ID: "j1"}}, nil)
	rec = evGet(h.handleJobs, "workspace_id=ws1&kind=upload")
	assert.Equal(t, http.StatusOK, rec.Code)
	assert.Contains(t, rec.Body.String(), `"jobs":[`)
	assert.Equal(t, http.StatusBadRequest, evGet(h.handleJobs, "workspace_id=ws1&kind=nope").Code)

	service.EXPECT().GetJob(gomock.Any(), "ws1", "j1").Return(&domain.EmailValidationJobStatus{Job: domain.EmailValidationJobView{ID: "j1"}}, nil)
	assert.Equal(t, http.StatusOK, evGet(h.handleJob, "workspace_id=ws1&job_id=j1").Code)
	assert.Equal(t, http.StatusBadRequest, evGet(h.handleJob, "workspace_id=ws1").Code, "a job route needs the job")

	service.EXPECT().JobRows(gomock.Any(), "ws1", "j1", int64(7), 50, []string{"passed", "rejected"}, []string{"safe", "risky"}).
		Return([]domain.EmailValidationRowView{{ID: 8, Email: "a@example.test"}, {ID: 9, Email: "b@example.test"}}, nil)
	rec = evGet(h.handleJobRows, "workspace_id=ws1&job_id=j1&after_id=7&limit=50&state=passed,rejected&result=safe,%20risky")
	assert.Equal(t, http.StatusOK, rec.Code)
	assert.Contains(t, rec.Body.String(), `"next_after_id":9`)

	service.EXPECT().Feed(gomock.Any(), "ws1", "j1").Return([]domain.EmailValidationFeedEntry{}, nil)
	assert.Equal(t, http.StatusOK, evGet(h.handleFeed, "workspace_id=ws1&job_id=j1").Code)

	service.EXPECT().Totals(gomock.Any(), "ws1", 30).Return(&domain.EmailValidationTotals{Days: 30}, nil)
	assert.Equal(t, http.StatusOK, evGet(h.handleTotals, "workspace_id=ws1&days=30").Code)

	post := httptest.NewRecorder()
	h.handleStatus(post, httptest.NewRequest(http.MethodPost, "/api/emailValidation.status", nil))
	assert.Equal(t, http.StatusMethodNotAllowed, post.Code)
}

func TestEmailValidationHandler_ReportIsACSVDownload(t *testing.T) {
	service, h := setupEmailValidationHandlerTest(t)
	service.EXPECT().Report(gomock.Any(), "ws1", "j1", gomock.Any()).DoAndReturn(func(_ context.Context, _, _ string, w io.Writer) (string, error) {
		_, _ = w.Write([]byte("email,outcome\na@example.test,passed\n"))
		return "email-validation-x.csv", nil
	})
	rec := evGet(h.handleJobReport, "workspace_id=ws1&job_id=j1")
	assert.Equal(t, http.StatusOK, rec.Code)
	assert.Contains(t, rec.Header().Get("Content-Type"), "text/csv")
	assert.Equal(t, `attachment; filename="email-validation-x.csv"`, rec.Header().Get("Content-Disposition"))
	assert.Equal(t, "no-store", rec.Header().Get("Cache-Control"))
	assert.Contains(t, rec.Body.String(), "a@example.test,passed")

	service.EXPECT().Report(gomock.Any(), "ws1", "gone", gomock.Any()).Return("", domain.ErrEmailValidationJobNotFound)
	rec = evGet(h.handleJobReport, "workspace_id=ws1&job_id=gone")
	assert.Equal(t, http.StatusNotFound, rec.Code)
	assert.NotContains(t, rec.Body.String(), "outcome", "a failed report sends no half file")
}

func TestEmailValidationHandler_ReportOnlyRejected(t *testing.T) {
	service, h := setupEmailValidationHandlerTest(t)
	service.EXPECT().ReportOnly(gomock.Any(), "ws1", "j1", "rejected", gomock.Any()).DoAndReturn(func(_ context.Context, _, _, _ string, w io.Writer) (string, error) {
		_, _ = w.Write([]byte("email,outcome\nb@example.test,rejected\n"))
		return "email-validation-x-rejected.csv", nil
	})
	rec := evGet(h.handleJobReport, "workspace_id=ws1&job_id=j1&only=rejected")
	assert.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, `attachment; filename="email-validation-x-rejected.csv"`, rec.Header().Get("Content-Disposition"))
	assert.Contains(t, rec.Body.String(), "b@example.test,rejected")

	service.EXPECT().ReportOnly(gomock.Any(), "ws1", "j1", "other", gomock.Any()).Return("", domain.ValidationError{Message: "only must be rejected, or left out"})
	rec = evGet(h.handleJobReport, "workspace_id=ws1&job_id=j1&only=other")
	assert.Equal(t, http.StatusBadRequest, rec.Code)
}

func TestEmailValidationHandler_CheckAndJobActions(t *testing.T) {
	service, h := setupEmailValidationHandlerTest(t)

	service.EXPECT().Check(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, req domain.EmailValidationStageRequest) (*domain.EmailValidationStageResult, error) {
		assert.Equal(t, "ws1", req.WorkspaceID)
		assert.Equal(t, []string{"a@example.test"}, req.Emails)
		return &domain.EmailValidationStageResult{JobID: "j1", NewRows: 1}, nil
	})
	rec := evPost(h.handleCheck, `{"workspace_id":"ws1","emails":["a@example.test"]}`)
	assert.Equal(t, http.StatusOK, rec.Code)
	assert.Contains(t, rec.Body.String(), `"job_id":"j1"`)

	service.EXPECT().Check(gomock.Any(), gomock.Any()).Return(nil, domain.NewValidationError("emails or csv is required"))
	assert.Equal(t, http.StatusBadRequest, evPost(h.handleCheck, `{"workspace_id":"ws1"}`).Code)
	assert.Equal(t, http.StatusBadRequest, evPost(h.handleCheck, `nope`).Code)

	service.EXPECT().PauseJob(gomock.Any(), "ws1", "j1").Return(nil)
	service.EXPECT().ResumeJob(gomock.Any(), "ws1", "j1").Return(domain.ErrEmailValidationJobState)
	service.EXPECT().CancelJob(gomock.Any(), "ws1", "j1").Return(nil)
	assert.Equal(t, http.StatusOK, evPost(h.jobAction("pause"), `{"workspace_id":"ws1","job_id":"j1"}`).Code)
	assert.Equal(t, http.StatusConflict, evPost(h.jobAction("resume"), `{"workspace_id":"ws1","job_id":"j1"}`).Code)
	assert.Equal(t, http.StatusOK, evPost(h.jobAction("cancel"), `{"workspace_id":"ws1","job_id":"j1"}`).Code)
	assert.Equal(t, http.StatusBadRequest, evPost(h.jobAction("cancel"), `{"workspace_id":"ws1"}`).Code)
}

func TestEmailValidationHandler_RestartMicrosoftLane(t *testing.T) {
	service, h := setupEmailValidationHandlerTest(t)
	service.EXPECT().RestartMicrosoftLane(gomock.Any(), "ws1", "Microsoft answers again", "", 0).Return(nil)
	service.EXPECT().RestartMicrosoftLane(gomock.Any(), "ws1", "short", "", 0).Return(domain.NewValidationError("a reason of at least 10 characters is required"))
	service.EXPECT().RestartMicrosoftLane(gomock.Any(), "ws1", "not stopped now", "", 0).Return(domain.ErrEmailValidationLaneNotStopped)
	service.EXPECT().RestartMicrosoftLane(gomock.Any(), "ws1", "an api key tries", "", 0).Return(&domain.ErrUnauthorized{Message: "only a workspace owner can start the Microsoft lane again"})

	assert.Equal(t, http.StatusOK, evPost(h.handleRestartMicrosoftLane, `{"workspace_id":"ws1","reason":"Microsoft answers again"}`).Code)
	assert.Equal(t, http.StatusBadRequest, evPost(h.handleRestartMicrosoftLane, `{"workspace_id":"ws1","reason":"short"}`).Code)
	assert.Equal(t, http.StatusConflict, evPost(h.handleRestartMicrosoftLane, `{"workspace_id":"ws1","reason":"not stopped now"}`).Code)
	assert.Equal(t, http.StatusForbidden, evPost(h.handleRestartMicrosoftLane, `{"workspace_id":"ws1","reason":"an api key tries"}`).Code)
	// A server named is passed on as it is: 0 and 1 are the first, another number a server of the list (the service refuses one that is not in it).
	service.EXPECT().RestartMicrosoftLane(gomock.Any(), "ws1", "start the lane of server 2", "", 2).Return(nil)
	service.EXPECT().RestartMicrosoftLane(gomock.Any(), "ws1", "start a server that is not there", "", 7).Return(domain.NewValidationError("there is no server 7"))
	assert.Equal(t, http.StatusOK, evPost(h.handleRestartMicrosoftLane, `{"workspace_id":"ws1","reason":"start the lane of server 2","server":2}`).Code)
	assert.Equal(t, http.StatusBadRequest, evPost(h.handleRestartMicrosoftLane, `{"workspace_id":"ws1","reason":"start a server that is not there","server":7}`).Code)
	// A lane named is passed on as it is: "web", "ms_mail", or anything (the service refuses what it does not know).
	service.EXPECT().RestartMicrosoftLane(gomock.Any(), "ws1", "start the mail lane", "ms_mail", 0).Return(nil)
	service.EXPECT().RestartMicrosoftLane(gomock.Any(), "ws1", "start the web lane", "web", 0).Return(nil)
	service.EXPECT().RestartMicrosoftLane(gomock.Any(), "ws1", "start another lane", "gmail", 0).Return(domain.NewValidationError(`lane must be "web" or "ms_mail" when it is given`))
	assert.Equal(t, http.StatusOK, evPost(h.handleRestartMicrosoftLane, `{"workspace_id":"ws1","reason":"start the mail lane","lane":"ms_mail"}`).Code)
	assert.Equal(t, http.StatusOK, evPost(h.handleRestartMicrosoftLane, `{"workspace_id":"ws1","reason":"start the web lane","lane":"web"}`).Code)
	assert.Equal(t, http.StatusBadRequest, evPost(h.handleRestartMicrosoftLane, `{"workspace_id":"ws1","reason":"start another lane","lane":"gmail"}`).Code)
	assert.Equal(t, http.StatusBadRequest, evPost(h.handleRestartMicrosoftLane, `{"reason":"no workspace here"}`).Code)
	assert.Equal(t, http.StatusBadRequest, evPost(h.handleRestartMicrosoftLane, `nope`).Code)
	get := httptest.NewRecorder()
	h.handleRestartMicrosoftLane(get, httptest.NewRequest(http.MethodGet, "/api/emailValidation.restartMicrosoftLane", nil))
	assert.Equal(t, http.StatusMethodNotAllowed, get.Code)
}

// D21 (d): the small actions limit their body like "check a list" does: a body far over what a
// workspace id, a job id and a reason need is refused, and the service is never called.
func TestEmailValidationHandler_SmallActionsLimitTheirBody(t *testing.T) {
	_, h := setupEmailValidationHandlerTest(t) // no call to the service is expected at all
	padding := bytes.Repeat([]byte("x"), 1<<20)
	assert.Equal(t, http.StatusBadRequest, evPost(h.handleRestartMicrosoftLane,
		`{"workspace_id":"ws1","reason":"Microsoft answers again","padding":"`+string(padding)+`"}`).Code)
	for _, action := range []string{"pause", "resume", "cancel"} {
		assert.Equal(t, http.StatusBadRequest, evPost(h.jobAction(action),
			`{"workspace_id":"ws1","job_id":"j1","padding":"`+string(padding)+`"}`).Code, action)
	}
}

// Somebody closes the page of an import while it loads (12 December, 18:28 UTC): the reads come back cancelled, with the
// words PostgreSQL uses, and no error is logged. The same words without a cancelled request are a fault.
func TestEmailValidationHandler_ACancelledRequestIsNoServerError(t *testing.T) {
	dbErr := errors.New("failed to read the times of the job's rows: pq: canceling statement due to user request")
	for name, cancelled := range map[string]bool{"closed by the browser": true, "a real fault": false} {
		t.Run(name, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			service := mocks.NewMockEmailValidationService(ctrl)
			log := pkgmocks.NewMockLogger(ctrl)
			log.EXPECT().WithField(gomock.Any(), gomock.Any()).Return(log).AnyTimes()
			if cancelled {
				log.EXPECT().Info("Failed to read the job")
			} else {
				log.EXPECT().Error("Failed to read the job")
			}
			h := NewEmailValidationHandler(service, func() ([]byte, error) { return []byte("secret"), nil }, log, false)
			service.EXPECT().GetJob(gomock.Any(), "ws1", "j1").Return(nil, dbErr)

			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			if cancelled {
				cancel()
			}
			rec := httptest.NewRecorder()
			h.handleJob(rec, httptest.NewRequest(http.MethodGet, "/api/emailValidation.job?workspace_id=ws1&job_id=j1", nil).WithContext(ctx))
			assert.Equal(t, http.StatusInternalServerError, rec.Code)
		})
	}
}
