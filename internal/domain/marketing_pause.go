package domain

import (
	"context"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"
)

//go:generate mockgen -destination mocks/mock_marketing_pause_service.go -package mocks github.com/Notifuse/notifuse/internal/domain MarketingPauseService

// MarketingPauseReasonMax is the longest reason a pause of all marketing keeps.
const MarketingPauseReasonMax = 200

// MarketingPause is the one switch that holds every marketing email of the workspace: while it is on no
// email of a flow or a broadcast leaves, a Welcome flow's included, whatever the night pause of any level
// says. Transactional mail goes on. The emails stay queued as they are and the flows keep their people, so
// the usual limits pace what leaves after the resume. It is kept with the sending rules and written only
// through WorkspaceRepository.SetMarketingPause; a save of the rules leaves it alone.
type MarketingPause struct {
	On bool `json:"on"`
	// Since is when it was last switched on or off, By who did it (the email, or the id of a user with
	// none) and ByName that person's name.
	Since  time.Time `json:"since"`
	By     string    `json:"by"`
	ByName string    `json:"by_name"`
	// Reason is what the person wrote when switching it on.
	Reason string `json:"reason,omitempty"`
}

// MarketingPauseAnswer is the switch as the API answers it; Waiting is the number of marketing emails that
// are due and held by it, only when it was asked for.
type MarketingPauseAnswer struct {
	On      bool       `json:"on"`
	Since   *time.Time `json:"since,omitempty"`
	By      string     `json:"by"`
	ByName  string     `json:"by_name"`
	Reason  string     `json:"reason"`
	Waiting *int       `json:"waiting,omitempty"`
}

// SetMarketingPauseRequest switches the pause of all marketing on or off.
type SetMarketingPauseRequest struct {
	WorkspaceID string `json:"workspace_id"`
	On          *bool  `json:"on"`
	Reason      string `json:"reason,omitempty"`
}

// Validate refuses a request that does not say what it wants: a body without "on" must not resume.
func (r *SetMarketingPauseRequest) Validate() error {
	if strings.TrimSpace(r.WorkspaceID) == "" {
		return fmt.Errorf("workspace_id is required")
	}
	if r.On == nil {
		return fmt.Errorf("on is required: true pauses all marketing, false resumes it")
	}
	r.Reason = strings.TrimSpace(r.Reason)
	if utf8.RuneCountInString(r.Reason) > MarketingPauseReasonMax {
		return fmt.Errorf("reason is too long: at most %d characters", MarketingPauseReasonMax)
	}
	return nil
}

// MarketingPauseService switches the pause of all marketing and answers it.
type MarketingPauseService interface {
	Set(ctx context.Context, req SetMarketingPauseRequest) (*MarketingPauseAnswer, error)
	// Get answers the switch; count adds how many emails wait for it, one count over the queue.
	Get(ctx context.Context, workspaceID string, count bool) (*MarketingPauseAnswer, error)
}

// MarketingPausedMessage is what a refusal says while all marketing is paused and a person asks to send a
// broadcast straight away.
const MarketingPausedMessage = "All marketing is paused. Resume it to send this broadcast."

// MarketingPausedError refuses a marketing send that would go out past the queue while all marketing is
// paused. Nothing was wrong with the request: it works again after the resume, so it answers 409.
type MarketingPausedError struct {
	Message string
}

// Error implements the error interface.
func (e *MarketingPausedError) Error() string {
	return e.Message
}

// NewMarketingPausedError creates the refusal of a send while all marketing is paused.
func NewMarketingPausedError() *MarketingPausedError {
	return &MarketingPausedError{Message: MarketingPausedMessage}
}
