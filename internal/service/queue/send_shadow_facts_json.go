package queue

import (
	"encoding/json"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
)

// factsJSON is the facts of an example of a difference, for the table: limits, counts and states of the question's own lane, the
// answer of the function, and nothing that names a person. No address and no name: the queue's id of the example is its only
// handle, and the sender domain, the integration and the campaign are ids and domains of ours. The words of an answer's detail
// ("by a person", "block list", "5% stop") name no one either.
func factsJSON(facts domain.SendFacts, q domain.SendQuestion, waits []domain.Wait, extra map[string]interface{}) json.RawMessage {
	block := func(read domain.Read[domain.Block]) map[string]interface{} {
		if !read.OK {
			return map[string]interface{}{"read": false}
		}
		return blockJSON(read.Value)
	}
	doc := map[string]interface{}{
		"now":              facts.Now.UTC().Format(time.RFC3339),
		"integration":      q.Integration,
		"sender_domain":    q.SenderDomain,
		"destination":      string(q.Group),
		"source_type":      string(q.SourceType),
		"source_id":        q.SourceID,
		"unchecked_first":  q.UncheckedFirst,
		"marketing_paused": facts.MarketingPaused,
		"records_read":     facts.Records.OK,
		"night_read":       facts.Night.OK,
		"domains_read":     facts.Domains.OK,
	}
	if integration, ok := facts.Integrations[q.Integration]; ok {
		doc["integration_on"] = integration.Enabled
		doc["breaker"] = blockJSON(integration.Breaker)
	}
	if facts.Records.OK {
		if record, ok := facts.Records.Value.ByDomain[q.SenderDomain]; ok {
			doc["record_state"] = string(record.State)
			doc["warming"] = record.WarmupEnabled
		}
		doc["day_not_judged"] = facts.Records.Value.Unjudged[q.SenderDomain]
	}
	if facts.Domains.OK {
		if known, ok := facts.Domains.Value[q.SenderDomain]; ok {
			doc["day"], doc["window"], doc["unchecked_share"] = block(known.Day), block(known.Window), block(known.Unchecked)
		}
	}
	if lane, ok := facts.Lanes[domain.LaneKey{Integration: q.Integration, Domain: q.SenderDomain, Group: q.Group}]; ok {
		doc["slowdown"], doc["room"], doc["provider_share"] = blockJSON(lane.Slowdown), blockJSON(lane.Room), block(lane.Share)
		doc["pace_per_hour"] = lane.PerHour
	}
	if facts.Night.OK && facts.Night.Value.Asked {
		state := domain.NightPauseInForce(facts.Now, facts.Night.Value.Rule, facts.Night.Value.Rows, domain.CampaignKindOfSource(q.SourceType), q.SourceID, q.SenderDomain)
		doc["night_paused"], doc["night_source"] = state.PausedNow, state.Source
	}
	if waits != nil {
		answer := make([]map[string]interface{}, len(waits))
		for i, wait := range waits {
			item := map[string]interface{}{"code": string(wait.Code), "detail": wait.Detail}
			if wait.Until != nil {
				item["until"] = wait.Until.UTC().Format(time.RFC3339)
			}
			answer[i] = item
		}
		doc["new_answer"] = answer
	}
	for key, value := range extra {
		doc[key] = value
	}
	encoded, err := json.Marshal(doc)
	if err != nil {
		return json.RawMessage(`{"error":"the facts could not be written"}`)
	}
	return encoded
}

func blockJSON(block domain.Block) map[string]interface{} {
	doc := map[string]interface{}{"read": true, "full": block.Full, "day_full": block.DayFull, "free_in_window": block.FreeInWindow}
	if block.Until != nil {
		doc["until"] = block.Until.UTC().Format(time.RFC3339)
	}
	return doc
}
