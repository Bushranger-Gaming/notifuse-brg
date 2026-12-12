package service

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/pkg/logger"
)

// SenderDomainService is the sender domains API: the page the console reads, and the one
// audited route the warm-up controller and the domain checkers write their decisions
// through. The console edits the cap and the warm-up fields; the blocklist verdicts and
// the vendor's own view of a domain are written by API keys only.
type SenderDomainService struct {
	authService   domain.AuthService
	workspaceRepo domain.WorkspaceRepository
	repo          domain.SenderDomainRepository
	logger        logger.Logger
	now           func() time.Time
}

// NewSenderDomainService creates a SenderDomainService.
func NewSenderDomainService(
	authService domain.AuthService,
	workspaceRepo domain.WorkspaceRepository,
	repo domain.SenderDomainRepository,
	logger logger.Logger,
) *SenderDomainService {
	return &SenderDomainService{
		authService:   authService,
		workspaceRepo: workspaceRepo,
		repo:          repo,
		logger:        logger,
		now:           time.Now,
	}
}

// senderDomainPermission is what a writer needs: write access to broadcasts, the same
// grant the slowdown API asks for. The cap changes the pace of the sends of broadcasts
// and automations alike, and the controllers that write through this route are API keys,
// not workspace owners.
const (
	senderDomainResource   = domain.PermissionResourceBroadcasts
	senderDomainPermission = domain.PermissionTypeWrite
)

// List answers every sending domain of the workspace's email integrations, with the
// stored record where there is one and the seed values where there is not, the
// integrations and the sender pools that send from the domain, and its last 24 hours.
// Read access to the workspace is what it takes, as for the sending rules: a member who can
// read the workspace's settings, or an API key with that access, which is how the warm-up
// controller reads the records it acts on. Write access counts as read access, because the
// console shows Settings to a member who holds only that.
func (s *SenderDomainService) List(ctx context.Context, workspaceID string) ([]domain.SenderDomainView, error) {
	ctx, _, userWorkspace, err := s.authService.AuthenticateUserForWorkspace(ctx, workspaceID)
	if err != nil {
		return nil, fmt.Errorf("failed to authenticate user: %w", err)
	}
	if !userWorkspace.HasPermission(domain.PermissionResourceWorkspace, domain.PermissionTypeRead) &&
		!userWorkspace.HasPermission(domain.PermissionResourceWorkspace, domain.PermissionTypeWrite) {
		return nil, domain.NewPermissionError(
			domain.PermissionResourceWorkspace,
			domain.PermissionTypeRead,
			"Insufficient permissions: read access to workspace required",
		)
	}

	workspace, err := s.workspaceRepo.GetByID(ctx, workspaceID)
	if err != nil {
		return nil, err
	}
	records, err := s.repo.List(ctx, workspaceID)
	if err != nil {
		s.logger.WithField("workspace_id", workspaceID).WithField("error", err.Error()).Error("Failed to list sender domains")
		return nil, err
	}
	byDomain := make(map[string]domain.SenderDomain, len(records))
	for _, record := range records {
		byDomain[record.Domain] = record
	}

	// The day behind now, read once for every domain. A read that fails leaves the counts
	// empty rather than the page blank: the pace and the warm-up state are still true.
	now := s.now()
	stats := make(map[string]domain.SenderDomainStats)
	if read, err := s.repo.StatsSince(ctx, workspaceID, now.Add(-domain.SenderDomainCapWindow)); err != nil {
		s.logger.WithField("workspace_id", workspaceID).WithField("error", err.Error()).Warn("Failed to read the sender domain stats: the page shows no counts")
	} else {
		stats = read
	}

	// The sender pools of the broadcasts and automations, by the domain of the senders in
	// them. A read that fails leaves the column empty, like the counts: the pace and the
	// warm-up state are still true.
	poolsByDomain := make(map[string][]domain.SenderDomainPool)
	senderDomainByID := make(map[string]string)
	for _, integration := range workspace.GetIntegrationsByType(domain.IntegrationTypeEmail) {
		for _, sender := range integration.EmailProvider.Senders {
			if name := domain.SenderDomainOfEmail(sender.Email); name != "" {
				senderDomainByID[sender.ID] = name
			}
		}
	}
	if users, err := s.repo.PoolUsers(ctx, workspaceID); err != nil {
		s.logger.WithField("workspace_id", workspaceID).WithField("error", err.Error()).Warn("Failed to read the sender pools: the page shows none")
	} else {
		for _, user := range users {
			named := make(map[string]struct{})
			for _, senderID := range user.SenderIDs {
				name, ok := senderDomainByID[senderID]
				if !ok {
					continue
				}
				if _, done := named[name]; done {
					continue
				}
				named[name] = struct{}{}
				poolsByDomain[name] = append(poolsByDomain[name], domain.SenderDomainPool{Kind: user.Kind, ID: user.ID, Name: user.Name})
			}
		}
	}

	// Every domain the integrations send from, in the order they are first met, whether or
	// not it has a record: the page shows what a domain without one would be seeded with,
	// and marks that no record holds it yet.
	at := make(map[string]int)
	var views []domain.SenderDomainView
	for _, integration := range workspace.GetIntegrationsByType(domain.IntegrationTypeEmail) {
		for _, sender := range integration.EmailProvider.Senders {
			name := domain.SenderDomainOfEmail(sender.Email)
			if name == "" {
				continue
			}
			if index, ok := at[name]; ok {
				if use := views[index].UseOf(integration.ID); use != nil {
					use.SenderAddresses = append(use.SenderAddresses, sender.Email)
				} else {
					views[index].Integrations = append(views[index].Integrations, domain.SenderDomainUse{
						IntegrationID:   integration.ID,
						IntegrationName: integration.Name,
						SenderAddresses: []string{sender.Email},
					})
				}
				continue
			}
			view := domain.SenderDomainView{
				SenderDomain: domain.SenderDomain{
					Domain:   name,
					DailyCap: domain.SenderDomainSeedDailyCap,
					// No record means no state was ever written: active, like the
					// column's default and every record of a pre-state era.
					State: domain.SenderDomainStateActive,
				},
				Integrations: []domain.SenderDomainUse{{
					IntegrationID:   integration.ID,
					IntegrationName: integration.Name,
					SenderAddresses: []string{sender.Email},
				}},
				Pools:   poolsByDomain[name],
				Last24h: stats[name],
			}
			if view.Pools == nil {
				view.Pools = []domain.SenderDomainPool{}
			}
			if record, ok := byDomain[name]; ok {
				view.SenderDomain = record
				view.HasRecord = true
			}
			at[name] = len(views)
			views = append(views, view)
		}
	}

	// Records of domains no integration sends from any more stay listed: a cap that still
	// counts (a queued row, a domain about to come back) must stay visible.
	for _, record := range records {
		if _, ok := at[record.Domain]; ok {
			continue
		}
		pools := poolsByDomain[record.Domain]
		if pools == nil {
			pools = []domain.SenderDomainPool{}
		}
		views = append(views, domain.SenderDomainView{
			SenderDomain: record,
			HasRecord:    true,
			Integrations: []domain.SenderDomainUse{},
			Pools:        pools,
			Last24h:      stats[record.Domain],
		})
	}
	return views, nil
}

func viewOf(views []domain.SenderDomainView, domainName string) *domain.SenderDomainView {
	for i := range views {
		if views[i].Domain == domainName {
			return &views[i]
		}
	}
	return nil
}

// Update writes the fields the request names of one domain's record and answers the record
// now in force, and what a release of held mail did before it let anything go. An absent
// field is kept; a domain with no record starts from the seed cap, so the first edit of a
// domain never changes its pace by accident. The blocklist fields and vendor_info are
// refused to every caller but an API key. A write that releases held mail cancels, inside
// the same transaction, the queued emails the workspace's cancel_on_release rule blocks and
// answers the numbers under release; a preview request (req.Preview) answers the same
// numbers and writes nothing — not even an audit row.
func (s *SenderDomainService) Update(ctx context.Context, req domain.UpdateSenderDomainRequest) (*domain.SenderDomain, domain.SenderDomainReleaseCounts, error) {
	ctx, user, userWorkspace, err := s.authService.AuthenticateUserForWorkspace(ctx, req.WorkspaceID)
	if err != nil {
		return nil, domain.SenderDomainReleaseCounts{}, fmt.Errorf("failed to authenticate user: %w", err)
	}
	if !userWorkspace.HasPermission(senderDomainResource, senderDomainPermission) {
		return nil, domain.SenderDomainReleaseCounts{}, domain.NewPermissionError(
			senderDomainResource,
			senderDomainPermission,
			"Insufficient permissions: write access to broadcasts required",
		)
	}
	if err := req.Validate(); err != nil {
		return nil, domain.SenderDomainReleaseCounts{}, domain.NewValidationError(err.Error())
	}
	byAPIKey := ctx.Value(domain.UserTypeKey) == string(domain.UserTypeAPIKey)
	if req.WritableOnlyByAPIKey() && !byAPIKey {
		return nil, domain.SenderDomainReleaseCounts{}, domain.NewPermissionError(
			senderDomainResource,
			senderDomainPermission,
			"The blocklist verdicts and vendor info of a sender domain are written by the domain check and the sync, not from the console, and the gate and blocklist hold states are written by the controllers",
		)
	}

	// The rule a release cancels under is the workspace's own, and the defaults' where its
	// owners never saved one: read before the write, because the cancelling itself runs
	// inside the write's transaction, under the domain's lock.
	workspace, err := s.workspaceRepo.GetByID(ctx, req.WorkspaceID)
	if err != nil {
		return nil, domain.SenderDomainReleaseCounts{}, err
	}
	rules := workspace.Settings.EffectiveSendingRules().CancelOnRelease

	// The write itself is one transaction under the row's lock (Patch): the fields the request
	// names are written on top of whatever is committed at that moment, so that a writer of
	// other fields (the warm-up controller, the domain check, another person) is never undone,
	// and the record before and after that the audit logs are the ones the transaction saw.
	req.Domain = domain.NormalizeSenderDomain(req.Domain)
	// Whether the caller is a controller's API key is the service's word, never the body's: the
	// repository judges who may write the state on the record it holds under the lock.
	req.ByAPIKey = byAPIKey
	before, after, release, err := s.repo.Patch(ctx, req.WorkspaceID, &req, rules, s.now(), user.ID)
	if err != nil {
		// A refusal the caller can read (a validation, a permission) is not a fault of the server.
		var validation domain.ValidationError
		var permission *domain.PermissionError
		if !errors.As(err, &validation) && !errors.As(err, &permission) {
			s.logger.WithField("workspace_id", req.WorkspaceID).WithField("domain", req.Domain).
				WithField("error", err.Error()).Error("Failed to write the sender domain")
		}
		return nil, domain.SenderDomainReleaseCounts{}, err
	}

	if req.Preview {
		// A preview changes nothing, and an audit row is a change the log keeps: there is
		// nothing to record but the asking.
		return after, release, nil
	}
	var releaseMeta *domain.SenderDomainReleaseCounts
	if domain.ReleasesHeldMail(before, after) {
		releaseMeta = &release
		// What the release did, in numbers only — never an address — in the log as in the
		// answer and the audit row.
		s.logger.WithFields(map[string]interface{}{
			"workspace_id":            req.WorkspaceID,
			"domain":                  req.Domain,
			"released_waiting":        release.ReleasedWaiting,
			"cancelled":               release.Cancelled,
			"cancelled_self_excluded": release.CancelledSelfExcluded,
			"cancelled_disabled":      release.CancelledDisabled,
			"already_going_out":       release.AlreadyGoingOut,
		}).Info("Released a held sender domain: cancelled the queued emails of blocked contacts first")
	}
	s.audit(ctx, before, after, req.State, req.StateReason, releaseMeta)
	return after, release, nil
}

// audit names what the request changed: the domain, and the record before and after. A hold or
// a release carries the reason its writer gave as the row's metadata too: the record keeps a
// hold's reason while the hold stands, and drops it with the release, so the release's own
// reason is only in the audit row. A release also carries the numbers of the cancelling it
// did first, so the log answers what a release let go and what it stopped.
func (s *SenderDomainService) audit(ctx context.Context, before, after *domain.SenderDomain, state, reason *string, release *domain.SenderDomainReleaseCounts) {
	record := domain.AuditFromContext(ctx)
	if record == nil {
		return
	}
	record.SetTarget(domain.AuditTargetSenderDomain, after.Domain, "")
	record.SetChanges(domain.AuditDiff(senderDomainAuditMap(before), senderDomainAuditMap(after)))
	if state != nil && reason != nil && strings.TrimSpace(*reason) != "" {
		record.AddMetadata("state_change_reason", strings.TrimSpace(*reason))
	}
	if release != nil {
		record.AddMetadata("release", release)
	}
}

// senderDomainAuditMap is the record as the audit log reads it: every field, so an old and
// a new map diff into exactly what changed.
func senderDomainAuditMap(record *domain.SenderDomain) map[string]interface{} {
	if record == nil {
		return map[string]interface{}{"record": false}
	}
	vendorInfo := ""
	if len(record.VendorInfo) > 0 {
		vendorInfo = string(record.VendorInfo)
	}
	return map[string]interface{}{
		"record":               true,
		"daily_cap":            record.DailyCap,
		"warmup_day":           record.WarmupDay,
		"warmup_status":        record.WarmupStatus,
		"warmup_gates_enabled": record.WarmupGatesEnabled,
		"warmup_hold":          record.WarmupHold,
		"warmup_start_date":    record.WarmupStartDate,
		"last_reason":          record.LastReason,
		"blocklist_status":     record.BlocklistStatus,
		"blocklist_since":      record.BlocklistSince,
		"blocklist_checked_at": record.BlocklistCheckedAt,
		"vendor_info":          vendorInfo,
		"state":                record.State,
		"state_reason":         record.StateReason,
		"state_since":          record.StateSince,
		"state_by":             record.StateBy,
		"updated_by":           record.UpdatedBy,
	}
}
