package queue_test

// The 14 simulated days with the comparison OFF, summed up as a digest: every email's address, minute and sender domain, and the count of each sender domain on
// each day. The digests below were made by the same harness on a checkout of the trunk (brg-main f89769ce, 63.5, before any of the comparison's changes), so a world that
// sends differently with the comparison off fails here: that is how the repairs are shown to change nothing of what the worker sends. The harness
// (send_decision_weeks_pg_test.go) is the trunk's as well, and a shorter run (SEND_DECISION_DAYS) only logs its digests.
//
// The digests were first made on the 14th of December (14ed2fc0 for each domain's day, 8,689 emails) and held at one time of the real day only. The harness
// let the real clock into the world: the history of what was sent kept the real time of each send, which the warm-up engine reads by simulated day, and a
// failed email was retried by the real clock. With the real clock in the world's day 8 (from 22:00 UTC on the 13th to 22:00 UTC on the 14th of December) the harness gave those numbers;
// from 22:00 UTC, in day 9, it gave 8,675 emails (31953b34 and ad19ac26); with the real clock a week before or a week after the world, 8,468; in day 12, 8,542.
// The clock is pinned now (the header of send_decision_weeks_pg_test.go lists what), the digests below are of the pinned world, 8,981 emails, and hold on any
// day and at any hour: the guard under it, TestWeeksOffWorld_TheRealClockIsNotRead, fails if the real clock gets in again. The old values held only at one
// time of the real day, and are not what the trunk's code sends.

import (
	"crypto/sha256"
	"fmt"
	"os"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// What the trunk's own code sends in the 14 days with the comparison off: how many emails, and the two digests of the lines below.
const (
	trunkOffWorldDays         = 14
	trunkOffWorldEmails       = 8981
	trunkOffWorldDigest       = "e11af78d2d5ba76b495b890b9efe19fb2bdacc86f3289c6b3cc5eaa77b2d6fae"
	trunkOffWorldPerDayDigest = "e6a3ccc21a3ca0160875021f73b754b34abc4c36fe708bb254fd99995d85d27c"
)

// offWorld is what a world sent with the comparison off, summed up.
type offWorld struct {
	emails      int
	digest      string // sha256 of every email's address, minute and sender domain
	relative    string // the same with the minute counted from the world's start, so that two worlds on other days can be compared
	perDay      string // sha256 of the count of each sender domain on each day of the world
	perDayLines []string
}

// offWorldOf sums up what the world sent.
func offWorldOf(w *weeks) offWorld {
	lines := make([]string, 0, len(w.sent))
	relative := make([]string, 0, len(w.sent))
	perDay := map[string]int{}
	for to, at := range w.sent {
		lines = append(lines, fmt.Sprintf("%s %s %s", to, at.UTC().Format(time.RFC3339), w.sentFrom[to]))
		relative = append(relative, fmt.Sprintf("%s %d %s", to, int(at.Sub(weeksStart)/time.Minute), w.sentFrom[to]))
		perDay[fmt.Sprintf("%s day %02d", w.sentFrom[to], int(at.Sub(weeksStart)/(24*time.Hour)))]++
	}
	sort.Strings(lines)
	sort.Strings(relative)
	keys := make([]string, 0, len(perDay))
	for key := range perDay {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	perDayLines := make([]string, len(keys))
	for i, key := range keys {
		perDayLines[i] = fmt.Sprintf("%s=%d", key, perDay[key])
	}
	return offWorld{
		emails:      len(lines),
		digest:      fmt.Sprintf("%x", sha256.Sum256([]byte(strings.Join(lines, "\n")))),
		relative:    fmt.Sprintf("%x", sha256.Sum256([]byte(strings.Join(relative, "\n")))),
		perDay:      fmt.Sprintf("%x", sha256.Sum256([]byte(strings.Join(perDayLines, "\n")))),
		perDayLines: perDayLines,
	}
}

func TestWeeksOffWorldDigest(t *testing.T) {
	t.Setenv("CIRCUIT_BREAKER_COOLDOWN", "1h")
	days := 14
	if short := os.Getenv("SEND_DECISION_DAYS"); short != "" {
		_, _ = fmt.Sscan(short, &days)
	}
	w := newWeeksWith(t, false, true)
	w.runWith(days, func() { w.worker.RunRound(w.workspace) })

	got := offWorldOf(w)
	t.Logf("OFFWORLD days=%d emails=%d sha256(address,minute,domain)=%s sha256(per domain and day)=%s sha256(address,minute of the world,domain)=%s", days, got.emails, got.digest, got.perDay, got.relative)
	t.Logf("OFFWORLD per domain and day: %s", strings.Join(got.perDayLines, " "))
	if days != trunkOffWorldDays {
		t.Logf("OFFWORLD %d days is not the %d the trunk's digests are of: nothing is compared", days, trunkOffWorldDays)
		return
	}
	assert.Equal(t, trunkOffWorldEmails, got.emails, "the emails the trunk's code sends in the same days")
	assert.Equal(t, trunkOffWorldDigest, got.digest, "the address, the minute and the sender domain of every email")
	assert.Equal(t, trunkOffWorldPerDayDigest, got.perDay, "the emails of each sender domain on each day")
}

// offWorldAt runs the world for the days given, with the comparison off, with its first day at start (a reset of the sending day), and sums up what it sent.
func offWorldAt(t *testing.T, start time.Time, days int) offWorld {
	t.Helper()
	was := weeksStart
	weeksStart = start
	defer func() { weeksStart = was }()
	w := newWeeksWith(t, false, true)
	w.runWith(days, func() { w.worker.RunRound(w.workspace) })
	return offWorldOf(w)
}

// realClockPlaces are days of the real clock against a world of the days given, as the first day of the world: the real clock in the middle of the world and in
// its last day, and well before and well after it. Whole days from the reset of the sending day the real clock is in now, so that the world is the same
// world each time, only in another place of the real calendar.
func realClockPlaces(realNow time.Time, days int) map[string]time.Time {
	reset := time.Date(realNow.Year(), realNow.Month(), realNow.Day(), 22, 0, 0, 0, time.UTC)
	if reset.After(realNow) {
		reset = reset.AddDate(0, 0, -1)
	}
	return map[string]time.Time{
		"the real clock is a week after the world":  reset.AddDate(0, 0, -(7 + days)),
		"the real clock is in the world's 2nd day":  reset.AddDate(0, 0, -1),
		"the real clock is in the world's last day": reset.AddDate(0, 0, -(days - 1)),
		"the real clock is a week before the world": reset.AddDate(0, 0, 7),
	}
}

// The guard. A few days of the world are run again with the real clock in each of the places it can be (before the world, in it, after it), and what the
// worker sent must be the same each time: the same emails in the same minutes of the world, and the same count of each sender domain on each day. The days
// are the first four, with the hour in which the records are away (day 1), the hold of six emails for a retry (day 2) and the provider that refuses
// every send (day 3). When any real-clock read comes into what the world sends, the worlds part ways and this fails.
func TestWeeksOffWorld_TheRealClockIsNotRead(t *testing.T) {
	t.Setenv("CIRCUIT_BREAKER_COOLDOWN", "1h")
	const days = 4
	places := realClockPlaces(time.Now().UTC(), days)
	names := make([]string, 0, len(places))
	for name := range places {
		names = append(names, name)
	}
	sort.Strings(names)
	var first offWorld
	for i, name := range names {
		got := offWorldAt(t, places[name], days)
		t.Logf("%s (the world's first day is %s): %d emails, %s, per day %s", name, places[name].Format("2006-01-02"), got.emails, got.relative[:8], got.perDay[:8])
		require.Positive(t, got.emails)
		if i == 0 {
			first = got
			continue
		}
		assert.Equal(t, first.emails, got.emails, "the emails sent, %s against %s", name, names[0])
		assert.Equal(t, first.relative, got.relative, "the address, the minute and the sender domain of every email, %s against %s", name, names[0])
		assert.Equal(t, first.perDay, got.perDay, "the emails of each sender domain on each day, %s against %s", name, names[0])
	}
}
