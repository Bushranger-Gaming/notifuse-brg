package service

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/pkg/logger"
)

// NightPauseService writes and answers the night pause settings of a workspace, through the
// repository of the night_pauses table. The workspace's own rule is part of the sending
// rules and is written where they are (workspaces.updateSendingRules); this service owns the
// levels' own settings and the one list of them.
type nightPauseService struct {
	authService    domain.AuthService
	workspaceRepo  domain.WorkspaceRepository
	nightRepo      domain.NightPauseRepository
	automationRepo domain.AutomationRepository
	broadcastRepo  domain.BroadcastRepository
	// queueRepo answers which finished broadcasts still have rows waiting in the queue.
	queueRepo domain.EmailQueueRepository
	logger    logger.Logger
	now       func() time.Time
}

// NewNightPauseService creates a NightPauseService.
func NewNightPauseService(
	authService domain.AuthService,
	workspaceRepo domain.WorkspaceRepository,
	nightRepo domain.NightPauseRepository,
	automationRepo domain.AutomationRepository,
	broadcastRepo domain.BroadcastRepository,
	queueRepo domain.EmailQueueRepository,
	log logger.Logger,
) domain.NightPauseService {
	return &nightPauseService{
		authService:    authService,
		workspaceRepo:  workspaceRepo,
		nightRepo:      nightRepo,
		automationRepo: automationRepo,
		broadcastRepo:  broadcastRepo,
		queueRepo:      queueRepo,
		logger:         log,
		now:            time.Now,
	}
}

// permissionFor names the permission the level's own write needs: the same as the
// neighbours', so a role that may write the flow may write its pause.
func permissionFor(kind string) (domain.PermissionResource, domain.PermissionType) {
	switch kind {
	case domain.NightPauseKindAutomation:
		return domain.PermissionResourceAutomations, domain.PermissionTypeWrite
	case domain.NightPauseKindBroadcast:
		return domain.PermissionResourceBroadcasts, domain.PermissionTypeWrite
	default:
		// What senderDomains.update needs: the domains' writes are held to the broadcasts
		// write, and so is the pause of a sender domain.
		return domain.PermissionResourceBroadcasts, domain.PermissionTypeWrite
	}
}

// Set writes one level's own setting and answers the setting as it now stands and what is
// in force for the level now.
func (s *nightPauseService) Set(ctx context.Context, req domain.SetNightPauseRequest, updatedBy string) (domain.SetNightPauseAnswer, error) {
	ctx, user, userWorkspace, err := s.authService.AuthenticateUserForWorkspace(ctx, req.WorkspaceID)
	if err != nil {
		return domain.SetNightPauseAnswer{}, fmt.Errorf("failed to authenticate user: %w", err)
	}
	if updatedBy == "" && user != nil {
		updatedBy = user.ID
	}
	resource, permission := permissionFor(req.Kind)
	if !userWorkspace.HasPermission(resource, permission) {
		return domain.SetNightPauseAnswer{}, domain.NewPermissionError(
			resource,
			permission,
			"Insufficient permissions: writing the night pause of this kind needs the write access of its own page",
		)
	}
	if err := req.Validate(); err != nil {
		return domain.SetNightPauseAnswer{}, domain.NewValidationError(err.Error())
	}

	workspace, err := s.workspaceRepo.GetByID(ctx, req.WorkspaceID)
	if err != nil {
		return domain.SetNightPauseAnswer{}, err
	}
	rules := workspace.Settings.EffectiveSendingRules()

	// The level must be one the workspace has: a flow, a broadcast or a sender domain.
	// An unknown one is a 404, not a write of a setting nothing reads. A deleted flow
	// answers the same not-found as one that never was: it no longer sends, so nobody can
	// write a setting it would never read.
	ref := req.ID
	switch req.Kind {
	case domain.NightPauseKindAutomation:
		if _, err := s.automationRepo.GetByID(ctx, req.WorkspaceID, req.ID); err != nil {
			var gone *domain.AutomationNotFoundError
			if errors.As(err, &gone) {
				return domain.SetNightPauseAnswer{}, &domain.ErrNotFound{Entity: "automation", ID: req.ID}
			}
			return domain.SetNightPauseAnswer{}, fmt.Errorf("failed to get automation: %w", err)
		}
	case domain.NightPauseKindBroadcast:
		if _, err := s.broadcastRepo.GetBroadcast(ctx, req.WorkspaceID, req.ID); err != nil {
			var gone *domain.ErrBroadcastNotFound
			if errors.As(err, &gone) {
				return domain.SetNightPauseAnswer{}, &domain.ErrNotFound{Entity: "broadcast", ID: req.ID}
			}
			return domain.SetNightPauseAnswer{}, fmt.Errorf("failed to get broadcast: %w", err)
		}
	case domain.NightPauseKindSender:
		ref = domain.NormalizeSenderDomain(req.ID)
		if !workspaceHasSenderDomain(workspace, ref) {
			return domain.SetNightPauseAnswer{}, &domain.ErrNotFound{Entity: "sender domain", ID: ref}
		}
	}

	now := s.now()
	switch req.Mode {
	case domain.NightPauseModeFollow:
		if err := s.nightRepo.Delete(ctx, req.WorkspaceID, req.Kind, ref); err != nil {
			s.logger.WithField("workspace_id", req.WorkspaceID).WithField("kind", req.Kind).WithField("ref", ref).
				Error(fmt.Sprintf("failed to delete the night pause setting: %v", err))
			return domain.SetNightPauseAnswer{}, fmt.Errorf("failed to delete the night pause setting: %w", err)
		}
	default:
		row := domain.NightPauseRow{Kind: req.Kind, Ref: ref, Mode: req.Mode, UpdatedAt: now, UpdatedBy: updatedBy}
		if req.Mode == domain.NightPauseModeHours {
			row.From = &req.From
			row.To = &req.To
		}
		if err := s.nightRepo.Upsert(ctx, req.WorkspaceID, row); err != nil {
			s.logger.WithField("workspace_id", req.WorkspaceID).WithField("kind", req.Kind).WithField("ref", ref).
				Error(fmt.Sprintf("failed to write the night pause setting: %v", err))
			return domain.SetNightPauseAnswer{}, fmt.Errorf("failed to write the night pause setting: %w", err)
		}
	}

	// What is in force for the level now, read back the way the worker reads it.
	rows, err := s.nightRepo.List(ctx, req.WorkspaceID)
	if err != nil {
		return domain.SetNightPauseAnswer{}, fmt.Errorf("failed to read the night pause settings: %w", err)
	}
	own := make(map[domain.NightPauseKey]domain.NightPauseRow, len(rows))
	for _, row := range rows {
		own[row.Key()] = row
	}
	var inForce domain.NightPauseState
	switch req.Kind {
	case domain.NightPauseKindSender:
		inForce = domain.NightPauseInForce(now, rules.NightPause, own, "", "", ref)
	case domain.NightPauseKindBroadcast:
		inForce = domain.NightPauseInForce(now, rules.NightPause, own, domain.NightPauseKindBroadcast, ref, "")
	default:
		inForce = domain.NightPauseInForce(now, rules.NightPause, own, domain.NightPauseKindAutomation, ref, "")
	}
	// The setting as it now stands, read back from the rows rather than remembered from the
	// request: "follow" when the write removed the row, the row's mode and hours otherwise.
	setting := domain.NightPauseSetting{Mode: domain.NightPauseModeFollow}
	if row, ok := own[domain.NightPauseKey{Kind: req.Kind, Ref: ref}]; ok {
		setting = row.SettingOf()
	}
	return domain.SetNightPauseAnswer{NightPause: setting, InForce: inForce}, nil
}

// List answers the workspace's own rule with what it holds now, and every level with a
// setting of its own that still sends.
func (s *nightPauseService) List(ctx context.Context, workspaceID string) (domain.NightPauseListAnswer, error) {
	ctx, _, _, err := s.authService.AuthenticateUserForWorkspace(ctx, workspaceID)
	if err != nil {
		return domain.NightPauseListAnswer{}, fmt.Errorf("failed to authenticate user: %w", err)
	}
	workspace, err := s.workspaceRepo.GetByID(ctx, workspaceID)
	if err != nil {
		return domain.NightPauseListAnswer{}, err
	}
	rules := workspace.Settings.EffectiveSendingRules()
	now := s.now()

	answer := domain.NightPauseListAnswer{
		Workspace: domain.NightPauseWorkspaceAnswer{
			Rule:    rules.NightPause,
			InForce: domain.NightPauseInForce(now, rules.NightPause, nil, "", "", ""),
		},
		Items: []domain.NightPauseListItem{},
	}

	rows, err := s.nightRepo.List(ctx, workspaceID)
	if err != nil {
		return domain.NightPauseListAnswer{}, fmt.Errorf("failed to read the night pause settings: %w", err)
	}

	// A finished broadcast (processed, cancelled or failed) sends no more of its own
	// accord, but a processed one can have rows still waiting in the queue — the winner of
	// its test goes to the rest of the audience, and the queue hands rows over for hours.
	// It is listed while it has any row pending, failed with a retry to come, or
	// processing, so the setting is shown where it still holds; one query answers it for
	// every finished broadcast of the rows, never a query per broadcast.
	var finished []domain.NightPauseListItem
	for _, row := range rows {
		switch row.Kind {
		case domain.NightPauseKindAutomation:
			automation, err := s.automationRepo.GetByID(ctx, workspaceID, row.Ref)
			if err != nil {
				var gone *domain.AutomationNotFoundError
				if errors.As(err, &gone) {
					// A deleted flow no longer sends; its setting waits unread until the
					// row is deleted for good, and the list does not carry it.
					continue
				}
				return domain.NightPauseListAnswer{}, fmt.Errorf("failed to get automation: %w", err)
			}
			answer.Items = append(answer.Items, domain.NightPauseListItem{
				Type: row.Kind, ID: row.Ref, Name: automation.Name, NightPause: row.SettingOf(),
			})
		case domain.NightPauseKindBroadcast:
			broadcast, err := s.broadcastRepo.GetBroadcast(ctx, workspaceID, row.Ref)
			if err != nil {
				var gone *domain.ErrBroadcastNotFound
				if errors.As(err, &gone) {
					// A deleted broadcast no longer sends; the list does not carry it.
					continue
				}
				return domain.NightPauseListAnswer{}, fmt.Errorf("failed to get broadcast: %w", err)
			}
			if broadcast.Status.Finished() {
				finished = append(finished, domain.NightPauseListItem{
					Type: row.Kind, ID: row.Ref, Name: broadcast.Name, NightPause: row.SettingOf(),
				})
				continue
			}
			answer.Items = append(answer.Items, domain.NightPauseListItem{
				Type: row.Kind, ID: row.Ref, Name: broadcast.Name, NightPause: row.SettingOf(),
			})
		case domain.NightPauseKindSender:
			answer.Items = append(answer.Items, domain.NightPauseListItem{
				Type: row.Kind, ID: row.Ref, Name: row.Ref, NightPause: row.SettingOf(),
			})
		}
	}
	if len(finished) > 0 {
		refs := make([]domain.CampaignRef, len(finished))
		for i, item := range finished {
			refs[i] = domain.CampaignRef{Kind: item.Type, ID: item.ID}
		}
		waiting, err := s.queueRepo.CampaignsWithQueuedRows(ctx, workspaceID, refs)
		if err != nil {
			return domain.NightPauseListAnswer{}, fmt.Errorf("failed to read the broadcasts waiting in the queue: %w", err)
		}
		for i, item := range finished {
			if waiting[refs[i]] {
				answer.Items = append(answer.Items, item)
			}
		}
	}
	sort.Slice(answer.Items, func(i, j int) bool {
		if answer.Items[i].Type != answer.Items[j].Type {
			return answer.Items[i].Type < answer.Items[j].Type
		}
		return answer.Items[i].Name < answer.Items[j].Name
	})
	return answer, nil
}

// workspaceHasSenderDomain says whether any email integration of the workspace has a sender
// on the domain, the way the Sender domains page reads its list.
func workspaceHasSenderDomain(workspace *domain.Workspace, name string) bool {
	if name == "" {
		return false
	}
	for _, integration := range workspace.GetIntegrationsByType(domain.IntegrationTypeEmail) {
		for _, sender := range integration.EmailProvider.Senders {
			if domain.SenderDomainOfEmail(sender.Email) == name {
				return true
			}
		}
	}
	return false
}

