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
	assert.Equal(t, map[string]int{"recipient_side": 958, "content_rejected": 123, "sender_blocklisted": 69, "unknown": 117}, classes)
	assert.Equal(t, 1267, emails)
	assert.Equal(t, 1075, blocked)
	for _, answer := range []BounceAnswer{BounceAnswerDead, BounceAnswerFull, BounceAnswerSpam, BounceAnswerOurs, BounceAnswerLater, BounceAnswerUnknown} {
		t.Logf("%-8s %5d emails  %5.1f%%", answer, answers[answer], 100*float64(answers[answer])/float64(emails))
	}
}

// mail.com, GMX and web.de say "mailbox unavailable ... Reject due to policy restrictions" for several
// refusals, and their case code says which. Only r1102, our MailFrom domain on Spamhaus, is about us.
func TestClassifyBounceReason_CaseCodeOfMailCom(t *testing.T) {
	const words = "hardbounce unione err_user_unknown: 550 Requested action not taken: mailbox unavailable Reject due to policy restrictions. For explanation visit "
	for _, tc := range []struct{ name, text, class string }{
		{"r1102 at mail.com", words + "https://postmaster.mail.com/en/case?c=r1102&i=ip&v=ID&r=ID", "sender_blocklisted"},
		{"r1102 at gmx.net", words + "https://postmaster.gmx.net/en/case?c=r1102&i=ip", "sender_blocklisted"},
		{"r1102 at web.de, the code not first", words + "https://postmaster.web.de/de/case?i=ip&c=r1102", "sender_blocklisted"},
		{"r1601, the recipient does not exist", words + "https://postmaster.mail.com/en/case?c=r1601&i=ip", "recipient_side"},
		{"a code nobody looked up", words + "https://postmaster.mail.com/en/case?c=r1103&i=ip", "recipient_side"},
		{"a longer code", words + "https://postmaster.mail.com/en/case?c=r11020&i=ip", "recipient_side"},
		{"no link", words, "recipient_side"},
		{"the code in another provider's link", words + "https://postmaster.example.test/en/case?c=r1102", "recipient_side"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			class, behaviour := ClassifyBounceReason(tc.text)
			assert.Equal(t, tc.class, class)
			assert.Equal(t, tc.class == "recipient_side", behaviour.Suppress)
			assert.Equal(t, tc.class == "sender_blocklisted", behaviour.Retry)
		})
	}
}
