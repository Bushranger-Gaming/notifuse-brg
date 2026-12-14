package service_test

// The fair turns of the port-25 slot: when a mail-server row of Microsoft is due, Gmail, the mail server, Apple and
// every other group together take the slot's next start in turn, the one that started longest ago first. With both
// switches off, or while no mail-server row is due, the order of asking is exactly the one before this change:
// testdata/order-before-mail-server.json was written by running the same files against the code as it was before.

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/service"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func orderBefore(t *testing.T) map[string][]string {
	t.Helper()
	data, err := os.ReadFile("testdata/order-before-mail-server.json")
	require.NoError(t, err)
	var out map[string][]string
	require.NoError(t, json.Unmarshal(data, &out))
	return out
}

// interleavedFile is ten of each: Gmail, Apple, another provider and a Microsoft mailbox of the domain, in turn.
func interleavedFile(msDomain string) []string {
	var out []string
	for i := 1; i <= 10; i++ {
		out = append(out, fmt.Sprintf("safe%d@gmail.com", i), fmt.Sprintf("safe%d@icloud.com", i), fmt.Sprintf("risky%d@example.test", i), fmt.Sprintf("msbrowser%d@%s", i, msDomain))
	}
	return out
}

// blocksFile is twelve Gmail, twelve Apple, twelve others and six Microsoft mailboxes of outlook.com, one block each.
func blocksFile() []string {
	var out []string
	out = append(out, mailFile("safe", "gmail.com", 1, 12)...)
	out = append(out, mailFile("safe", "icloud.com", 1, 12)...)
	out = append(out, mailFile("risky", "example.test", 1, 12)...)
	return append(out, mailFile("msbrowser", "outlook.com", 1, 6)...)
}

// askedByLane is the addresses asked in order, apart for the port-25 slot (the control inbox's own checks left out)
// and the browser lane: the two lanes ask in the same pass at once, so only each one's own order is a fact.
func askedByLane(b *evBed) (port25, web []string) {
	for _, a := range b.asked(nil) {
		switch {
		case a.lane == "web":
			web = append(web, a.email)
		case a.email != domain.EmailValidationTestAddress:
			port25 = append(port25, a.email)
		}
	}
	return port25, web
}

func TestMailTurns_WithTheSwitchesOffTheOrderOfAskingIsTheOneBeforeThisChange(t *testing.T) {
	golden := orderBefore(t)
	off := map[string]*domain.EmailValidationMicrosoftMailServer{
		"the setting missing":     nil,
		"the setting empty":       {},
		"both off, text and pace": {SpecialAnswerText: "belong to multiple regions", ChecksPerMinute: 4},
	}
	for name, mail := range off {
		t.Run(name, func(t *testing.T) {
			for _, ms := range []string{"hotmail.com", "outlook.com"} {
				settings := evBrowserSettings()
				settings.MicrosoftMailServer = mail
				b := newEvBed(t, "UTC", settings)
				b.upload("order", interleavedFile(ms)...)
				b.run(400, 2*time.Second, nil)
				port25, web := askedByLane(b)
				assert.Equal(t, golden[ms+"/port25"], port25, "port 25, Microsoft at %s", ms)
				assert.Equal(t, golden[ms+"/web"], web, "the browser, Microsoft at %s", ms)
			}
			settings := evBrowserSettings()
			settings.MicrosoftMailServer = mail
			b := newEvBed(t, "UTC", settings)
			b.upload("blocks", blocksFile()...)
			b.run(900, 2*time.Second, nil)
			port25, _ := askedByLane(b)
			assert.Equal(t, golden["blocks/port25"], port25, "a group at its limit is skipped and the next one taken, as before")
		})
	}
}

// The mail-server way is on, but nobody of the file is asked by it (the Microsoft people are at outlook.com, which
// stays with the browser): the slot works exactly as before.
func TestMailTurns_WhileNoMailServerRowIsDueThePortLaneWorksAsBefore(t *testing.T) {
	golden := orderBefore(t)
	settings := func() domain.EmailValidationSettings { return evMailSettings(true, false, 4) }
	b := newEvBed(t, "UTC", settings())
	b.upload("order", interleavedFile("outlook.com")...)
	b.run(400, 2*time.Second, nil)
	port25, web := askedByLane(b)
	assert.Equal(t, golden["outlook.com/port25"], port25)
	assert.Equal(t, golden["outlook.com/web"], web)
	assert.Empty(t, b.asked(byMailServer))

	b = newEvBed(t, "UTC", settings())
	b.upload("blocks", blocksFile()...)
	b.run(900, 2*time.Second, nil)
	port25, _ = askedByLane(b)
	assert.Equal(t, golden["blocks/port25"], port25)
}

func classOf(email string) string {
	switch {
	case strings.HasSuffix(email, "@gmail.com"):
		return "gmail"
	case strings.HasSuffix(email, "@icloud.com"):
		return "apple"
	case strings.HasSuffix(email, "@hotmail.com"):
		return "microsoft_mail"
	}
	return "others"
}

// Gmail, Microsoft by the mail server, Apple and another group all wait: over 20 minutes each gets its turn,
// one start in four, in turn, the one that started longest ago first - not the two of the one and the two of
// the other until they are done. A server that starts in the middle (a new worker on the same database) goes on
// where the stored starts say, with nobody asked twice in a row.
func TestMailTurns_FourWaitingEachGetsItsTurnOver20Minutes(t *testing.T) {
	b := newEvBed(t, "UTC", evMailSettings(true, false, 2))
	var file []string
	for i := 1; i <= 40; i++ {
		file = append(file, fmt.Sprintf("mmsafe%d@hotmail.com", i), fmt.Sprintf("safe%d@gmail.com", i), fmt.Sprintf("safe%d@icloud.com", i), fmt.Sprintf("risky%d@example.test", i))
	}
	b.upload("turns", file...)
	for pass := 0; pass < 1200; pass++ {
		if pass == 400 || pass == 800 {
			again := service.NewEmailValidationWorker(b.svc, b.checker, b.importer, b.log)
			again.SetClock(b.clock.Now)
			b.worker = again // a restart: nothing but the database is kept
		}
		b.worker.ProcessWorkspace(b.ctx, b.ws)
		b.clock.Advance(time.Second)
	}
	var asks []evAsk
	for _, a := range b.asked(nil) {
		if a.email != domain.EmailValidationTestAddress && a.lane == "" && !controlAsks(a) {
			asks = append(asks, a)
		}
	}
	require.GreaterOrEqual(t, len(asks), 76, "four a minute for twenty minutes")
	assert.LessOrEqual(t, mostInAMinute(asks), 4, "the port-25 lane's 4 a minute are shared")

	per := map[string]int{}
	for _, a := range asks {
		per[classOf(a.email)]++
	}
	for class, n := range per {
		assert.InDelta(t, len(asks)/4, n, 1, "%s got %d of %d: %v", class, n, len(asks), per)
	}
	require.Len(t, per, 4)
	assert.Equal(t, file[:4], emailsOf(asks[:4]), "nobody had started yet: the first four go in the file's order")
	// In turn: every four in a row hold each of the four once (a class at its limit would be skipped; none is).
	for i := 0; i+4 <= len(asks); i++ {
		seen := map[string]bool{}
		for _, a := range asks[i : i+4] {
			seen[classOf(a.email)] = true
		}
		require.Len(t, seen, 4, "asks %d to %d: %v", i, i+3, emailsOf(asks[i:i+4]))
	}
	// Within a class the order is the file's.
	for _, class := range []string{"gmail", "apple", "others", "microsoft_mail"} {
		var got []string
		for _, a := range asks {
			if classOf(a.email) == class {
				got = append(got, a.email)
			}
		}
		for i := 1; i < len(got); i++ {
			assert.Less(t, fileIndex(file, got[i-1]), fileIndex(file, got[i]), "%s keeps the file's order", class)
		}
	}
}

// Two that have not started yet go in the file's order, whatever the order the classes are listed in.
func TestMailTurns_TwoThatHaveNotStartedYetGoInTheFilesOrder(t *testing.T) {
	b := newEvBed(t, "UTC", evMailSettings(true, false, 2))
	file := []string{"safe1@icloud.com", "mmsafe1@hotmail.com", "risky1@example.test", "safe1@gmail.com", "safe2@icloud.com", "mmsafe2@hotmail.com"}
	b.upload("file order", file...)
	b.run(60, 2*time.Second, nil)
	var got []string
	for _, a := range b.asked(nil) {
		if !controlAsks(a) && a.email != domain.EmailValidationTestAddress {
			got = append(got, a.email)
		}
	}
	require.GreaterOrEqual(t, len(got), 4)
	assert.Equal(t, file[:4], got[:4], "the file's order, not the order of Gmail, the mail server, Apple and the others")
}

func fileIndex(file []string, email string) int {
	for i, e := range file {
		if e == email {
			return i
		}
	}
	return -1
}

// A class at its limit is not given the turn: Gmail at one a minute and the mail server at four. After a Gmail start, Gmail
// is at its limit for a minute; the slot goes to the mail server meanwhile, three a minute, not once a minute while the
// turn waits for Gmail's window to open. A class with nothing due is not given it either: the others take its place.
func TestMailTurns_AClassWithNoWorkOrAtItsLimitIsSkipped(t *testing.T) {
	settings := evMailSettings(true, false, 4)
	settings.Groups[domain.EmailValidationGroupGmail] = &domain.EmailValidationGroupSettings{PacePerMinute: 1}
	b := newEvBed(t, "UTC", settings)
	b.probe.takes = 0 // the starts are counted in the minutes of the clock: a check takes none of it here
	var file []string
	for i := 1; i <= 30; i++ {
		file = append(file, fmt.Sprintf("safe%d@gmail.com", i))
	}
	file = append(file, mailFile("mmsafe", "hotmail.com", 1, 30)...)
	b.upload("two", file...)
	b.run(180, time.Second, nil)
	gmail, mail := 0, 0
	var asks []evAsk
	for _, a := range b.asked(nil) {
		switch {
		case controlAsks(a) || a.email == domain.EmailValidationTestAddress:
			continue
		case classOf(a.email) == "gmail":
			gmail++
		case classOf(a.email) == "microsoft_mail":
			mail++
		}
		asks = append(asks, a)
	}
	assert.Equal(t, 3, gmail, "Gmail at its own pace of one a minute")
	assert.GreaterOrEqual(t, mail, 8, "the mail server takes the 3 a minute Gmail leaves of the slot's 4 (not 3 in all)")
	assert.LessOrEqual(t, mostInAMinute(asks), 4, "the slot's 4 a minute are shared")

	// With Gmail done, the mail server has the slot to itself at its own pace.
	only := newEvBed(t, "UTC", evMailSettings(true, false, 2))
	only.upload("mail only", mailFile("mmsafe", "hotmail.com", 1, 8)...)
	only.run(600, time.Second, nil)
	assert.Equal(t, 2, mostInAMinute(only.asked(byMailServer)), "the mail server's own pace when nobody else is waiting")
	assert.Len(t, only.asked(byMailServer), 8)
}
