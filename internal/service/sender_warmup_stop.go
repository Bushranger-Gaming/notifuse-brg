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
// whenever their bounce arrives: a bounce that arrives after midnight is its send day's, and never
// stops the new day. Only a domain that is active is stopped: a person's hold, a blocklist's and an
// earlier stop are left as they are.
func (e *SenderWarmupEngine) stopCheck(ctx context.Context, workspaceID string, records []domain.SenderDomain, today, now time.Time) error {
	var candidates []domain.SenderDomain
	for _, record := range records {
		if record.BounceStopEnabled {
			candidates = append(candidates, record)
		}
	}
	if len(candidates) == 0 {
		return nil
	}
	counts, err := e.warmup.DayCounts(ctx, workspaceID, today, today.AddDate(0, 0, 1))
	if err != nil {
		return err
	}
	for _, record := range candidates {
		name := domain.NormalizeSenderDomain(record.Domain)
		day := counts[name]
		ratePct := percentOf(domain.BounceStopRate(day.Sent, day.Bounced))

		if record.State == domain.SenderDomainStateActive &&
			domain.BounceStopReached(day.Sent, day.Bounced, record.BounceStopThresholdPct) {
			reason := domain.BounceStopReason(day.Sent, day.Bounced)
			entry := domain.SenderDomainLogEntry{
				Domain: name, Day: today, Kind: domain.SenderLogKindStop, Outcome: "stopped", Detail: reason,
			}
			stopped, err := e.warmup.ApplyStop(ctx, workspaceID, entry, reason, ratePct, now)
			if err != nil {
				return err
			}
			if stopped {
				e.emit(workspaceID, SenderWarmupEventStopped, name, "Sender domain stopped for today", map[string]interface{}{
					"reason": reason, "hard_bounce_rate_pct": ratePct, "sent_today": day.Sent,
					"threshold_pct": record.BounceStopThresholdPct,
				})
			}
			continue
		}
		if day.Sent > 0 && (record.BounceStopTodayRate == nil || *record.BounceStopTodayRate != ratePct) {
			if err := e.warmup.RecordStopRate(ctx, workspaceID, name, ratePct); err != nil {
				return err
			}
		}
	}
	return nil
}
