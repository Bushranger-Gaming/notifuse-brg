package domain

import (
	"os"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Every bounce text Kanga's emails got until 13 December 2026, with addresses, IPs and ids replaced. The
// class and the block in the file come from the code before the answers existed, so this test is the proof
// that a change of the patterns moves nobody by accident: a row that has to change is changed in the file,
// where a reader sees it. Run with -v for the report.
func TestBounceTexts_KangaUntil13December(t *testing.T) {
	raw, err := os.ReadFile("testdata/bounce_texts.tsv")
	require.NoError(t, err)

	classes, answers, emails, blocked := map[string]int{}, map[BounceAnswer]int{}, 0, 0
	for i, line := range strings.Split(strings.TrimRight(string(raw), "\n"), "\n") {
		if strings.HasPrefix(line, "#") {
			continue
		}
		cells := strings.SplitN(line, "\t", 6)
		require.Len(t, cells, 6, "line %d", i+1)
		n, err := strconv.Atoi(cells[1])
		require.NoError(t, err, "line %d", i+1)

		class, behaviour := ClassifyBounceReason(cells[5])
		assert.Equal(t, cells[2], class, "line %d: class of %q", i+1, cells[5])
		assert.Equal(t, cells[3], strconv.FormatBool(behaviour.Suppress), "line %d: block of %q", i+1, cells[5])
		assert.Equal(t, BounceAnswer(cells[4]), BounceAnswerOf(cells[5]), "line %d: answer of %q", i+1, cells[5])

		if cells[0] == "M" {
			classes[class] += n
			answers[BounceAnswerOf(cells[5])] += n
			emails += n
			if behaviour.Suppress {
				blocked += n
			}
		}
	}
	assert.Equal(t, map[string]int{"recipient_side": 1021, "content_rejected": 124, "sender_blocklisted": 5, "unknown": 117}, classes)
	assert.Equal(t, 1267, emails)
	assert.Equal(t, 1138, blocked)
	for _, answer := range []BounceAnswer{BounceAnswerDead, BounceAnswerFull, BounceAnswerSpam, BounceAnswerOurs, BounceAnswerLater, BounceAnswerUnknown} {
		t.Logf("%-8s %5d emails  %5.1f%%", answer, answers[answer], 100*float64(answers[answer])/float64(emails))
	}
}
