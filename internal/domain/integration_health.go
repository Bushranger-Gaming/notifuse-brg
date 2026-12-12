package domain

import (
	"context"
	"time"
)

// The words of IntegrationHealth.LastErrorClass. They are the words pkg/emailerror
// already classifies a send's error with (emailerror.ErrorType); they are spelt here
// because the domain package cannot import that one, and a test pins the two lists
// together.
const (
	IntegrationErrorClassRecipient = "recipient"
	IntegrationErrorClassProvider  = "provider"
	IntegrationErrorClassUnknown   = "unknown"
)

// IntegrationErrorClasses is every class a refusal can be reported with. last_error_class is never
// recipient: those refusals are counted apart.
var IntegrationErrorClasses = []string{
	IntegrationErrorClassRecipient,
	IntegrationErrorClassProvider,
	IntegrationErrorClassUnknown,
}

// MaxIntegrationHealthErrorLength is how much of a provider's error text the health
// answer keeps.
const MaxIntegrationHealthErrorLength = 200

// IntegrationHealthAddressMask stands in for every email address in a stored error.
const IntegrationHealthAddressMask = "[address]"

// IntegrationHealth is what one email integration's sends did since the server started
// (workspaces.integrationHealth). It is kept in memory, so a restart empties it, and a
// field says "nothing" with null, never with a zero that would read as healthy:
//
//   - LastSentAt, LastError, LastErrorClass and LastErrorAt are null until there is such
//     an event since the server started.
//   - ErrorsLastHour is null until a send has reached the provider since the server
//     started; from then on it is a number, 0 included. RecipientErrorsLastHour is null
//     exactly when it is.
//   - A refusal of class recipient (a bad address) counts in RecipientErrorsLastHour only: it
//     proves the provider was reached, and says nothing bad of it.
//   - Waiting is always a number: the queue's emails of this integration that are pending,
//     or failed with a retry to come.
//
// Only outcomes that reached the provider count. A held sender domain, a switched-off
// integration, a wait for the throttle and a suppressed address never do.
type IntegrationHealth struct {
	// LastSentAt is when the provider last accepted an email of this integration.
	LastSentAt *time.Time `json:"last_sent_at"`
	// ErrorsLastHour is how many sends the provider refused in the last 60 minutes, bad
	// addresses (class recipient) left out.
	ErrorsLastHour *int `json:"errors_last_hour"`
	// RecipientErrorsLastHour is how many it refused in that time for the address.
	RecipientErrorsLastHour *int `json:"recipient_errors_last_hour"`
	// LastError is the provider's text for its last refusal (class recipient left out), cut to 200 characters, with
	// every email address in it replaced by "[address]".
	LastError *string `json:"last_error"`
	// LastErrorClass is the class pkg/emailerror gave that refusal: provider or unknown.
	LastErrorClass *string `json:"last_error_class"`
	// LastErrorAt is when that refusal happened.
	LastErrorAt *time.Time `json:"last_error_at"`
	// Waiting is how many of the integration's queued emails are waiting to go.
	Waiting int64 `json:"waiting"`
}

// IntegrationHealthResponse is the answer of GET /api/workspaces.integrationHealth.
type IntegrationHealthResponse struct {
	// Since is when this server started counting: the page can say "no sends since 14:00".
	Since time.Time `json:"since"`
	// Integrations has a key for every email integration of the workspace, one with
	// nothing to report too. It is {} when the workspace has none.
	Integrations map[string]IntegrationHealth `json:"integrations"`
}

// IntegrationHealthRecorder is what the send paths report a provider call's outcome to.
// Both methods are for outcomes that reached the provider only; an implementation must
// be safe for concurrent use and must do no work on the hot path beyond bookkeeping.
type IntegrationHealthRecorder interface {
	// RecordAccepted notes that the provider accepted an email.
	RecordAccepted(workspaceID, integrationID string)
	// RecordRefused notes that the provider refused an email: its error text and the
	// class pkg/emailerror gave it (one of IntegrationErrorClasses).
	RecordRefused(workspaceID, integrationID, class string, cause error)
	// RecordPaced notes that the provider answered "too fast" to a queued email, which goes
	// back to the queue and is sent later: the provider was reached, and it is no error.
	RecordPaced(workspaceID, integrationID string)
}

// IntegrationHealthReader is what the route reads: what happened since the server
// started, without the queue's count, which the workspace service adds.
type IntegrationHealthReader interface {
	// Started is when the recorder began.
	Started() time.Time
	// Health answers the integrations asked for, a key for each, in the shape the route
	// answers (Waiting left 0 for the caller to fill).
	Health(workspaceID string, integrationIDs []string) map[string]IntegrationHealth
}

// IntegrationHealthWaiting counts the queue's waiting emails of the given integrations of a
// workspace in one grouped query.
type IntegrationHealthWaiting interface {
	CountWaitingByIntegration(ctx context.Context, workspaceID string, integrationIDs []string) (map[string]int64, error)
}
