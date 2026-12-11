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

	// RecencyPriorityMaxTierDays is the widest tier one setting may define. A wider one
	// would overflow the time.Duration the tier is compared as beyond ~292 years, and ten
	// years of "recent" is the outer bound anyone means by it.
	RecencyPriorityMaxTierDays = 3650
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
	if err := r.validateFields(); err != nil {
		return err
	}
	return r.validateTiers()
}

// ValidateDraft is the save-time check of a setting still being set up. A setting with
// no field picked yet stays savable, as a draft without a template does, and so does one
// with no tier yet; whatever a draft does spell, fields and tiers alike, must already be
// valid. A tier list supplied without any field is therefore held to the same count,
// order and range as a complete one: it is the half of the setting that can be wrong
// without the other half being filled in.
func (r RecencyPriority) ValidateDraft() error {
	if len(r.Fields) == 0 {
		if len(r.TiersDays) == 0 {
			return nil
		}
		return r.validateTiers()
	}
	return r.Validate()
}

func (r RecencyPriority) validateFields() error {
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
	return nil
}

func (r RecencyPriority) validateTiers() error {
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
		if days > RecencyPriorityMaxTierDays {
			return fmt.Errorf("recency_priority: tiers_days cannot exceed %d days, got %d", RecencyPriorityMaxTierDays, days)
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
	latest, _, found := r.latestTimestamp(contact)
	return latest, found
}

// latestTimestamp is LatestTimestamp with the one extra fact the offset needs: whether
// the winning value was a plain YYYY-MM-DD date, whose freshness counts whole calendar
// days rather than moments.
func (r RecencyPriority) latestTimestamp(contact *Contact) (latest time.Time, dateOnly bool, found bool) {
	if contact == nil {
		return time.Time{}, false, false
	}
	for _, field := range r.Fields {
		ts, isDate, ok := recencyFieldTimestamp(contact, field)
		if !ok {
			continue
		}
		if !found || ts.After(latest) {
			latest, dateOnly, found = ts, isDate, true
		}
	}
	return latest, dateOnly, found
}

// recencyFieldTimestamp reads one field of the contact as a timestamp. Its second
// return says the value was a plain date, parsed as midnight UTC of the day it names.
func recencyFieldTimestamp(contact *Contact, field string) (time.Time, bool, bool) {
	if slot := customColumnSlot(field, "custom_datetime", CustomDatetimeSlotCount); slot > 0 {
		if v := *contact.CustomDatetimeSlots()[slot-1]; v != nil && !v.IsNull {
			return v.Time, false, true
		}
		return time.Time{}, false, false
	}
	column, key, found := strings.Cut(field, ".")
	if !found {
		return time.Time{}, false, false
	}
	slot := customColumnSlot(column, "custom_json", CustomJSONSlotCount)
	if slot == 0 {
		return time.Time{}, false, false
	}
	v := *contact.CustomJSONSlots()[slot-1]
	if v == nil || v.IsNull || v.Data == nil {
		return time.Time{}, false, false
	}
	object, ok := v.Data.(map[string]interface{})
	if !ok {
		return time.Time{}, false, false
	}
	value, ok := object[key].(string)
	if !ok {
		return time.Time{}, false, false
	}
	if ts, err := time.Parse(time.RFC3339, value); err == nil {
		return ts, false, true
	}
	if ts, err := time.Parse("2006-01-02", value); err == nil {
		return ts, true, true
	}
	return time.Time{}, false, false
}

// PriorityOffset returns how many priority steps behind the freshest band the contact
// queues: 0 within the first tier, 1 within the second, and so on; one past the last
// tier when older than them all or with no valid timestamp on any field.
//
// A plain date names a calendar day, not a moment, so its age is the difference of
// calendar days — "2026-11-21" is exactly 20 days old on 2026-12-11, whenever in that
// day the send happens. Both sides are UTC (a date parses as midnight UTC, and now is
// truncated to its own UTC midnight), so the subtraction is exact.
func (r RecencyPriority) PriorityOffset(contact *Contact, now time.Time) int {
	latest, dateOnly, ok := r.latestTimestamp(contact)
	if !ok {
		return len(r.TiersDays)
	}
	from := now
	if dateOnly {
		from = utcDayStart(now)
	}
	age := from.Sub(latest)
	for i, days := range r.TiersDays {
		if age <= time.Duration(days)*24*time.Hour {
			return i
		}
	}
	return len(r.TiersDays)
}

// utcDayStart returns midnight UTC of t's calendar day in UTC.
func utcDayStart(t time.Time) time.Time {
	u := t.UTC()
	return time.Date(u.Year(), u.Month(), u.Day(), 0, 0, 0, 0, time.UTC)
}
