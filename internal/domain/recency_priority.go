package domain

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

// The size limits of a recency priority setting.
const (
	// RecencyPriorityMaxFields is the most contact fields one setting may read.
	RecencyPriorityMaxFields = 10

	// RecencyPriorityMaxTiers is the most day tiers one setting may define.
	RecencyPriorityMaxTiers = 3
)

// RecencyPriority is the optional setting of an email step that sends its emails to
// recently active contacts first. The latest timestamp among Fields says how fresh a
// contact is, TiersDays cuts that into bands, and each band queues one priority step
// behind the previous one (a larger number, so a later send). A contact with no valid
// timestamp on any field lands in the last band, behind every dated one.
type RecencyPriority struct {
	// Fields names contact fields a recency is read from: a custom datetime column
	// (custom_datetime_1..15), or custom_json_N.key for a top-level key of a custom
	// JSON field holding an RFC 3339 timestamp (or a plain YYYY-MM-DD date).
	Fields []string `json:"fields"`
	// TiersDays is the ascending day count of each band, freshest first.
	TiersDays []int `json:"tiers_days"`
}

// Validate checks the setting as the console writes it and as the executor reads it.
func (r RecencyPriority) Validate() error {
	if len(r.Fields) == 0 {
		return fmt.Errorf("recency_priority: at least one field is required")
	}
	if len(r.Fields) > RecencyPriorityMaxFields {
		return fmt.Errorf("recency_priority: at most %d fields, got %d", RecencyPriorityMaxFields, len(r.Fields))
	}
	for _, field := range r.Fields {
		if !IsValidRecencyField(field) {
			return fmt.Errorf("recency_priority: invalid field %q (want custom_datetime_1..%d or custom_json_1..%d.key)",
				field, CustomDatetimeSlotCount, CustomJSONSlotCount)
		}
	}
	if len(r.TiersDays) == 0 {
		return fmt.Errorf("recency_priority: at least one tier is required")
	}
	if len(r.TiersDays) > RecencyPriorityMaxTiers {
		return fmt.Errorf("recency_priority: at most %d tiers, got %d", RecencyPriorityMaxTiers, len(r.TiersDays))
	}
	for i, days := range r.TiersDays {
		if days <= 0 {
			return fmt.Errorf("recency_priority: tiers_days must be positive, got %d", days)
		}
		if i > 0 && days <= r.TiersDays[i-1] {
			return fmt.Errorf("recency_priority: tiers_days must be ascending, got %d after %d", days, r.TiersDays[i-1])
		}
	}
	return nil
}

// IsValidRecencyField reports whether field names a contact field a recency can be
// read from: a custom datetime column, or a top-level key of a custom JSON field.
func IsValidRecencyField(field string) bool {
	if customColumnSlot(field, "custom_datetime", CustomDatetimeSlotCount) > 0 {
		return true
	}
	column, key, found := strings.Cut(field, ".")
	if !found || key == "" || strings.Contains(key, ".") {
		return false
	}
	return customColumnSlot(column, "custom_json", CustomJSONSlotCount) > 0
}

// customColumnSlot returns the slot a custom column name spells within prefix's
// family, or 0 when it names none of its columns.
func customColumnSlot(column, prefix string, count int) int {
	if !strings.HasPrefix(column, prefix+"_") {
		return 0
	}
	slot, err := strconv.Atoi(strings.TrimPrefix(column, prefix+"_"))
	if err != nil || slot < 1 || slot > count {
		return 0
	}
	return slot
}

// LatestTimestamp returns the latest valid timestamp among the setting's fields on
// the contact. A field that is unset, or holds a value that is no timestamp (RFC 3339
// or a plain date), is ignored; false says no field said anything.
func (r RecencyPriority) LatestTimestamp(contact *Contact) (time.Time, bool) {
	if contact == nil {
		return time.Time{}, false
	}
	var latest time.Time
	found := false
	for _, field := range r.Fields {
		ts, ok := recencyFieldTimestamp(contact, field)
		if !ok {
			continue
		}
		if !found || ts.After(latest) {
			latest, found = ts, true
		}
	}
	return latest, found
}

// recencyFieldTimestamp reads one field of the contact as a timestamp.
func recencyFieldTimestamp(contact *Contact, field string) (time.Time, bool) {
	if slot := customColumnSlot(field, "custom_datetime", CustomDatetimeSlotCount); slot > 0 {
		if v := *contact.CustomDatetimeSlots()[slot-1]; v != nil && !v.IsNull {
			return v.Time, true
		}
		return time.Time{}, false
	}
	column, key, found := strings.Cut(field, ".")
	if !found {
		return time.Time{}, false
	}
	slot := customColumnSlot(column, "custom_json", CustomJSONSlotCount)
	if slot == 0 {
		return time.Time{}, false
	}
	v := *contact.CustomJSONSlots()[slot-1]
	if v == nil || v.IsNull || v.Data == nil {
		return time.Time{}, false
	}
	object, ok := v.Data.(map[string]interface{})
	if !ok {
		return time.Time{}, false
	}
	value, ok := object[key].(string)
	if !ok {
		return time.Time{}, false
	}
	if ts, err := time.Parse(time.RFC3339, value); err == nil {
		return ts, true
	}
	if ts, err := time.Parse("2006-01-02", value); err == nil {
		return ts, true
	}
	return time.Time{}, false
}

// PriorityOffset returns how many priority steps behind the freshest band the contact
// queues: 0 within the first tier, 1 within the second, and so on; one past the last
// tier when older than them all or with no valid timestamp on any field.
func (r RecencyPriority) PriorityOffset(contact *Contact, now time.Time) int {
	latest, ok := r.LatestTimestamp(contact)
	if !ok {
		return len(r.TiersDays)
	}
	age := now.Sub(latest)
	for i, days := range r.TiersDays {
		if age <= time.Duration(days)*24*time.Hour {
			return i
		}
	}
	return len(r.TiersDays)
}
