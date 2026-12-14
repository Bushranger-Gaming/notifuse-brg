package queue_test

// The 14 simulated days with the comparison OFF, summed up as a digest: every email's address, minute and sender domain, and the count of each sender domain on
// each day. The test asserts nothing: its line is compared with the same line made by the same harness on a checkout of brg-main (the trunk's own code), which is how
// the repairs are shown to change nothing of what the worker sends with the comparison off. It uses only what the harness (send_decision_weeks_pg_test.go)
// has on the trunk as well.

import (
	"crypto/sha256"
	"fmt"
	"os"
	"sort"
	"strings"
	"testing"
	"time"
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
}
