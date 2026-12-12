package domain

import (
	"context"
	"fmt"
	"strings"
)

//go:generate mockgen -destination mocks/mock_email_validation_service.go -package mocks github.com/Notifuse/notifuse/internal/domain EmailValidationService

// EmailValidationService is what the email validation routes call.
type EmailValidationService interface {
	// TestConnection runs ONE probe of the fixed test address through the endpoint and token it is
	// given, and answers what happened. A failed test is an answer, not an error.
	TestConnection(ctx context.Context, req TestEmailValidationRequest) (*TestEmailValidationResult, error)
}

// TestEmailValidationRequest is the body of emailValidation.testConnection. The form may test
// what was just typed before saving it: every field left out falls back to the stored
// integration named by IntegrationID, so the secret never has to leave the server to be tested.
type TestEmailValidationRequest struct {
	WorkspaceID        string `json:"workspace_id"`
	IntegrationID      string `json:"integration_id,omitempty"`
	EndpointURL        string `json:"endpoint_url,omitempty"`
	AccessClientID     string `json:"access_client_id,omitempty"`
	AccessClientSecret string `json:"access_client_secret,omitempty"`
}

// Validate checks the request is usable.
func (r *TestEmailValidationRequest) Validate() error {
	if strings.TrimSpace(r.WorkspaceID) == "" {
		return fmt.Errorf("workspace_id is required")
	}
	if strings.TrimSpace(r.IntegrationID) == "" && strings.TrimSpace(r.EndpointURL) == "" {
		return fmt.Errorf("endpoint_url or integration_id is required")
	}
	return nil
}

// Error codes of a failed connection test, for the console to word.
const (
	EmailValidationErrorAccessRejected = "access_rejected"
	EmailValidationErrorUnreachable    = "unreachable"
	EmailValidationErrorBadEndpoint    = "bad_endpoint"
	EmailValidationErrorHTTPStatus     = "http_status"
	EmailValidationErrorBadAnswer      = "bad_answer"
	EmailValidationErrorBusy           = "busy"
	EmailValidationErrorNotConfigured  = "not_configured"
)

// TestEmailValidationResult is what Test connection found.
type TestEmailValidationResult struct {
	// Reachable is true when the probe answered a check with a verdict.
	Reachable bool `json:"reachable"`
	// Status is the verdict for the test address: safe, risky, invalid or unknown. Empty when
	// the probe was not reached.
	Status string `json:"status,omitempty"`
	// SubReasons are the probe's sub-reasons for the verdict.
	SubReasons []string `json:"sub_reasons,omitempty"`
	// ReacherVersion is the probe's own version.
	ReacherVersion string `json:"reacher_version,omitempty"`
	// ErrorCode is one of the EmailValidationError constants when the probe was not reached.
	ErrorCode string `json:"error_code,omitempty"`
	// Error says it in plain words ("Access token rejected").
	Error string `json:"error,omitempty"`
	// HTTPStatus is the status of an answer that was not a verdict.
	HTTPStatus int `json:"http_status,omitempty"`
	// DurationMS is how long the call took.
	DurationMS int64 `json:"duration_ms"`
	// TestAddress is the fixed address that was checked.
	TestAddress string `json:"test_address"`
}
