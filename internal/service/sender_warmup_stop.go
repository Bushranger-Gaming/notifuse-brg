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
func (e *SenderWarmupEngine) stopCheck(ctx context.Context, workspaceID string, records []domain.SenderDomain, day sendingDay, now time.Time) error {
	var candidates []domain.SenderDomain
	for _, record := range records {
		if record.BounceStopEnabled {
			candidates = append(candidates, record)
		}
	}
	if len(candidates) == 0 {
		return nil
	}
	counts, err := e.warmup.DayCounts(ctx, workspaceID, day.start, day.end)
	if err != nil {
		return err
	}
	for _, record := range candidates {
		name := domain.NormalizeSenderDomain(record.Domain)
		sent := counts[name]
		ratePct := percentOf(domain.BounceStopRate(sent.Sent, sent.Bounced))

		if record.State == domain.SenderDomainStateActive &&
			domain.BounceStopReached(sent.Sent, sent.Bounced, record.BounceStopThresholdPct) {
			reason := domain.BounceStopReason(sent.Sent, sent.Bounced)
			entry := domain.SenderDomainLogEntry{
				Domain: name, Day: day.start, Kind: domain.SenderLogKindStop, Outcome: "stopped", Detail: reason,
			}
			stopped, err := e.warmup.ApplyStop(ctx, workspaceID, entry, reason, ratePct, now)
			if err != nil {
				return err
			}
			if stopped {
				e.emit(workspaceID, SenderWarmupEventStopped, name, "Sender domain stopped for today", map[string]interface{}{
					"reason": reason, "hard_bounce_rate_pct": ratePct, "sent_today": sent.Sent,
					"threshold_pct": record.BounceStopThresholdPct,
				})
			}
			continue
		}
		if sent.Sent > 0 && (record.BounceStopTodayRate == nil || *record.BounceStopTodayRate != ratePct) {
			if err := e.warmup.RecordStopRate(ctx, workspaceID, name, ratePct); err != nil {
				return err
			}
		}
	}
	return nil
}
