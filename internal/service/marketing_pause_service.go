package service

import (
	"context"
	"fmt"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/pkg/logger"
)

// marketingPauseService is the switch that pauses all marketing of a workspace. The sending itself asks
// the workspace's rules (domain.NightPauseInForce), so nothing has to be told when it changes: the queue
// worker reads the workspaces at every round.
type marketingPauseService struct {
	authService   domain.AuthService
	workspaceRepo domain.WorkspaceRepository
	queueRepo     domain.EmailQueueRepository
	logger        logger.Logger
	now           func() time.Time
}

// NewMarketingPauseService creates a MarketingPauseService.
func NewMarketingPauseService(authService domain.AuthService, workspaceRepo domain.WorkspaceRepository, queueRepo domain.EmailQueueRepository, log logger.Logger) domain.MarketingPauseService {
	return &marketingPauseService{authService: authService, workspaceRepo: workspaceRepo, queueRepo: queueRepo, logger: log, now: time.Now}
}

// Set switches the pause on or off. Owners only, like the sending rules it belongs to. Switching on what
// is on already keeps who paused and since when, and is no error: two people may press it at once.
func (s *marketingPauseService) Set(ctx context.Context, req domain.SetMarketingPauseRequest) (*domain.MarketingPauseAnswer, error) {
	if err := req.Validate(); err != nil {
		return nil, domain.NewValidationError(err.Error())
	}
	ctx, user, userWorkspace, err := s.authService.AuthenticateUserForWorkspace(ctx, req.WorkspaceID)
	if err != nil {
		return nil, fmt.Errorf("failed to authenticate user: %w", err)
	}
	if userWorkspace.Role != "owner" {
		return nil, &domain.ErrUnauthorized{Message: "Only workspace owners can pause or resume all marketing"}
	}
	pause := domain.MarketingPause{On: *req.On, Since: s.now().UTC(), By: user.Email, ByName: user.Name}
	if pause.By == "" {
		pause.By = user.ID
	}
	if pause.On {
		pause.Reason = req.Reason
	}
	// A resume replaces the stored pause, so the pause that ends is read before the write for the audit
	// record: the repository's interface stays as it is. A read that fails costs the record two keys and
	// never the resume.
	var ended *domain.MarketingPause
	if !pause.On {
		if workspace, err := s.workspaceRepo.GetByID(ctx, req.WorkspaceID); err != nil {
			s.logger.WithField("workspace_id", req.WorkspaceID).WithField("error", err.Error()).Warn("Failed to read the pause that a resume ends")
		} else if stored := workspace.Settings.EffectiveSendingRules().MarketingPause; stored != nil && stored.On {
			ended = stored
		}
	}
	stands, changed, err := s.workspaceRepo.SetMarketingPause(ctx, req.WorkspaceID, pause)
	if err != nil {
		s.logger.WithField("workspace_id", req.WorkspaceID).WithField("error", err.Error()).Error("Failed to write the pause of all marketing")
		return nil, err
	}
	if changed {
		word := "resumed"
		if stands.On {
			word = "paused"
		}
		s.logger.WithField("workspace_id", req.WorkspaceID).WithField("user_id", user.ID).Info("All marketing of the workspace was " + word)
		if audit := domain.AuditFromContext(ctx); audit != nil {
			audit.AddMetadata("on", stands.On)
			if stands.On && stands.Reason != "" {
				audit.AddMetadata("reason", stands.Reason)
			}
			if !stands.On && ended != nil {
				audit.AddMetadata("paused_since", ended.Since.UTC())
				audit.AddMetadata("paused_by", ended.By)
			}
		}
	}
	return s.answer(ctx, req.WorkspaceID, &stands, true)
}

// Get answers the switch to every member of the workspace: each page shows that marketing is paused.
func (s *marketingPauseService) Get(ctx context.Context, workspaceID string, count bool) (*domain.MarketingPauseAnswer, error) {
	ctx, _, _, err := s.authService.AuthenticateUserForWorkspace(ctx, workspaceID)
	if err != nil {
		return nil, fmt.Errorf("failed to authenticate user: %w", err)
	}
	workspace, err := s.workspaceRepo.GetByID(ctx, workspaceID)
	if err != nil {
		return nil, err
	}
	return s.answer(ctx, workspaceID, workspace.Settings.EffectiveSendingRules().MarketingPause, count)
}

func (s *marketingPauseService) answer(ctx context.Context, workspaceID string, pause *domain.MarketingPause, count bool) (*domain.MarketingPauseAnswer, error) {
	answer := &domain.MarketingPauseAnswer{}
	if pause != nil {
		answer.On, answer.By, answer.ByName, answer.Reason = pause.On, pause.By, pause.ByName, pause.Reason
		if !pause.Since.IsZero() {
			since := pause.Since
			answer.Since = &since
		}
	}
	if !count {
		return answer, nil
	}
	waiting, err := s.queueRepo.CountDue(ctx, workspaceID)
	if err != nil {
		// The switch has been read, or written: that is the answer, the number is an extra.
		s.logger.WithField("workspace_id", workspaceID).WithField("error", err.Error()).Warn("Failed to count the emails that wait")
		return answer, nil
	}
	answer.Waiting = &waiting
	return answer, nil
}
