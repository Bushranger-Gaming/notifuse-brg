package broadcast

import (
	"context"
	"errors"
	"fmt"
)

var (
	// ErrRecipientSkipped is returned when a recipient is skipped due to feed error
	ErrRecipientSkipped = errors.New("recipient skipped due to feed error")
	// ErrBroadcastShouldPause is returned when the broadcast cannot go on until someone fixes
	// something: a recipient feed that keeps failing, a variation sender that was deleted, a
	// sender pool whose position cannot be read, or a sender pool none of whose senders can send
	ErrBroadcastShouldPause = errors.New("broadcast should pause")
	// ErrSenderPoolNoneCanSend is what a batch returns, wrapped in ErrBroadcastShouldPause, when a
	// variation has a sender pool and none of its senders can send marketing email (every one was
	// removed from its integration, or only an integration too transactional for marketing owns
	// it). The pool is the variation's only way to send, so the broadcast pauses; it never falls
	// back to the template's sender or the integration's default sender, which may be a sender the
	// variation did not choose. Resuming builds the batch again, and it goes out through the pool
	// once a sender of it can send
	ErrSenderPoolNoneCanSend = errors.New("none of its senders can send marketing email")
	// ErrSenderPoolPositionUnavailable is what a batch returns, wrapped in ErrBroadcastShouldPause, when
	// it could not read the position of a sequential sender pool after retrying: sending on would
	// either guess the turn or skip it, so the broadcast pauses until the database answers
	ErrSenderPoolPositionUnavailable = errors.New("sender pool position unavailable")
	// ErrSenderPoolInvalid is what a batch returns, wrapped in ErrBroadcastShouldPause, when a
	// variation's sender pool cannot pick a sender (a mode no code knows, which a saved pool never has)
	ErrSenderPoolInvalid = errors.New("sender pool invalid")
)

// errVariationSenderMissing is what checkVariationSenders returns, before a batch sends or
// enqueues anything, when the sender a variation chose is no longer on the email provider.
// Every recipient sent that variation would fail the same way, so the broadcast pauses for the
// sender to be restored or another one chosen, rather than counting each recipient as a failed
// build and moving on.
func errVariationSenderMissing(templateID string, err error) error {
	return fmt.Errorf("%w: the sender of the variation with template %s: %w", ErrBroadcastShouldPause, templateID, err)
}

// ErrorCode represents specific error conditions in the broadcast system
type ErrorCode string

const (
	// Template related errors
	ErrCodeTemplateMissing ErrorCode = "TEMPLATE_MISSING"
	ErrCodeTemplateInvalid ErrorCode = "TEMPLATE_INVALID"
	ErrCodeTemplateCompile ErrorCode = "TEMPLATE_COMPILE_FAILED"
	ErrCodeSenderNotFound  ErrorCode = "SENDER_NOT_FOUND"

	// Recipient related errors
	ErrCodeRecipientFetch ErrorCode = "RECIPIENT_FETCH_FAILED"
	ErrCodeNoRecipients   ErrorCode = "NO_RECIPIENTS"

	// Broadcast related errors
	ErrCodeBroadcastNotFound ErrorCode = "BROADCAST_NOT_FOUND"
	ErrCodeBroadcastInvalid  ErrorCode = "BROADCAST_INVALID"

	// Sending related errors
	ErrCodeSendFailed        ErrorCode = "SEND_FAILED"
	ErrCodeRateLimitExceeded ErrorCode = "RATE_LIMIT_EXCEEDED"
	ErrCodeCircuitOpen       ErrorCode = "CIRCUIT_OPEN"

	// Task related errors
	ErrCodeTaskStateInvalid   ErrorCode = "TASK_STATE_INVALID"
	ErrCodeTaskTimeout        ErrorCode = "TASK_TIMEOUT"
	ErrCodeBroadcastCancelled ErrorCode = "BROADCAST_CANCELLED"
	// ErrCodeInterrupted marks a run cut short by its context going away
	// (server shutdown, a dispatcher hanging up) rather than by anything wrong
	// with the broadcast. Distinguishing it matters: these used to surface as
	// BROADCAST_NOT_FOUND, which sent everyone reading the logs looking for a
	// deleted broadcast.
	ErrCodeInterrupted ErrorCode = "INTERRUPTED"

	// Recipient feed errors
	ErrCodeRecipientFeedFailed  ErrorCode = "RECIPIENT_FEED_FAILED"
	ErrCodeRecipientSkipped     ErrorCode = "RECIPIENT_SKIPPED"
	ErrCodeBroadcastShouldPause ErrorCode = "BROADCAST_SHOULD_PAUSE"
)

// BroadcastError represents an error in the broadcast system with context
type BroadcastError struct {
	Code      ErrorCode
	Message   string
	TaskID    string
	Retryable bool
	Err       error
}

// Error implements the error interface
func (e *BroadcastError) Error() string {
	if e.Err != nil {
		if e.TaskID != "" {
			return fmt.Sprintf("[%s] %s (task: %s): %v", e.Code, e.Message, e.TaskID, e.Err)
		}
		return fmt.Sprintf("[%s] %s: %v", e.Code, e.Message, e.Err)
	}
	// Fallback when Err is nil
	if e.TaskID != "" {
		return fmt.Sprintf("[%s] %s (task: %s)", e.Code, e.Message, e.TaskID)
	}
	return fmt.Sprintf("[%s] %s", e.Code, e.Message)
}

// Unwrap returns the underlying error
func (e *BroadcastError) Unwrap() error {
	return e.Err
}

// NewBroadcastError creates a new broadcast error
func NewBroadcastError(code ErrorCode, message string, retryable bool, err error) *BroadcastError {
	return &BroadcastError{
		Code:      code,
		Message:   message,
		Retryable: retryable,
		Err:       err,
	}
}

// NewBroadcastErrorWithTask creates a new broadcast error with task ID
func NewBroadcastErrorWithTask(code ErrorCode, message string, taskID string, retryable bool, err error) *BroadcastError {
	return &BroadcastError{
		Code:      code,
		Message:   message,
		TaskID:    taskID,
		Retryable: retryable,
		Err:       err,
	}
}

// IsInterrupted reports whether err was caused by the run's context going
// away rather than by a problem with the broadcast itself. Such a run has lost
// nothing — its progress is checkpointed — so it should be resumed, never
// treated as a permanent failure.
func IsInterrupted(err error) bool {
	if err == nil {
		return false
	}
	return errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)
}

// wrapIfInterrupted converts a context cancellation into an INTERRUPTED
// broadcast error, leaving every other error to the caller's own
// classification.
func wrapIfInterrupted(err error) (*BroadcastError, bool) {
	if !IsInterrupted(err) {
		return nil, false
	}
	return NewBroadcastError(ErrCodeInterrupted, "broadcast run interrupted", true, err), true
}

// IsRetryable returns whether the error is retryable
func IsRetryable(err error) bool {
	if err == nil {
		return false
	}
	if e, ok := err.(*BroadcastError); ok {
		return e.Retryable
	}
	return false
}
