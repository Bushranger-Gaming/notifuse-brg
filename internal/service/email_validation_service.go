package service

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/pkg/logger"
	"github.com/Notifuse/notifuse/pkg/reacher"
)

// EmailValidationService is the email validation API: the connection test, and (further down
// this file's neighbours) the status, the upload jobs and the "check a list" page. Every probe
// call it makes goes through the email validation integration of the workspace; nothing about
// the probe lives anywhere else.
type EmailValidationService struct {
	authService   domain.AuthService
	workspaceRepo domain.WorkspaceRepository
	logger        logger.Logger
	// httpClient is the transport of every probe call; nil means a default client.
	httpClient *http.Client
	now        func() time.Time
	// testAddress is the one address Test connection checks.
	testAddress string
}

// SetTestAddress points Test connection at another address. It exists for the test bed, whose
// probe may only ever be asked about reserved domains; production keeps the fixed address.
func (s *EmailValidationService) SetTestAddress(address string) { s.testAddress = address }

// NewEmailValidationService creates the service.
func NewEmailValidationService(authService domain.AuthService, workspaceRepo domain.WorkspaceRepository, log logger.Logger) *EmailValidationService {
	return &EmailValidationService{
		authService:   authService,
		workspaceRepo: workspaceRepo,
		logger:        log,
		now:           time.Now,
		testAddress:   domain.EmailValidationTestAddress,
	}
}

// reacherClient is a client for one set of integration settings.
func (s *EmailValidationService) reacherClient(settings *domain.EmailValidationSettings) *reacher.Client {
	return &reacher.Client{
		BaseURL:            settings.EndpointURL,
		AccessClientID:     settings.AccessClientID,
		AccessClientSecret: settings.AccessClientSecret,
		HTTP:               s.httpClient,
	}
}

// classifyProbeError turns a failed call into the code and words of the connection test. The
// words never carry the address or the token.
func classifyProbeError(err error) (code, message string, status int) {
	var statusErr *reacher.StatusError
	switch {
	case errors.Is(err, reacher.ErrAccessRejected):
		return domain.EmailValidationErrorAccessRejected, "Access token rejected", 0
	case errors.Is(err, reacher.ErrBadEndpoint):
		return domain.EmailValidationErrorBadEndpoint, "The endpoint URL is not valid", 0
	case errors.As(err, &statusErr):
		return domain.EmailValidationErrorHTTPStatus, fmt.Sprintf("The endpoint answered HTTP %d", statusErr.Code), statusErr.Code
	case errors.Is(err, context.DeadlineExceeded):
		return domain.EmailValidationErrorUnreachable, "The endpoint did not answer in time", 0
	default:
		return domain.EmailValidationErrorUnreachable, err.Error(), 0
	}
}

// TestConnection checks the fixed test address through the endpoint and token it is given. It
// needs the owner of the workspace, as the integration itself does: it may use the stored secret.
func (s *EmailValidationService) TestConnection(ctx context.Context, req domain.TestEmailValidationRequest) (*domain.TestEmailValidationResult, error) {
	if err := req.Validate(); err != nil {
		return nil, err
	}
	ctx, user, userWorkspace, err := s.authService.AuthenticateUserForWorkspace(ctx, req.WorkspaceID)
	if err != nil {
		return nil, fmt.Errorf("failed to authenticate user: %w", err)
	}
	if userWorkspace.Role != "owner" {
		s.logger.WithField("workspace_id", req.WorkspaceID).WithField("user_id", user.ID).Error("User is not an owner of the workspace")
		return nil, &domain.ErrUnauthorized{Message: "user is not an owner of the workspace"}
	}

	settings := &domain.EmailValidationSettings{}
	if req.IntegrationID != "" {
		workspace, err := s.workspaceRepo.GetByID(ctx, req.WorkspaceID)
		if err != nil {
			return nil, err
		}
		integration := workspace.GetIntegrationByID(req.IntegrationID)
		if integration == nil || integration.Type != domain.IntegrationTypeEmailValidation || integration.EmailValidationSettings == nil {
			return nil, fmt.Errorf("integration not found")
		}
		stored := *integration.EmailValidationSettings
		settings = &stored
	}
	// What was typed wins over what is stored. The secret falls back to the stored one only
	// while the client id is the stored one too: a new id with a blank secret is a new token
	// whose secret has not been typed, and must not be sent with the old secret.
	if req.EndpointURL != "" {
		settings.EndpointURL = req.EndpointURL
	}
	storedID := settings.AccessClientID
	if req.AccessClientID != "" {
		settings.AccessClientID = req.AccessClientID
	}
	if req.AccessClientSecret != "" {
		settings.AccessClientSecret = req.AccessClientSecret
	} else if req.IntegrationID != "" && settings.AccessClientID != storedID {
		settings.AccessClientSecret = ""
	}

	result := &domain.TestEmailValidationResult{TestAddress: s.testAddress}
	started := s.now()
	probed, err := s.reacherClient(settings).Check(ctx, s.testAddress)
	result.DurationMS = s.now().Sub(started).Milliseconds()
	if err != nil {
		result.ErrorCode, result.Error, result.HTTPStatus = classifyProbeError(err)
		// No address and no token in the log line.
		s.logger.WithField("workspace_id", req.WorkspaceID).WithField("error_code", result.ErrorCode).Info("Email validation connection test failed")
		return result, nil
	}
	result.Reachable = true
	result.Status = string(probed.Outcome)
	result.SubReasons = probed.SubReasons
	result.ReacherVersion = probed.ReacherVersion
	return result, nil
}
