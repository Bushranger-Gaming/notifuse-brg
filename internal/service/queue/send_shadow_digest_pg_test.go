package queue_test

// The 14 simulated days with the comparison OFF, summed up as a digest: every email's address, minute and sender domain, and the count of each sender domain on
// each day. The digests below were made by the same harness on a checkout of the trunk (brg-main, before any of the comparison's changes), so a world that
// sends differently with the comparison off fails here: that is how the repairs are shown to change nothing of what the worker sends. The harness
// (send_decision_weeks_pg_test.go) is the trunk's as well, and a shorter run (SEND_DECISION_DAYS) only logs its digests.

import (
	"crypto/sha256"
	"fmt"
	"os"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

// What the trunk's own code sends in the 14 days with the comparison off: how many emails, and the two digests of the lines below.
const (
	trunkOffWorldDays         = 14
	trunkOffWorldEmails       = 8689
	trunkOffWorldDigest       = "fa0f4194f585aa6f7676dadc7b32653dd95543648508b8fcce700311d7112c41"
	trunkOffWorldPerDayDigest = "14ed2fc00e09f795b45a7feea8a61a7bb4a96a732b136bea023556469537ebb3"
)

func TestWeeksOffWorldDigest(t *testing.T) {
	t.Setenv("CIRCUIT_BREAKER_COOLDOWN", "1h")
	days := 14
	if short := os.Getenv("SEND_DECISION_DAYS"); short != "" {
		_, _ = fmt.Sscan(short, &days)
	}
	w := newWeeksWith(t, false, true)
	w.runWith(days, func() { w.worker.RunRound(w.workspace) })

	lines := make([]string, 0, len(w.sent))
	perDay := map[string]int{}
	for to, at := range w.sent {
		lines = append(lines, fmt.Sprintf("%s %s %s", to, at.UTC().Format(time.RFC3339), w.sentFrom[to]))
		perDay[fmt.Sprintf("%s day %02d", w.sentFrom[to], int(at.Sub(weeksStart)/(24*time.Hour)))]++
	}
	sort.Strings(lines)
	digest := sha256.Sum256([]byte(strings.Join(lines, "\n")))
	keys := make([]string, 0, len(perDay))
	for key := range perDay {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	perDayLines := make([]string, len(keys))
	for i, key := range keys {
		perDayLines[i] = fmt.Sprintf("%s=%d", key, perDay[key])
	}
	perDayDigest := sha256.Sum256([]byte(strings.Join(perDayLines, "\n")))
	t.Logf("OFFWORLD days=%d emails=%d sha256(address,minute,domain)=%x sha256(per domain and day)=%x", days, len(lines), digest, perDayDigest)
	t.Logf("OFFWORLD per domain and day: %s", strings.Join(perDayLines, " "))
	if days != trunkOffWorldDays {
		t.Logf("OFFWORLD %d days is not the %d the trunk's digests are of: nothing is compared", days, trunkOffWorldDays)
		return
	}
	assert.Equal(t, trunkOffWorldEmails, len(lines), "the emails the trunk's code sends in the same days")
	assert.Equal(t, trunkOffWorldDigest, fmt.Sprintf("%x", digest), "the address, the minute and the sender domain of every email")
	assert.Equal(t, trunkOffWorldPerDayDigest, fmt.Sprintf("%x", perDayDigest), "the emails of each sender domain on each day")
}
