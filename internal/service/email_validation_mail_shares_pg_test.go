package service_test

// Shares of the port-25 slot by the number of people who wait (13 Dec 2026). While a mail-server person is due, Gmail, the
// mail server, Apple and every other group together share the slot: a class with no start for 5 minutes goes first, else
// the class with the most people still undecided per start of the last 10 minutes (plus one) does. The ceilings stay the
// ceilings. The file is the real one's shape, 14 984 people of whom 10 137 Gmail, 2 500 Microsoft, 1 200 Apple and 1 147
// others, scaled down by 50: 203, 50, 24 and 23.

import (
	"fmt"
	"math/rand"
	"strings"
	"testing"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/service"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// realShapedFile is the shape of the real file scaled down by 50, in a fixed random order.
func realShapedFile() []string {
	var file []string
	file = append(file, mailFile("safe", "gmail.com", 1, 203)...)
	file = append(file, mailFile("mmsafe", "hotmail.com", 1, 50)...)
	file = append(file, mailFile("safe", "icloud.com", 1, 24)...)
	file = append(file, mailFile("risky", "example.test", 1, 23)...)
	rand.New(rand.NewSource(14984)).Shuffle(len(file), func(i, j int) { file[i], file[j] = file[j], file[i] })
	return file
}

// sharesBed is Gmail at 2 a minute, the mail server at 2 a minute and 4 in all, as in the brief.
func sharesBed(t *testing.T) *evBed {
	t.Helper()
	settings := evMailSettings(true, false, 2)
	settings.Groups[domain.EmailValidationGroupGmail] = &domain.EmailValidationGroupSettings{PacePerMinute: 2}
	settings.MailLanePerMinute = 4
	b := newEvBed(t, "UTC", settings)
	b.probe.takes = 0 // these tests count the starts in the minutes of the clock: a check takes none of it here
	return b
}

// slotAsks are the people the port-25 slot started, the control inbox's own checks left out (they take the slot too:
// see allSlotStarts).
func slotAsks(b *evBed) []evAsk {
	var out []evAsk
	for _, a := range b.asked(nil) {
		if a.lane == "" && !controlAsks(a) && a.email != domain.EmailValidationTestAddress {
			out = append(out, a)
		}
	}
	return out
}

func (b *evBed) passesOf(minutes int, restartEvery int) {
	b.t.Helper()
	for pass := 0; pass < minutes*60; pass++ {
		if restartEvery > 0 && pass%restartEvery == restartEvery/2 {
			again := service.NewEmailValidationWorker(b.svc, b.checker, b.importer, b.log)
			again.SetClock(b.clock.Now)
			b.worker = again // a restart: nothing but the database is kept
		}
		b.worker.ProcessWorkspace(b.ctx, b.ws)
		b.clock.Advance(time.Second)
	}
}

func TestMailShares_TheRealFilesShapeIsSharedByTheNumberOfPeopleWhoWait(t *testing.T) {
	for _, c := range []struct {
		name    string
		restart int
	}{{"without a restart", 0}, {"with a restart every 4 minutes", 240}} {
		t.Run(c.name, func(t *testing.T) {
			b := sharesBed(t)
			file := realShapedFile()
			require.Len(t, file, 300)
			begin := b.clock.Now()
			b.upload("the real file, scaled down by 50", file...)
			b.passesOf(30, c.restart)

			asks := slotAsks(b)
			all := b.asked(func(a evAsk) bool { return a.lane == "" })
			per := map[string]int{}
			for _, a := range asks {
				per[classOf(a.email)]++
			}
			t.Logf("30 minutes: %v of %d starts", per, len(asks))

			// Never more than 4 starts in any 60 seconds, the control inbox's own included.
			assert.LessOrEqual(t, mostInAMinute(all), 4, "the slot's 4 a minute")
			assert.Greater(t, len(asks), 110, "and the slot is used: 4 a minute for 30 minutes")

			// Gmail reaches its 2 a minute (a minute of the slot is half of it) ...
			assert.GreaterOrEqual(t, per["gmail"], 56, "Gmail reaches its own 2 a minute: 60 in 30 minutes")
			assert.LessOrEqual(t, per["gmail"], 60)
			var gmailAsks []evAsk
			for _, a := range asks {
				if classOf(a.email) == "gmail" {
					gmailAsks = append(gmailAsks, a)
				}
			}
			assert.LessOrEqual(t, mostInAMinute(gmailAsks), 2, "and never passes it")
			// ... and what its ceiling leaves of the slot is shared by the people who wait: Microsoft 50, Apple 24, others 23
			// of 97, of the 60 left: about 31, 15 and 14.
			rest := len(asks) - per["gmail"]
			for class, people := range map[string]int{"microsoft_mail": 50, "apple": 24, "others": 23} {
				want := float64(rest) * float64(people) / 97
				assert.InDelta(t, want, per[class], 5, "%s: %d of the %d the ceilings leave, by %d people of 97", class, per[class], rest, people)
			}
			// Nobody gets nothing: Apple and the others each get a start in every 5 minutes.
			for _, class := range []string{"apple", "others"} {
				var at []time.Time
				for _, a := range asks {
					if classOf(a.email) == class {
						at = append(at, a.at)
					}
				}
				for bucket := 0; bucket < 6; bucket++ {
					from, to := begin.Add(time.Duration(bucket)*5*time.Minute), begin.Add(time.Duration(bucket+1)*5*time.Minute)
					n := 0
					for _, when := range at {
						if !when.Before(from) && when.Before(to) {
							n++
						}
					}
					assert.GreaterOrEqual(t, n, 1, "%s: at least one start in minutes %d to %d", class, bucket*5, bucket*5+5)
				}
				for i := 1; i < len(at); i++ {
					assert.LessOrEqual(t, at[i].Sub(at[i-1]), 5*time.Minute+5*time.Second, "%s: no gap over 5 minutes between %v and %v", class, at[i-1], at[i])
				}
			}
			// Within a class the order is the file's.
			for _, class := range []string{"gmail", "apple", "others", "microsoft_mail"} {
				last := -1
				for _, a := range asks {
					if classOf(a.email) == class {
						idx := fileIndex(file, a.email)
						assert.Greater(t, idx, last, "%s keeps the file's order", class)
						last = idx
					}
				}
			}
			assert.Equal(t, 0, strings.Count(b.log.text(), "probe step failed"), "%s", b.log.text())
		})
	}
}

// The mail server's people are counted in its own lane when Microsoft is asked two ways at once: with hotmail.com by mail
// server and outlook.com by browser, the 300 browser people do not make the mail server's 30 look like 330.
func TestMailShares_OnlyThePeopleOfTheMailLaneCountWhenMicrosoftIsAskedTwoWays(t *testing.T) {
	settings := evMailSettings(true, false, 4)
	settings.MailLanePerMinute = 3
	settings.Groups[domain.EmailValidationGroupGmail] = &domain.EmailValidationGroupSettings{PacePerMinute: 4}
	b := newEvBed(t, "UTC", settings)
	file := append(append(mailFile("mmsafe", "hotmail.com", 1, 30), mailFile("msbrowser", "outlook.com", 1, 300)...), mailFile("safe", "gmail.com", 1, 60)...)
	b.upload("two ways", file...)
	b.passesOf(10, 0)
	var gmail, mail int
	for _, a := range slotAsks(b) {
		switch classOf(a.email) {
		case "gmail":
			gmail++
		case "microsoft_mail":
			mail++
		}
	}
	t.Logf("10 minutes at 3 a minute: gmail %d, mail server %d", gmail, mail)
	// 30 people against 60: a third of the 30 starts is the mail server's. By the group's counter (330 against 60) it would
	// have taken nearly everything.
	assert.InDelta(t, 10, mail, 3)
	assert.InDelta(t, 20, gmail, 3)
}

// An idle class goes first even when the people say otherwise: Apple with one person against Gmail's 200.
func TestMailShares_AClassThatWaitedFiveMinutesGoesFirstWhateverItsNumberOfPeople(t *testing.T) {
	b := sharesBed(t)
	b.upload("many gmail", append(mailFile("safe", "gmail.com", 1, 200), mailFile("mmsafe", "hotmail.com", 1, 100)...)...)
	b.passesOf(12, 0)
	apple := mailFile("safe", "icloud.com", 1, 1)[0]
	b.upload("one apple", apple)
	arrival := b.clock.Now()
	b.passesOf(2, 0)
	var at *time.Time
	for _, a := range b.asked(nil) {
		if a.email == apple {
			at = &a.at
		}
	}
	require.NotNil(t, at, "the one Apple person is asked at once, not after Gmail's and the mail server's people")
	assert.Less(t, at.Sub(arrival), 10*time.Second, "an Apple start had never been made: it is idle")
}

// Every class has people and none is at its limit: the one with more people per recent start goes first (a tie goes to the
// longest idle, which is the old rule). Equal people: the old rotation, which the first test of turns pins.
func TestMailShares_TheOneWithMorePeoplePerStartGoesFirstWhenNobodyIsIdle(t *testing.T) {
	settings := evMailSettings(true, false, 4)
	settings.MailLanePerMinute = 1 // one start a minute: every start is a choice
	for _, group := range []string{domain.EmailValidationGroupGmail, domain.EmailValidationGroupApple} {
		settings.Groups[group] = &domain.EmailValidationGroupSettings{PacePerMinute: 4}
	}
	b := newEvBed(t, "UTC", settings)
	b.probe.takes = 0 // the starts are counted in the minutes of the clock: a check takes none of it here
	file := append(append(mailFile("safe", "gmail.com", 1, 30), mailFile("safe", "icloud.com", 1, 10)...), mailFile("mmsafe", "hotmail.com", 1, 10)...)
	b.upload("three", file...)
	b.passesOf(20, 0)
	per := map[string]int{}
	for _, a := range slotAsks(b) {
		per[classOf(a.email)]++
	}
	t.Logf("20 minutes at 1 a minute: %v", per)
	// 30:10:10 people: Gmail takes the larger share, and nobody is left with nothing.
	assert.Greater(t, per["gmail"], per["apple"])
	assert.Greater(t, per["gmail"], per["microsoft_mail"])
	assert.GreaterOrEqual(t, per["apple"], 3)
	assert.GreaterOrEqual(t, per["microsoft_mail"], 3)
	assert.Equal(t, fmt.Sprint(20), fmt.Sprint(len(slotAsks(b))), "one a minute")
}
