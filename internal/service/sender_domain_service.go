package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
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
	warmupRepo    domain.SenderWarmupRepository
	logger        logger.Logger
	now           func() time.Time
	// nightPauseRepo answers each domain's own night pause beside the record; nil until
	// SetNightPauseRepo, and then the fields are absent.
	nightPauseRepo domain.NightPauseRepository
}

// SetNightPauseRepo gives the service the night pause settings, which the page reads each
// domain's own setting and what is in force from. Without it the page shows neither.
func (s *SenderDomainService) SetNightPauseRepo(repo domain.NightPauseRepository) {
	s.nightPauseRepo = repo
}

// SetWarmupRepo gives the service the warm-up engine's storage, which the page reads its small
// history and today's bounce rate from. Without it the page shows neither.
func (s *SenderDomainService) SetWarmupRepo(repo domain.SenderWarmupRepository) {
	s.warmupRepo = repo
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
					// The warm-up is off and its settings are the defaults a first write is
					// given, so the page shows what switching it on would do.
					WarmupStartCap:         domain.SenderWarmupDefaultStartCap,
					WarmupSteps:            domain.DefaultWarmupSteps(),
					WarmupBadDayCutPct:     domain.SenderWarmupDefaultBadDayCutPct,
					WarmupMinUsePct:        domain.SenderWarmupDefaultMinUsePct,
					BounceStopEnabled:      nil, // no record: it follows the workspace
					BounceStopThresholdPct: domain.SenderBounceStopDefaultPct,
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
	// The pause first: what an integration allows in a day depends on the hours it leaves open.
	s.describeNightPause(ctx, workspace, views, now)
	s.describe(ctx, workspaceID, workspace, views, now)
	s.describeProviderLimits(ctx, workspaceID, workspace, views, now)
	s.describeUncheckedShare(ctx, workspaceID, views, now)
	return views, nil
}

// describeProviderLimits writes the provider limits of the views whose warm-up is on: per
// destination group, the share of the day it may take (the domain's own, else the
// integration's ratio; the lowest of them when several integrations send from the domain),
// what that is today, and what the group took in the last 24 hours. The sends are read once
// for every such domain, by the reading the worker's restart seeds from; a read that fails
// leaves sent_24h null rather than the page blank.
func (s *SenderDomainService) describeProviderLimits(ctx context.Context, workspaceID string, workspace *domain.Workspace, views []domain.SenderDomainView, now time.Time) {
	throttles := make(map[string]*domain.ThrottleSettings)
	for _, integration := range workspace.GetIntegrationsByType(domain.IntegrationTypeEmail) {
		throttles[integration.ID] = integration.EmailProvider.Throttle
	}
	var warming []string
	for i := range views {
		views[i].ProviderLimits = []domain.SenderProviderLimit{}
		if views[i].HasRecord && views[i].WarmupEnabled {
			warming = append(warming, views[i].Domain)
		}
	}
	if len(warming) == 0 {
		return
	}
	var sends map[string]domain.DomainSends
	if read, err := s.repo.SendTimesSince(ctx, workspaceID, warming, now.Add(-domain.SenderDomainCapWindow)); err != nil {
		s.logger.WithField("workspace_id", workspaceID).WithField("error", err.Error()).Warn("Failed to read the sends per destination group: the page shows no counts of them")
	} else {
		sends = read
	}
	for i := range views {
		view := &views[i]
		if !view.HasRecord || !view.WarmupEnabled {
			continue
		}
		for _, group := range domain.DestinationGroups {
			pct, source, limited := providerSharePct(view, throttles, group)
			if !limited {
				continue
			}
			limit := domain.SenderProviderLimit{
				Group:    group,
				SharePct: math.Round(pct*10000) / 10000,
				Source:   source,
				DayLimit: domain.ShareDayLimit(view.TodaysCap, pct),
			}
			if sends != nil {
				sent := len(sends[view.Domain].ByGroup[group])
				limit.Sent24h = &sent
			}
			view.ProviderLimits = append(view.ProviderLimits, limit)
		}
	}
}

// describeUncheckedShare writes, for every domain, warming or not, its share of first emails to
// people without a good check: the percent and whose it is, what it comes to today, what was
// sent of it in the last 24 hours and how many waiting emails carry the mark. One query for all
// the domains; a read that fails leaves the field absent rather than the page blank.
func (s *SenderDomainService) describeUncheckedShare(ctx context.Context, workspaceID string, views []domain.SenderDomainView, now time.Time) {
	counts, err := s.repo.UncheckedShareCounts(ctx, workspaceID, now.Add(-domain.SenderDomainCapWindow))
	if err != nil {
		s.logger.WithField("workspace_id", workspaceID).WithField("error", err.Error()).Warn("Failed to read the unchecked share counts: the page shows none")
		return
	}
	for i := range views {
		view := &views[i]
		var record *domain.SenderDomain
		if view.HasRecord {
			record = &view.SenderDomain
		}
		pct, source := record.UncheckedShare()
		one := counts[domain.NormalizeSenderDomain(view.Domain)]
		// The day of a domain with a daily limit is its cap of today; the day of one without is
		// what it sent in the last 24 hours.
		day := one.Sent24h
		if view.HasRecord {
			day = view.TodaysCap
		}
		view.UncheckedShare = &domain.SenderUncheckedShare{
			SharePct: pct,
			Source:   source,
			DayLimit: domain.ShareDayLimit(day, float64(pct)),
			Sent24h:  one.Unchecked24h,
			Waiting:  one.Waiting,
		}
	}
}

// providerSharePct is the share of the day, in percent, the group may take of a warming
// domain, and whose it is: the domain's own when its record names the group, else the
// lowest ratio among the integrations it sends from that give the group one. A share of 100
// or none at all is no limit.
func providerSharePct(view *domain.SenderDomainView, throttles map[string]*domain.ThrottleSettings, group domain.DestinationGroup) (float64, string, bool) {
	if own, named := view.ProviderShares[group]; named {
		if own >= 100 {
			return 0, "", false
		}
		return float64(own), domain.ProviderLimitSourceDomain, true
	}
	lowest, found := 0.0, false
	for _, use := range view.Integrations {
		ratio, ok := throttles[use.IntegrationID].GroupRatio(group)
		if ok && (!found || ratio < lowest) {
			lowest, found = ratio, true
		}
	}
	if !found {
		return 0, "", false
	}
	return lowest * 100, domain.ProviderLimitSourceIntegration, true
}

// describeNightPause writes the pause fields of the views: each domain's own setting when it
// has one, and what is in force for it now (its own setting, else the workspace's). One read
// of the settings for the whole page; without the repo the fields are absent, and a read
// that fails leaves them absent rather than the page blank.
func (s *SenderDomainService) describeNightPause(ctx context.Context, workspace *domain.Workspace, views []domain.SenderDomainView, now time.Time) {
	if s.nightPauseRepo == nil {
		return
	}
	rows, err := s.nightPauseRepo.List(ctx, workspace.ID)
	if err != nil {
		s.logger.WithField("workspace_id", workspace.ID).WithField("error", err.Error()).Warn("Failed to read the night pause settings: the page shows none")
		return
	}
	own := make(map[domain.NightPauseKey]domain.NightPauseRow, len(rows))
	for _, row := range rows {
		own[row.Key()] = row
	}
	rule := workspace.Settings.EffectiveSendingRules().NightPause
	for i := range views {
		name := domain.NormalizeSenderDomain(views[i].Domain)
		setting := domain.NightPauseSetting{Mode: domain.NightPauseModeFollow}
		if row, ok := own[domain.NightPauseKey{Kind: domain.NightPauseKindSender, Ref: name}]; ok {
			setting = row.SettingOf()
		}
		views[i].NightPause = &setting
		state := domain.NightPauseInForce(now, rule, own, "", "", name)
		views[i].NightPauseInForce = &state
	}
}

// openWindows is how many of the day's 15-minute windows the domain may send in, by the pause in
// force for it. Without the pause's storage the worker pauses nothing, and the day is whole; when
// the settings could not be read the domain is taken to follow the workspace.
func (s *SenderDomainService) openWindows(view *domain.SenderDomainView, rule domain.NightPauseRule) int {
	if s.nightPauseRepo == nil {
		return domain.SenderWarmupWindowsPerDay
	}
	if view.NightPause == nil || view.NightPause.Mode == domain.NightPauseModeFollow {
		return domain.NightPauseRowOpenWindows(nil, rule)
	}
	return domain.NightPauseRowOpenWindows(&domain.NightPauseRow{Mode: view.NightPause.Mode, From: &view.NightPause.From, To: &view.NightPause.To}, rule)
}

// senderHistoryDays is how many sending days the page's small history holds.
const senderHistoryDays = 14

// describe fills what the page reads beyond the stored record: today's limit and tomorrow's two
// ways, the growth the next day's step adds, today's hard-bounce rate, when a stopped domain
// sends again, the limit that holds the pace and the last 14 days with the limit of each. All
// of it reads the one sending day the workspace's rules name (sending_day_reset_utc). A
// history that cannot be read leaves the days empty, as the counts are: the pace and the
// state are still true.
func (s *SenderDomainService) describe(ctx context.Context, workspaceID string, workspace *domain.Workspace, views []domain.SenderDomainView, now time.Time) {
	schedule := workspace.Settings.EffectiveSendingRules().SendingDay()
	today := schedule.DayStart(now)
	starts := schedule.DayStarts(now, senderHistoryDays)
	var days map[string]map[string]domain.SenderDayCounts
	var entries []domain.SenderDomainLogEntry
	rules := workspace.Settings.EffectiveSendingRules()
	// What the 5% stop leaves out, as the engine does it: the skipped platforms and the
	// integrations that report nothing to us.
	skipped := rules.SkippedIntegrations(workspace)
	var results map[string]domain.SenderIntegrationResults
	if s.warmupRepo != nil {
		read, log, err := s.warmupRepo.History(ctx, workspaceID, starts, schedule.NextDayStart(now))
		if err == nil {
			results, err = s.warmupRepo.IntegrationResults(ctx, workspaceID, now.Add(-domain.SenderResultsLookback), now)
		}
		if err != nil {
			s.logger.WithField("workspace_id", workspaceID).WithField("error", err.Error()).
				Warn("Failed to read the sender domains' history: the page shows none")
		} else {
			days, entries = read, log
		}
	}
	// What arrived of the providers' results: the warm-up judges a domain's days by it.
	var feedback map[string]domain.SenderFeedbackSeen
	if s.warmupRepo != nil {
		seen, err := s.warmupRepo.FeedbackSeen(ctx, workspaceID, now.Add(-domain.SenderResultsLookback), now)
		if err != nil {
			s.logger.WithField("workspace_id", workspaceID).WithField("error", err.Error()).
				Warn("Failed to read what delivery events arrived for the sender domains: the page shows none")
		} else {
			feedback = seen
		}
	}
	logsByDomain := make(map[string][]domain.SenderDomainLogEntry)
	for _, entry := range entries {
		logsByDomain[entry.Domain] = append(logsByDomain[entry.Domain], entry)
	}
	silent := domain.SilentIntegrations(results)
	providers := make(map[string]domain.EmailProvider)
	integrationNames := make(map[string]string)
	for _, integration := range workspace.GetIntegrationsByType(domain.IntegrationTypeEmail) {
		providers[integration.ID] = integration.EmailProvider
		integrationNames[integration.ID] = integration.Name
	}

	for i := range views {
		view := &views[i]
		// A domain with no record follows the workspace (its seed word is null).
		view.BounceStopApplies = rules.BounceStopApplies(&view.SenderDomain)
		// A domain whose own word is null and every integration it sends from sends through a
		// platform the stop leaves out has no mail the stop counts: it does not apply, and the
		// platform is named. A domain whose own word is true is counted with all its mail, so
		// this never touches it.
		if view.BounceStopEnabled == nil {
			view.BounceStopSkippedPlatform = skippedPlatformOf(rules, providers, view)
			if view.BounceStopSkippedPlatform != "" {
				view.BounceStopApplies = false
			}
		}
		view.TodaysCap = view.EffectiveDailyCap()
		view.TomorrowsCapIfClean = domain.WarmupRoundCap(view.TomorrowCapIfClean())
		view.TomorrowsCapIfBad = domain.WarmupRoundCap(view.TomorrowCapIfBad())
		if view.WarmupHeldByHand() {
			grown := domain.WarmupRoundCap(view.TomorrowCapWithoutHold())
			view.TomorrowsCapWithoutHold = &grown
		}
		if view.WarmupEnabled {
			growth := view.SenderDomain.NextGrowthPct()
			view.NextGrowthPct = &growth
		}
		if feedback != nil {
			seen := feedback[view.Domain]
			view.Feedback = &seen
			view.FeedbackMissing = seen.Missing() && view.FeedbackSourceName() == domain.SenderFeedbackDeliveryEvents
		}
		var used []domain.EmailProvider
		for _, use := range view.Integrations {
			if provider, ok := providers[use.IntegrationID]; ok {
				used = append(used, provider)
			}
		}
		view.BindingLimit, view.BindingLimitText, view.PacePerDay = domain.SenderDayPace(&view.SenderDomain, view.HasRecord, used, s.openWindows(view, rules.NightPause))

		counts := days[view.Domain]
		one := counts[domain.DayKey(today)]
		if days != nil {
			// The three numbers of today come from the one reading of the history.
			sent, bounced := one.Sent, one.Bounced
			view.SentToday, view.HardBouncedToday = &sent, &bounced
			// What the stop itself counts today.
			stopSent, stopBounced := one.StopCounts(domain.BounceStopLeavesOut(view.BounceStopEnabled, skipped, silent))
			view.BounceStopToday = &domain.SenderBounceStopToday{
				Sent: stopSent, HardBounced: stopBounced, LeftOut: one.Sent - stopSent, NoResults: []string{},
			}
			// The integrations that send for this domain and report nothing: the stop is blind
			// when there is no other one.
			heard := false
			for _, use := range view.Integrations {
				switch {
				case silent[use.IntegrationID]:
					view.BounceStopToday.NoResults = append(view.BounceStopToday.NoResults, integrationNames[use.IntegrationID])
				case results[use.IntegrationID].Sent > 0:
					heard = true
				}
			}
			view.BounceStopBlind = view.BounceStopApplies && !heard && len(view.BounceStopToday.NoResults) > 0
		}
		if view.BounceStopToday != nil && view.BounceStopToday.Sent > 0 {
			rate := math.Round(domain.BounceStopRate(view.BounceStopToday.Sent, view.BounceStopToday.HardBounced)*1000) / 10
			view.BounceStopToday.RatePct = &rate
			// The rate the page shows as today's is the stop's own.
			view.HardBounceRateToday = &rate
		}
		view.History = senderHistory(starts, &view.SenderDomain, counts, logsByDomain[view.Domain])
		// When a stopped domain sends again: the next reset, for the stop the current day made
		// (state_since is the stop's own moment, so a held_gate an API key wrote by other means
		// has none). Null for a stop whose day has ended while its judging has not succeeded
		// yet — the moment is in the past and would be a lie — and for every other hold.
		if view.State == domain.SenderDomainStateHeldGate && view.BounceStopAt != nil &&
			view.StateSince != nil && view.StateSince.Equal(*view.BounceStopAt) &&
			!view.BounceStopAt.Before(today) {
			resumes := schedule.NextDayStart(now)
			view.StateResumesAt = &resumes
		}
	}
}

// senderHistory is the last 14 sending days of one domain, newest first. What happened on a day
// is what the log says of it: its stop, its resume when the day turned, and the judgement made on the
// morning after, which is the day's verdict. The limit of a day is the one the judgement of that
// day's reset left in force (the log's cap_after); a day no judgement covers — before the
// warm-up began, or a day the log lost — carries the limit that stood last, and a day before
// the oldest judgement the history can read shows none.
func senderHistory(starts []time.Time, record *domain.SenderDomain, counts map[string]domain.SenderDayCounts, entries []domain.SenderDomainLogEntry) []domain.SenderHistoryDay {
	type key struct{ day, kind string }
	byKey := make(map[key]domain.SenderDomainLogEntry, len(entries))
	for _, entry := range entries {
		byKey[key{domain.DayKey(entry.Day), entry.Kind}] = entry
	}
	// Walk oldest first, so each day's limit is known before the row that carries it is
	// written; the rows are collected newest first below.
	known := !record.WarmupEnabled
	var limit int
	if known {
		limit = record.DailyCap
	}
	rows := make([]domain.SenderHistoryDay, 0, senderHistoryDays)
	for i := range starts {
		name := domain.DayKey(starts[i])
		one := counts[name]
		row := domain.SenderHistoryDay{Date: name, Sent: one.Sent}
		if entry, ok := byKey[key{name, domain.SenderLogKindJudgement}]; ok {
			limit = domain.WarmupRoundCap(entry.CapAfter)
			known = true
		}
		if known {
			row.Limit = limit
		}
		if one.Sent > 0 {
			row.BouncedPct = math.Round(domain.BounceStopRate(one.Sent, one.Bounced)*1000) / 10
		}
		var happened []string
		if entry, ok := byKey[key{name, domain.SenderLogKindResume}]; ok {
			happened = append(happened, entry.Detail)
		}
		if entry, ok := byKey[key{name, domain.SenderLogKindStop}]; ok {
			happened = append(happened, "stopped for the day: "+entry.Detail)
			row.Stopped = true
		}
		nextDay := ""
		if i+1 < len(starts) {
			nextDay = domain.DayKey(starts[i+1])
		}
		if entry, ok := byKey[key{nextDay, domain.SenderLogKindJudgement}]; ok {
			switch entry.Outcome {
			case domain.SenderWarmupOutcomeGrew:
				happened = append(happened, fmt.Sprintf("grew to day %d", entry.DayAfter))
				row.Outcome = entry.Outcome
			case domain.SenderWarmupOutcomeHeld:
				happened = append(happened, fmt.Sprintf("held at day %d", entry.DayAfter))
				row.Outcome = entry.Outcome
			case domain.SenderWarmupOutcomeSteppedBack:
				happened = append(happened, fmt.Sprintf("stepped back to day %d", entry.DayAfter))
				row.Outcome = entry.Outcome
			}
		}
		row.Happened = strings.Join(happened, "; ")
		rows = append(rows, row)
	}
	history := make([]domain.SenderHistoryDay, 0, senderHistoryDays)
	for i := len(rows) - 1; i >= 0; i-- {
		history = append(history, rows[i])
	}
	return history
}

func viewOf(views []domain.SenderDomainView, domainName string) *domain.SenderDomainView {
	for i := range views {
		if views[i].Domain == domainName {
			return &views[i]
		}
	}
	return nil
}

// skippedPlatformOf answers the platform that leaves a domain's mail out of the 5% stop, when
// every email integration the domain sends from sends through one the rules skip: the stop then
// has no mail of this domain to count. "" for every other domain — one with no integration, one
// with an integration that names no platform, one that sends from a platform the stop counts.
func skippedPlatformOf(rules domain.SendingRules, providers map[string]domain.EmailProvider, view *domain.SenderDomainView) string {
	skipped := ""
	any := false
	for _, use := range view.Integrations {
		provider, ok := providers[use.IntegrationID]
		if !ok || provider.Platform == nil || *provider.Platform == "" {
			return ""
		}
		if !rules.SkipsPlatform(*provider.Platform) {
			return ""
		}
		if skipped == "" {
			skipped = *provider.Platform
		}
		any = true
	}
	if !any {
		return ""
	}
	return skipped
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
	// Where the 5% stop applies is the workspace's choice, and a switch-off of it for a domain it
	// applied to needs a reason: the repository judges that on the record under the row's lock.
	req.BounceStopScopeAll = workspace.Settings.EffectiveSendingRules().StopsAllDomains()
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

	// A request that switched the warm-up on says from which day and limit it starts.
	if after != nil {
		after.WarmupStarts = after.WarmupStartedBy(before)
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
	s.audit(ctx, before, after, req.State, req.StateReason, req.BounceStopReason, releaseMeta)
	return after, release, nil
}

// audit names what the request changed: the domain, and the record before and after. A hold or
// a release carries the reason its writer gave as the row's metadata too: the record keeps a
// hold's reason while the hold stands, and drops it with the release, so the release's own
// reason is only in the audit row. A release also carries the numbers of the cancelling it
// did first, so the log answers what a release let go and what it stopped.
func (s *SenderDomainService) audit(ctx context.Context, before, after *domain.SenderDomain, state, reason, stopReason *string, release *domain.SenderDomainReleaseCounts) {
	record := domain.AuditFromContext(ctx)
	if record == nil {
		return
	}
	record.SetTarget(domain.AuditTargetSenderDomain, after.Domain, "")
	record.SetChanges(domain.AuditDiff(senderDomainAuditMap(before), senderDomainAuditMap(after)))
	if state != nil && reason != nil && strings.TrimSpace(*reason) != "" {
		record.AddMetadata("state_change_reason", strings.TrimSpace(*reason))
	}
	if stopReason != nil && strings.TrimSpace(*stopReason) != "" {
		// Why the 5% stop was switched off (or on): in the row's metadata as well as on the record.
		record.AddMetadata("bounce_stop_reason", strings.TrimSpace(*stopReason))
	}
	if release != nil {
		record.AddMetadata("release", release)
	}
}

// stepsText is the record's growth scale as one word the audit diff can read.
func stepsText(record *domain.SenderDomain) string {
	encoded, err := json.Marshal(record.WarmupSteps)
	if err != nil {
		return ""
	}
	return string(encoded)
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
		"record":                    true,
		"daily_cap":                 record.DailyCap,
		"warmup_day":                record.WarmupDay,
		"warmup_status":             record.WarmupStatus,
		"warmup_gates_enabled":      record.WarmupGatesEnabled,
		"warmup_hold":               record.WarmupHold,
		"warmup_start_date":         record.WarmupStartDate,
		"last_reason":               record.LastReason,
		"blocklist_status":          record.BlocklistStatus,
		"blocklist_since":           record.BlocklistSince,
		"blocklist_checked_at":      record.BlocklistCheckedAt,
		"vendor_info":               vendorInfo,
		"state":                     record.State,
		"state_reason":              record.StateReason,
		"state_since":               record.StateSince,
		"state_by":                  record.StateBy,
		"warmup_enabled":            record.WarmupEnabled,
		"warmup_start_cap":          record.WarmupStartCap,
		"warmup_steps":              stepsText(record),
		"warmup_bad_day_cut_pct":    record.WarmupBadDayCutPct,
		"warmup_min_use_pct":        record.WarmupMinUsePct,
		"warmup_cap":                record.WarmupCap,
		"feedback_source":           record.FeedbackSource,
		"provider_shares":           record.ProviderShares,
		"unchecked_share_pct":       record.UncheckedSharePct,
		"bounce_stop_enabled":       record.BounceStopEnabled,
		"bounce_stop_reason":        record.BounceStopReason,
		"bounce_stop_changed_by":    record.BounceStopChangedBy,
		"bounce_stop_changed_at":    record.BounceStopChangedAt,
		"bounce_stop_threshold_pct": record.BounceStopThresholdPct,
		"updated_by":                record.UpdatedBy,
	}
}
