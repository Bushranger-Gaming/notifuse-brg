package service

import (
	"context"
	"math"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
)

// percentOf is a rate as a percentage with two decimals, as the record keeps it.
func percentOf(rate float64) float64 { return math.Round(rate*10000) / 100 }

// stopCheck holds every active domain whose hard bounces of today have reached its threshold, and
// records the rate of the day on the others. Today's sends are counted by the day they were SENT,
// whenever their bounce arrives: a bounce that arrives after the reset is its send day's, and never
// stops the new day: an email sent at 23:59:59Z that bounces at 00:00:05Z is the old day's. Only a domain that is active is stopped: a person's hold, a blocklist's and an
// earlier stop are left as they are.
//
// Which domains it watches is the workspace's choice (the sending rule bounce_stop_scope):
// "listed" only the records whose own bounce_stop_enabled is on, "all" (the default) every sender
// domain of the workspace's email integrations, also one without a record (its record is made when
// its stop first fires).
//
// What it counts is not the day's whole mail. Left out are the messages of an integration that
// reports nothing to us (domain.SilentIntegrations): a message nobody reports on is no good one, and
// counting it would make the rate look better than it is. An integration joins by itself with its
// first result. Left out too are the integrations of the platforms the workspace names in
// bounce_stop_skip_platforms (none by default), unless the domain's own bounce_stop_enabled is true.
// The warm-up's judgement, the half-used rule and the limits never come here: they read all mail.
func (e *SenderWarmupEngine) stopCheck(ctx context.Context, workspaceID string, workspace *domain.Workspace, records []domain.SenderDomain, day sendingDay, now time.Time) error {
	rules := workspace.Settings.EffectiveSendingRules()
	stopAll := rules.StopsAllDomains()
	var candidates []domain.SenderDomain
	known := make(map[string]bool, len(records))
	for i := range records {
		record := records[i]
		known[domain.NormalizeSenderDomain(record.Domain)] = true
		if rules.BounceStopApplies(&record) {
			candidates = append(candidates, record)
		}
	}
	if stopAll {
		for _, integration := range workspace.GetIntegrationsByType(domain.IntegrationTypeEmail) {
			for _, sender := range integration.EmailProvider.Senders {
				name := domain.SenderDomainOfEmail(sender.Email)
				if name == "" || known[name] {
					continue
				}
				known[name] = true
				// No record: the defaults a record would be given, the stop's own threshold among them.
				candidates = append(candidates, domain.SenderDomain{
					Domain: name, State: domain.SenderDomainStateActive,
					BounceStopThresholdPct: domain.SenderBounceStopDefaultPct,
				})
			}
		}
	}
	if len(candidates) == 0 {
		return nil
	}
	counts, err := e.warmup.DayCounts(ctx, workspaceID, day.start, day.end)
	if err != nil {
		return err
	}
	results, err := e.warmup.IntegrationResults(ctx, workspaceID, now.Add(-domain.SenderResultsLookback), now)
	if err != nil {
		return err
	}
	skipped, silent := rules.SkippedIntegrations(workspace), domain.SilentIntegrations(results)
	for _, record := range candidates {
		name := domain.NormalizeSenderDomain(record.Domain)
		sent, bounced := counts[name].StopCounts(domain.BounceStopLeavesOut(record.BounceStopEnabled, skipped, silent))
		ratePct := percentOf(domain.BounceStopRate(sent, bounced))

		if record.State == domain.SenderDomainStateActive &&
			domain.BounceStopReached(sent, bounced, record.BounceStopThresholdPct) {
			reason := domain.BounceStopReason(sent, bounced)
			entry := domain.SenderDomainLogEntry{
				Domain: name, Day: day.start, Kind: domain.SenderLogKindStop, Outcome: "stopped", Detail: reason,
			}
			stopped, err := e.warmup.ApplyStop(ctx, workspaceID, entry, reason, ratePct, now, stopAll)
			if err != nil {
				return err
			}
			if stopped {
				e.emit(workspaceID, SenderWarmupEventStopped, name, "Sender domain stopped for today", map[string]interface{}{
					"reason": reason, "hard_bounce_rate_pct": ratePct, "sent_today": sent,
					"threshold_pct": record.BounceStopThresholdPct,
				})
			}
			continue
		}
		if sent > 0 && (record.BounceStopTodayRate == nil || *record.BounceStopTodayRate != ratePct) {
			if err := e.warmup.RecordStopRate(ctx, workspaceID, name, ratePct); err != nil {
				return err
			}
		}
	}
	return nil
}
