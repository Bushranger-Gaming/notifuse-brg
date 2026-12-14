package service_test

// Microsoft asked by its mail server (setting microsoft_mail_server), the server part. Real PostgreSQL, the real
// worker with its clock set, and a local checker that answers with the real replies of Microsoft's mail server
// (testdata/ms-answers, 13 Dec 2026, only the addresses masked). Never the real checker, never Microsoft.
//
// The local part of an address picks the answer: mmsafe*, mmrisky*, mmrefused* and mmspecial* are the four
// recorded replies; mmerr* is Microsoft's temporary error with the words evProbe.mailError gives; a made-up
// address of 20 letters and digits at outlook.com is the control and is answered as evProbe.madeUp says.

import (
	"fmt"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// evMailSettings asks Microsoft by the browser, except what the mail-server setting moves: hotmail.com and/or
// every other Microsoft domain (which needs the special answer to be read). pace is checks_per_minute.
func evMailSettings(hotmail, others bool, pace int) domain.EmailValidationSettings {
	settings := evBrowserSettings()
	settings.MicrosoftMailServer = &domain.EmailValidationMicrosoftMailServer{
		Hotmail: hotmail, Others: others, SpecialAnswerExists: others, ChecksPerMinute: pace,
	}
	return settings
}

// mailSettings is the integration's settings as the worker reads them: the test changes them between passes.
func (b *evBed) mailSettings() *domain.EmailValidationSettings {
	return b.ws.Integrations[0].EmailValidationSettings
}

func (b *evBed) setMail(hotmail, others bool, pace int) {
	b.t.Helper()
	b.mailSettings().MicrosoftMailServer = evMailSettings(hotmail, others, pace).MicrosoftMailServer
}

func (b *evBed) pauseMicrosoft(paused bool) {
	b.t.Helper()
	b.mailSettings().Groups[domain.EmailValidationGroupMicrosoft].Paused = &paused
}

func (b *evBed) laneOfRow(jobID, email string) string {
	b.t.Helper()
	var lane string
	require.NoError(b.t, b.db.QueryRow(`SELECT lane FROM email_validation_rows WHERE job_id = $1 AND email = $2`, jobID, email).Scan(&lane))
	return lane
}

// rowDetail is what the tests read of a row besides its view: group, lane, state, tries, reason code, retry time.
type rowDetail struct {
	ID       int64
	Group    string
	Lane     string
	State    string
	Result   string
	Attempts int
	Reason   string
	RetryAt  *time.Time
	Number   int
}

func (b *evBed) detail(jobID, email string) rowDetail {
	b.t.Helper()
	var d rowDetail
	var group, lane, result, reason *string
	var retry *time.Time
	require.NoError(b.t, b.db.QueryRow(`SELECT id, row_number, provider_group, lane, state, result, attempts, reason_code, retry_at FROM email_validation_rows WHERE job_id = $1 AND email = $2`,
		jobID, email).Scan(&d.ID, &d.Number, &group, &lane, &d.State, &result, &d.Attempts, &reason, &retry))
	for dst, src := range map[*string]*string{&d.Group: group, &d.Lane: lane, &d.Result: result, &d.Reason: reason} {
		if src != nil {
			*dst = *src
		}
	}
	d.RetryAt = retry
	return d
}

// asked is the addresses the checker was asked about, in order, that pass the filter.
func (b *evBed) asked(keep func(evAsk) bool) []evAsk {
	b.probe.mu.Lock()
	defer b.probe.mu.Unlock()
	var out []evAsk
	for _, a := range b.probe.asked {
		if keep == nil || keep(a) {
			out = append(out, a)
		}
	}
	return out
}

func isMicrosoft(email string) bool {
	return domain.EmailValidationGroupOf(email, nil) == domain.EmailValidationGroupMicrosoft
}

// byMailServer: a Microsoft address asked in the port-25 lane (no browser header) by SMTP.
func byMailServer(a evAsk) bool {
	return isMicrosoft(a.email) && !evMadeUp(a.email) && !evMadeUpHotmail(a.email) && a.lane == "" && a.hotmail == "Smtp"
}

// byBrowser: a Microsoft address asked through the browser lane.
func byBrowser(a evAsk) bool {
	return isMicrosoft(a.email) && a.lane == "web" && a.hotmail == "Headless"
}

// controlAsks: a made-up control of either kind, the special answer's (at outlook.com) or the hotmail.com one.
func controlAsks(a evAsk) bool { return evMadeUp(a.email) || evMadeUpHotmail(a.email) }

// hotmailControlAsks: the made-up control of the "safe" answers at hotmail.com only.
func hotmailControlAsks(a evAsk) bool { return evMadeUpHotmail(a.email) }

// specialControlAsks: the made-up control of the special answer only (at outlook.com).
func specialControlAsks(a evAsk) bool { return evMadeUp(a.email) }

func emailsOf(asks []evAsk) []string {
	out := make([]string, len(asks))
	for i, a := range asks {
		out[i] = a.email
	}
	return out
}

// mostInAMinute is the most of these asks that started within any rolling minute.
func mostInAMinute(asks []evAsk) int {
	most := 0
	for i := range asks {
		within := 0
		for j := range asks {
			if !asks[j].at.Before(asks[i].at) && asks[j].at.Before(asks[i].at.Add(time.Minute)) {
				within++
			}
		}
		most = max(most, within)
	}
	return most
}

func mailFile(prefix string, domainName string, from, n int) []string {
	out := make([]string, n)
	for i := range out {
		out[i] = fmt.Sprintf("%s%d@%s", prefix, from+i, domainName)
	}
	return out
}

func (b *evBed) untilFinished(jobID string, passes int) {
	b.t.Helper()
	b.run(passes, 5*time.Second, func() bool { return b.job(jobID).State == domain.EmailValidationJobFinished })
	require.Equal(b.t, domain.EmailValidationJobFinished, b.job(jobID).State, "%+v\n%s", b.job(jobID).Counts(), b.log.text())
}

// ---- section 2: the way of a person -------------------------------------------------------------------

// Both ways on "browser" (the setting missing, empty, or all switches off): every request and every result is
// exactly as before: the browser lane, the headless method, the header of the web lane.
func TestMailServerWay_BothOnBrowserIsAsBefore(t *testing.T) {
	for name, mail := range map[string]*domain.EmailValidationMicrosoftMailServer{
		"missing": nil, "empty": {}, "text and pace only": {SpecialAnswerText: "belong to multiple regions", ChecksPerMinute: 4},
	} {
		t.Run(name, func(t *testing.T) {
			settings := evBrowserSettings()
			settings.MicrosoftMailServer = mail
			b := newEvBed(t, "UTC", settings)
			res := b.upload("browser", "msbrowser1@hotmail.com", "msbrowser2@outlook.com", "msbrowser3@live.com")
			b.untilFinished(res.JobID, 400)
			for _, email := range []string{"msbrowser1@hotmail.com", "msbrowser2@outlook.com", "msbrowser3@live.com"} {
				d := b.detail(res.JobID, email)
				assert.Equal(t, domain.EmailValidationLaneWeb, d.Lane, email)
				assert.Equal(t, domain.EmailValidationRowPassed, d.State, email)
			}
			assert.Len(t, b.asked(byBrowser), 3)
			assert.Empty(t, b.asked(byMailServer))
			assert.Equal(t, 3, webAsks(b), "all three through the web lane")
			gate := b.laneGate()
			assert.False(t, gate.Mail.Stopped)
			assert.Zero(t, gate.Mail.AOf+gate.Mail.BOf, "the mail lane saw nothing")
		})
	}
}

// hotmail.com by mail server with the others on the browser, and the other way round.
func TestMailServerWay_EachDomainGroupGoesItsOwnWay(t *testing.T) {
	t.Run("hotmail.com by mail server, the others by browser", func(t *testing.T) {
		b := newEvBed(t, "UTC", evMailSettings(true, false, 2))
		res := b.upload("hotmail", "mmsafe1@hotmail.com", "msbrowser1@outlook.com", "msbrowser2@hotmail.com.au", "msbrowser3@msn.com")
		b.untilFinished(res.JobID, 600)

		hot := b.detail(res.JobID, "mmsafe1@hotmail.com")
		assert.Equal(t, domain.EmailValidationLaneMicrosoftMail, hot.Lane)
		assert.Equal(t, domain.EmailValidationGroupMicrosoft, hot.Group, "the provider group stays: reports and figures change nothing")
		assert.Equal(t, domain.EmailValidationResultSafe, hot.Result)
		for _, other := range []string{"msbrowser1@outlook.com", "msbrowser2@hotmail.com.au", "msbrowser3@msn.com"} {
			d := b.detail(res.JobID, other)
			assert.Equal(t, domain.EmailValidationLaneWeb, d.Lane, other)
			assert.Equal(t, domain.EmailValidationGroupMicrosoft, d.Group, other)
		}
		mail := b.asked(byMailServer)
		require.Len(t, mail, 1)
		assert.Equal(t, "mmsafe1@hotmail.com", mail[0].email)
		assert.Equal(t, "Smtp", mail[0].yahoo, "both methods are always named")
		assert.Equal(t, []string{"msbrowser1@outlook.com", "msbrowser2@hotmail.com.au", "msbrowser3@msn.com"}, emailsOf(b.asked(byBrowser)))
		counts := b.job(res.JobID).Counts()
		assert.Equal(t, 4, counts.PassedSafe, "%+v", counts)
	})
	t.Run("every other Microsoft domain by mail server, hotmail.com by browser", func(t *testing.T) {
		b := newEvBed(t, "UTC", evMailSettings(false, true, 2))
		// The special answer is read only after the made-up control was asked and refused (once, at outlook.com, for all the others). A plain
		// safe at these names is read as "accepts every address" (round 3, C9), so the four are the real mailboxes' special answer.
		res := b.upload("others", "msbrowser1@hotmail.com", "mmspecial1@outlook.com", "mmspecial2@live.com", "mmspecial3@hotmail.com.au", "mmspecial4@msn.com")
		b.untilFinished(res.JobID, 800)
		assert.Equal(t, domain.EmailValidationLaneWeb, b.detail(res.JobID, "msbrowser1@hotmail.com").Lane)
		for _, other := range []string{"mmspecial1@outlook.com", "mmspecial2@live.com", "mmspecial3@hotmail.com.au", "mmspecial4@msn.com"} {
			d := b.detail(res.JobID, other)
			assert.Equal(t, domain.EmailValidationLaneMicrosoftMail, d.Lane, other)
			assert.Equal(t, domain.EmailValidationResultSafe, d.Result, other)
		}
		// The four, and the first of them once more: its special answer waited for the made-up control (asked and refused), and was asked again.
		assert.Equal(t, []string{"mmspecial1@outlook.com", "mmspecial1@outlook.com", "mmspecial2@live.com", "mmspecial3@hotmail.com.au", "mmspecial4@msn.com"}, emailsOf(b.asked(byMailServer)))
		assert.Equal(t, []string{"msbrowser1@hotmail.com"}, emailsOf(b.asked(byBrowser)))
	})
}

// The request of the mail-server lane is exactly reacher.SMTPMethods(): both families by SMTP, no header of the
// web lane, and the answer is judged against SMTP (a browser answer to it is the fault that stops the worker).
func TestMailServerWay_TheRequestIsPlainSMTP(t *testing.T) {
	b := newEvBed(t, "UTC", evMailSettings(true, false, 2))
	res := b.upload("request", "mmsafe1@hotmail.com")
	b.untilFinished(res.JobID, 100)
	asks := b.asked(byMailServer)
	require.Len(t, asks, 1)
	assert.Equal(t, evAsk{email: "mmsafe1@hotmail.com", at: asks[0].at, lane: "", hotmail: "Smtp", yahoo: "Smtp"}, asks[0])
	b.probe.mu.Lock()
	assert.Empty(t, b.probe.headers.Get("X-Probe-Lane"))
	b.probe.mu.Unlock()
}

// The mail-server lane takes the port-25 slot (one at a time, 4 a minute between everybody) under a pace key
// of its own; the browser and the mail server run side by side, each at its own speed.
func TestMailServerWay_TheSameSlotAndItsOwnPace(t *testing.T) {
	b := newEvBed(t, "UTC", evMailSettings(true, false, 3))
	hotmail := mailFile("mmsafe", "hotmail.com", 1, 12)
	outlook := mailFile("msbrowser", "outlook.com", 1, 12)
	gmail := mailFile("safe", "gmail.com", 1, 6)
	res := b.upload("paces", append(append(append([]string{}, hotmail...), outlook...), gmail...)...)
	b.untilFinished(res.JobID, 4000)

	mail, web := b.asked(byMailServer), b.asked(byBrowser)
	require.Len(t, mail, 12)
	require.Len(t, web, 12)
	assert.LessOrEqual(t, mostInAMinute(mail), 3, "the mail server is asked at its own pace, 3 a minute")
	assert.Equal(t, 3, mostInAMinute(mail), "and it does run at that pace, not slower")
	assert.LessOrEqual(t, mostInAMinute(web), 2, "the browser keeps the group's pace of 2 a minute")
	assert.Equal(t, 2, mostInAMinute(web))
	// Side by side: some browser check started within the minute of a mail-server check.
	together := false
	for _, m := range mail {
		for _, w := range web {
			if d := w.at.Sub(m.at); d > -time.Minute && d < time.Minute {
				together = true
			}
		}
	}
	assert.True(t, together, "both ran in the same minutes")
	// One slot: never two checks at once, and the port-25 lane's 4 a minute holds for gmail and the mail server together.
	assert.Equal(t, int32(1), atomic.LoadInt32(&b.probe.maxLive), "one at a time")
	port25 := b.asked(func(a evAsk) bool { return a.lane == "" && !controlAsks(a) })
	assert.LessOrEqual(t, mostInAMinute(port25), 4, "the 4 a minute are shared")

	// The pace table: the mail server's starts are under its own key in the port-25 slot.
	rows, err := b.db.Query(`SELECT provider_group, lane, COUNT(*) FROM email_validation_pace_starts GROUP BY 1, 2 ORDER BY 1, 2`)
	require.NoError(t, err)
	defer rows.Close()
	got := map[string]int{}
	for rows.Next() {
		var group, lane string
		var n int
		require.NoError(t, rows.Scan(&group, &lane, &n))
		got[group+"/"+lane] = n
	}
	assert.Equal(t, 12, got["microsoft_mail/port25"], "%v", got)
	assert.Equal(t, 12, got["microsoft/web"], "%v", got)
	assert.Equal(t, 6, got["gmail/port25"], "%v", got)
}

// checks_per_minute 1 to 4 (to 16, see the test below) is the pace; an out-of-range value stored anyway runs at 2, never without a limit.
func TestMailServerWay_ThePaceIsTheSettingAndABadOneReadsAsTwo(t *testing.T) {
	for pace, want := range map[int]int{1: 1, 2: 2, 3: 3, 4: 4, 0: 2, 17: 2, -3: 2} {
		t.Run(fmt.Sprintf("%d", pace), func(t *testing.T) {
			b := newEvBed(t, "UTC", evMailSettings(true, false, pace))
			res := b.upload("pace", mailFile("mmsafe", "hotmail.com", 1, 16)...)
			b.untilFinished(res.JobID, 3000)
			mail := b.asked(byMailServer)
			require.Len(t, mail, 16)
			assert.Equal(t, want, mostInAMinute(mail), "pace %d", pace)
		})
	}
}

// When the setting changes, the people who wait move to the other lane and keep their tries and their place.
func TestMailServerWay_APersonMovesLaneWhenTheSettingChangesAndKeepsTriesAndPlace(t *testing.T) {
	b := newEvBed(t, "UTC", evBrowserSettings())
	require.NoError(t, b.repo.RecordCanary(b.ctx, evWS, b.clock.Now(), true))
	// The day's cap is spent, so the people are staged and sent on to their lane but nobody is asked.
	b.mailSettings().DailyCap = 1
	_, err := b.db.Exec(`INSERT INTO email_validation_state (id, day, probes_today) VALUES (1, $1, 5) ON CONFLICT (id) DO UPDATE SET day = $1, probes_today = 5`, b.clock.Now().Format("2006-01-02"))
	require.NoError(t, err)
	emails := append(mailFile("mmsafe", "hotmail.com", 1, 5), "mmspecial1@outlook.com", "mmspecial2@live.com") // round 3, C9: a plain safe at these is not a safe
	res := b.upload("move", emails...)
	b.run(4, time.Second, nil)
	for _, email := range emails {
		require.Equal(t, domain.EmailValidationLaneWeb, b.detail(res.JobID, email).Lane, email)
	}
	// One of them already had its first check without an answer: it waits for its second, 30 hours away.
	retryAt := b.clock.Now().Add(30 * time.Hour)
	_, err = b.db.Exec(`UPDATE email_validation_rows SET state = 'retry', attempts = 1, retry_at = $2 WHERE job_id = $1 AND email = 'mmsafe2@hotmail.com'`, res.JobID, retryAt)
	require.NoError(t, err)
	_, err = b.db.Exec(`UPDATE email_validation_jobs SET n_waiting = n_waiting - 1, n_retry = n_retry + 1, pending_groups = pending_groups WHERE id = $1`, res.JobID)
	require.NoError(t, err)
	before := map[string]rowDetail{}
	for _, email := range emails {
		before[email] = b.detail(res.JobID, email)
	}

	check := func(hotmailLane, otherLane string, retryBy time.Duration) {
		t.Helper()
		for _, email := range emails {
			d, was := b.detail(res.JobID, email), before[email]
			want := otherLane
			if strings.HasSuffix(email, "@hotmail.com") {
				want = hotmailLane
			}
			assert.Equal(t, want, d.Lane, email)
			assert.Equal(t, was.ID, d.ID, "the same row: %s", email)
			assert.Equal(t, was.Number, d.Number, "its place in the file: %s", email)
			assert.Equal(t, was.State, d.State, email)
			assert.Equal(t, was.Attempts, d.Attempts, "its tries: %s", email)
			assert.Equal(t, domain.EmailValidationGroupMicrosoft, d.Group, email)
		}
		retry := b.detail(res.JobID, "mmsafe2@hotmail.com")
		require.NotNil(t, retry.RetryAt)
		assert.LessOrEqual(t, retry.RetryAt.Sub(b.clock.Now()), retryBy, "a second check planned for later comes in the lane's own wait")
	}

	b.setMail(true, false, 2)
	b.run(2, time.Second, nil)
	check(domain.EmailValidationLaneMicrosoftMail, domain.EmailValidationLaneWeb, 12*time.Hour)

	b.setMail(true, true, 2)
	b.run(2, time.Second, nil)
	check(domain.EmailValidationLaneMicrosoftMail, domain.EmailValidationLaneMicrosoftMail, 12*time.Hour)

	b.setMail(false, true, 2)
	b.run(2, time.Second, nil)
	check(domain.EmailValidationLaneWeb, domain.EmailValidationLaneMicrosoftMail, 12*time.Hour)

	b.mailSettings().MicrosoftMailServer = nil
	b.run(2, time.Second, nil)
	check(domain.EmailValidationLaneWeb, domain.EmailValidationLaneWeb, 12*time.Hour)

	// And the order of asking after a move is the file's: the people of the lane they were moved to are
	// asked in the order they were in, from the start.
	b.setMail(true, true, 4)
	b.mailSettings().DailyCap = 0
	b.clock.Advance(31 * time.Hour)
	b.hotmailControlGood() // 31 hours later the made-up control at hotmail.com is old; it was asked again meanwhile
	b.untilFinished(res.JobID, 600)
	asked := emailsOf(b.asked(byMailServer))
	order := make([]string, 0, len(asked))
	for _, e := range asked {
		if e != "mmsafe2@hotmail.com" && !slices.Contains(order, e) { // its second check comes behind the first checks; a special answer is asked again after its control
			order = append(order, e)
		}
	}
	want := make([]string, 0, len(emails))
	for _, e := range emails {
		if e != "mmsafe2@hotmail.com" {
			want = append(want, e)
		}
	}
	assert.Equal(t, want, order, "file order kept across the moves")
	second := slices.Index(asked, "mmsafe2@hotmail.com")
	assert.GreaterOrEqual(t, second, 5, "the second check comes behind five first checks, as in the browser lane")
	counts := b.job(res.JobID).Counts()
	assert.Equal(t, len(emails), counts.PassedSafe, "%+v", counts)
}
