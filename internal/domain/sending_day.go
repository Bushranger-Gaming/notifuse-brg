package domain

import (
	"fmt"
	"time"
)

// The sending day. The 5% stop, the bounce count behind it, a warming domain's day number, its
// judgement, the half-used rule, the page's history and the API's "today" all run on ONE day: from
// the workspace's reset time to the next. The reset is `sending_day_reset_utc` in the sending
// rules, "HH:MM" in UTC, 22:00 by default (08:00 in Brisbane, which has no summer time: Adrian,
// 12 Dec 2026); it is never the workspace's time zone.
//
// The daily cap itself is not part of this: it stays v52's sliding 24 hours.

// SendingDayResetDefaultUTC is the moment the sending day turns by default: 08:00 in Brisbane. It
// is the default, and not a change somebody saves, so that no workspace lives through the long
// first day a change of the reset brings (firstDayEnd).
const SendingDayResetDefaultUTC = "22:00"

// sendingDayResetDefault is the same moment as the offset from UTC midnight.
const sendingDayResetDefault = 22 * time.Hour

// ParseSendingDayResetUTC reads the reset time, "HH:MM" in UTC, as the offset from UTC
// midnight the day begins at. An empty value is the default; anything but two digits, a colon
// and two digits that make a real time of day is refused.
func ParseSendingDayResetUTC(v string) (time.Duration, error) {
	if v == "" {
		return sendingDayResetDefault, nil
	}
	if len(v) != 5 || v[2] != ':' {
		return 0, fmt.Errorf("must be HH:MM (UTC), for example 06:30")
	}
	parsed, err := time.Parse("15:04", v)
	if err != nil {
		return 0, fmt.Errorf("must be HH:MM (UTC), for example 06:30")
	}
	return time.Duration(parsed.Hour())*time.Hour + time.Duration(parsed.Minute())*time.Minute, nil
}

// FormatSendingDayResetUTC is the offset as "HH:MM".
func FormatSendingDayResetUTC(reset time.Duration) string {
	minutes := int(reset / time.Minute)
	return fmt.Sprintf("%02d:%02d", minutes/60, minutes%60)
}

// SendingDayResetChange is a change of the reset that has been saved and has not finished
// settling. A change counts from the next reset: the day that is running ends at the moment the
// OLD reset says (EffectiveFrom), so no day is judged twice and none is skipped, and a stop that
// is running ends then and not before.
type SendingDayResetChange struct {
	// PreviousUTC is the reset the workspace had before the change.
	PreviousUTC string `json:"previous_utc"`
	// EffectiveFrom is when the new reset takes over: the next reset of the previous one.
	EffectiveFrom time.Time `json:"effective_from"`
}

// SendingDaySchedule is the sending day of one workspace as a function of time. Before a
// change settles it is the previous reset; from the change's EffectiveFrom it is the new one,
// and the first day under the new reset begins at EffectiveFrom and runs to the new reset's
// next turn (one more day if that turn falls on the same UTC date, so that two days never
// share a date: the log is keyed by the date a day began).
type SendingDaySchedule struct {
	Reset    time.Duration
	Previous time.Duration
	From     *time.Time
}

// SendingDay is the schedule the rules in force carry; a value that cannot be read is the
// default, so a boundary nobody can compute never stops the engine.
func (r SendingRules) SendingDay() SendingDaySchedule {
	reset, err := ParseSendingDayResetUTC(r.SendingDayResetUTC)
	if err != nil {
		reset = sendingDayResetDefault
	}
	schedule := SendingDaySchedule{Reset: reset}
	if r.SendingDayResetChange != nil {
		if previous, err := ParseSendingDayResetUTC(r.SendingDayResetChange.PreviousUTC); err == nil {
			from := r.SendingDayResetChange.EffectiveFrom.UTC()
			schedule.Previous = previous
			schedule.From = &from
		}
	}
	return schedule
}

// standardDayStart is the start of the day of t for a plain reset.
func standardDayStart(t time.Time, reset time.Duration) time.Time {
	shifted := t.UTC().Add(-reset)
	return time.Date(shifted.Year(), shifted.Month(), shifted.Day(), 0, 0, 0, 0, time.UTC).Add(reset)
}

// firstDayEnd is where the first day under the new reset ends.
func (s SendingDaySchedule) firstDayEnd() time.Time {
	from := *s.From
	end := standardDayStart(from, s.Reset).Add(24 * time.Hour)
	if end.Format("2006-01-02") == from.Format("2006-01-02") {
		end = end.Add(24 * time.Hour)
	}
	return end
}

// DayStart is the moment the sending day that holds t began.
func (s SendingDaySchedule) DayStart(t time.Time) time.Time {
	t = t.UTC()
	if s.From == nil {
		return standardDayStart(t, s.Reset)
	}
	switch {
	case t.Before(*s.From):
		return standardDayStart(t, s.Previous)
	case t.Before(s.firstDayEnd()):
		return *s.From
	default:
		return standardDayStart(t, s.Reset)
	}
}

// NextDayStart is the moment the sending day that holds t ends: the next reset.
func (s SendingDaySchedule) NextDayStart(t time.Time) time.Time {
	t = t.UTC()
	switch {
	case s.From == nil:
		return standardDayStart(t, s.Reset).Add(24 * time.Hour)
	case t.Before(*s.From):
		return standardDayStart(t, s.Previous).Add(24 * time.Hour)
	case t.Before(s.firstDayEnd()):
		return s.firstDayEnd()
	default:
		return standardDayStart(t, s.Reset).Add(24 * time.Hour)
	}
}

// PreviousDayStart is the start of the sending day before the one that begins at dayStart.
func (s SendingDaySchedule) PreviousDayStart(dayStart time.Time) time.Time {
	return s.DayStart(dayStart.Add(-time.Nanosecond))
}

// Settling reports whether a change of the reset has not finished taking over at t, and until
// when: the end of the first day under the new reset. Another change waits until then.
func (s SendingDaySchedule) Settling(t time.Time) (time.Time, bool) {
	if s.From == nil {
		return time.Time{}, false
	}
	end := s.firstDayEnd()
	return end, t.UTC().Before(end)
}

// DayKey is a sending day as YYYY-MM-DD: the UTC date its start falls on.
func DayKey(dayStart time.Time) string {
	return dayStart.UTC().Format("2006-01-02")
}

// DayStarts is the starts of the n sending days up to and including the one that holds t,
// oldest first.
func (s SendingDaySchedule) DayStarts(t time.Time, n int) []time.Time {
	starts := make([]time.Time, n)
	start := s.DayStart(t)
	for i := n - 1; i >= 0; i-- {
		starts[i] = start
		start = s.PreviousDayStart(start)
	}
	return starts
}

// WithChange is the rules a save of the sending day reset leaves: the saved rules with the
// reset in `next`, and the change record of a changed reset (a reset the day already runs on
// is no change, and keeps the record of the one still settling). now is the moment of the save.
// A second change while the first settles is refused: the days in between are not defined.
func (r SendingRules) WithChange(next SendingRules, now time.Time) (SendingRules, error) {
	current := r.SendingDay()
	wanted, err := ParseSendingDayResetUTC(next.SendingDayResetUTC)
	if err != nil {
		return next, fmt.Errorf("sending_day_reset_utc: %w", err)
	}
	next.SendingDayResetUTC = FormatSendingDayResetUTC(wanted)
	if wanted == current.Reset {
		next.SendingDayResetChange = nil
		if _, settling := current.Settling(now); settling && r.SendingDayResetChange != nil {
			change := *r.SendingDayResetChange
			next.SendingDayResetChange = &change
		}
		return next, nil
	}
	if until, settling := current.Settling(now); settling {
		return next, fmt.Errorf("sending_day_reset_utc: the last change of the reset is still taking over; it can be changed again after %s",
			until.Format(time.RFC3339))
	}
	next.SendingDayResetChange = &SendingDayResetChange{
		PreviousUTC:   FormatSendingDayResetUTC(current.Reset),
		EffectiveFrom: current.NextDayStart(now),
	}
	return next, nil
}
