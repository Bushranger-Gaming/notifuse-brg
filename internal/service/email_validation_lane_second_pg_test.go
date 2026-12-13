package service_test

// Fix round 2 of the Microsoft lane that goes on by itself. The owner's decision of 13 December 2026:
// "Stop them too when Microsoft stays silent; count them." A second check of the Microsoft lane is
// recorded in its window like a first one, answered or not, and can stop the lane with the same rest;
// it is stored as a second check, so it is no proof for the rule that second checks wait until 5 first
// checks were made. Real PostgreSQL, the worker with its clock set, the checker a local server.

import (
	"fmt"
	"testing"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// secondChecksOnly asks every one of the people once, none of them answers, and leaves the lane as a
// resume leaves it: running, only the checks after this moment count in the windows, nobody is left to
// be asked a first time and every second check is due. Nothing but second checks is left.
func secondChecksOnly(t *testing.T, silent []string) (*evBed, *domain.EmailValidationStageResult) {
	t.Helper()
	b := microsoftRestBed(t)
	settings := b.ws.Integrations[0].EmailValidationSettings
	// Without this the first checks would stop the lane themselves: more than 5 of them without an answer.
	settings.WebStopMax = domain.EmailValidationMaxWebStop
	res := b.upload("asked once", silent...)
	b.untilAllRetry(res.JobID, silent)
	require.False(t, b.laneGate().WebStopped, "the first checks stop nothing")
	settings.WebStopMax = 0 // the default again: more than 5
	b.exec(`UPDATE email_validation_state SET web_since_check_id = (SELECT COALESCE(MAX(id), 0) FROM email_validation_lane_checks)`)
	b.exec(`UPDATE email_validation_rows SET retry_at = $1 WHERE state = 'retry'`, b.clock.Now())
	return b, res
}

// secondChecksOf is how many second checks (and how many of them were answered) the lane has stored.
func secondChecksOf(b *evBed) (second, answered int) {
	b.t.Helper()
	require.NoError(b.t, b.db.QueryRow(`SELECT COUNT(*) FILTER (WHERE second), COUNT(*) FILTER (WHERE second AND answered) FROM email_validation_lane_checks`).Scan(&second, &answered))
	return second, answered
}

func stillRetrying(t *testing.T, b *evBed, jobID string, emails []string, due time.Time) {
	t.Helper()
	for _, email := range emails {
		state, attempts, _, retryAt, _ := b.rowRaw(jobID, email)
		assert.Equal(t, domain.EmailValidationRowRetry, state, "still waiting, with its chance: %s", email)
		assert.Equal(t, 1, attempts, email)
		require.NotNil(t, retryAt, email)
		if !due.IsZero() {
			assert.Equal(t, due.Unix(), retryAt.Unix(), "behind the rest: %s", email)
		}
	}
}

func usedUp(t *testing.T, b *evBed, jobID string, emails []string) {
	t.Helper()
	for _, email := range emails {
		state := b.rowState(jobID, email).State
		assert.NotEqual(t, domain.EmailValidationRowRetry, state, "its second check is used: %s", email)
		assert.NotEqual(t, domain.EmailValidationRowWaiting, state, email)
		assert.Equal(t, 2, b.probe.askedFor(email), email)
	}
}

// Only second checks are left and Microsoft is silent: the lane stops after the 6th silent one, rests
// 12 hours, and the others keep their second check. After the rest the second checks go again (no first
// check is due) and stop the lane again if Microsoft is still silent: 24 hours.
func TestLaneRest_OnlySecondChecksLeftAndSilentStopTheLaneAndItRests(t *testing.T) {
	silent := msSilent(1, 14)
	b, res := secondChecksOnly(t, silent)
	asked := webAsks(b)

	b.run(60, 31*time.Second, func() bool { return b.laneGate().WebStopped })
	gate := b.laneGate()
	require.True(t, gate.WebStopped, "the sixth second check without an answer stops the lane: %s", b.log.text())
	assert.Equal(t, 6, webAsks(b)-asked, "exactly six second checks, not one every 3 minutes until everybody has used up the chance")
	assert.Equal(t, 6, gate.WebStoppedSilent)
	assert.Equal(t, 6, gate.WebStoppedOf)
	assert.Equal(t, 12, gate.WebRestHours)
	require.NotNil(t, gate.WebRestUntil)
	rest := *gate.WebRestUntil
	assert.Equal(t, gate.WebStoppedAt.Add(12*time.Hour).Unix(), rest.Unix())
	second, answered := secondChecksOf(b)
	assert.Equal(t, 6, second, "all six are stored as second checks")
	assert.Zero(t, answered)
	usedUp(t, b, res.JobID, silent[:6])
	for _, email := range silent[6:] {
		assert.Equal(t, 1, b.probe.askedFor(email), "not asked yet: %s", email)
	}
	stillRetrying(t, b, res.JobID, silent[6:], rest.Add(domain.EmailValidationLaneRetryAfterRest))

	// Nothing is asked during the rest, nor in the two hours after it.
	b.runTo(rest.Add(-time.Minute))
	assert.Equal(t, asked+6, webAsks(b), "nothing is asked during the rest")
	b.clock.t = rest
	b.worker.ProcessWorkspace(b.ctx, b.ws)
	require.False(t, b.laneGate().WebStopped, "it goes on by itself")
	b.runTo(rest.Add(domain.EmailValidationLaneRetryAfterRest - time.Minute))
	assert.Equal(t, asked+6, webAsks(b), "the second checks wait 2 hours after the rest")
	stillRetrying(t, b, res.JobID, silent[6:], rest.Add(domain.EmailValidationLaneRetryAfterRest))

	// Then they go again, because no first check is due, and they stop the lane again: twice as long.
	b.run(60, 31*time.Second, func() bool { return b.laneGate().WebStopped })
	gate = b.laneGate()
	require.True(t, gate.WebStopped, "Microsoft is still silent: %s", b.log.text())
	assert.Equal(t, asked+12, webAsks(b), "six more second checks")
	assert.Equal(t, 24, gate.WebRestHours, "the next rest is twice as long")
	usedUp(t, b, res.JobID, silent[:12])
	stillRetrying(t, b, res.JobID, silent[12:], gate.WebRestUntil.Add(domain.EmailValidationLaneRetryAfterRest))
	assert.Equal(t, domain.EmailValidationJobRunning, b.job(res.JobID).State, "the job stays open for the two who wait")
}

// Second checks that get answers don't stop the lane, whatever their number; the ones that do not answer
// stop it from the sixth one on, however many answered between them.
func TestLaneRest_AnsweredSecondChecksDoNotStopTheLaneAndSilentOnesDo(t *testing.T) {
	silent := msSilent(1, 14)
	stubborn := func(n int) map[string]bool {
		out := map[string]bool{}
		for i := 0; i < n; i++ {
			out[silent[2*i]] = true // every other one: answered checks lie between the silent ones
		}
		return out
	}
	answerAfterTheFirst := func(b *evBed, stays map[string]bool) {
		// The first ask of everybody is silent (done already); a second ask is answered, but for the ones that stay silent.
		// The probe calls this with its lock held, after it has written the ask down.
		b.probe.kind = func(email string) string {
			n := 0
			for _, a := range b.probe.asked {
				if a.email == email {
					n++
				}
			}
			if n >= 2 && !stays[email] {
				return "msbrowser"
			}
			return ""
		}
	}

	t.Run("all answered, and five that stay silent: nothing stops", func(t *testing.T) {
		stays := stubborn(5)
		b, res := secondChecksOnly(t, silent)
		answerAfterTheFirst(b, stays)
		b.run(80, 31*time.Second, func() bool { return b.job(res.JobID).State == domain.EmailValidationJobFinished })
		require.Equal(t, domain.EmailValidationJobFinished, b.job(res.JobID).State, "%s", b.log.text())
		assert.False(t, b.laneGate().WebStopped, "five without an answer are not more than five")
		second, answered := secondChecksOf(b)
		assert.Equal(t, 14, second)
		assert.Equal(t, 9, answered, "the answered ones are recorded as answered")
		gate := b.laneGate()
		assert.Equal(t, 14, gate.WebSecondAsked)
		assert.Equal(t, 9, gate.WebSecondAnswered)
		assert.Equal(t, 5, gate.WebASilent)
		for _, email := range silent {
			_, _, _, _, code := b.rowRaw(res.JobID, email)
			assert.Equal(t, domain.EmailValidationRowPassed, b.rowState(res.JobID, email).State, "the policy adds it, or it passed: %s", email)
			if stays[email] {
				assert.Equal(t, domain.EmailValidationReasonNotChecked, code, "no answer twice: ended by the policy, added as not checked: %s", email)
				continue
			}
			assert.NotEqual(t, domain.EmailValidationReasonNotChecked, code, "answered: %s", email)
		}
	})

	t.Run("six that stay silent stop it, with the answered ones between them", func(t *testing.T) {
		stays := stubborn(6)
		b, res := secondChecksOnly(t, silent)
		answerAfterTheFirst(b, stays)
		asked := webAsks(b)
		b.run(80, 31*time.Second, func() bool { return b.laneGate().WebStopped })
		gate := b.laneGate()
		require.True(t, gate.WebStopped, "%s", b.log.text())
		assert.Equal(t, 11, webAsks(b)-asked, "stopped by the sixth silent one, the 11th second check")
		assert.Equal(t, 6, gate.WebStoppedSilent)
		assert.Equal(t, 11, gate.WebStoppedOf)
		second, answered := secondChecksOf(b)
		assert.Equal(t, 11, second)
		assert.Equal(t, 5, answered)
		stillRetrying(t, b, res.JobID, silent[11:], gate.WebRestUntil.Add(domain.EmailValidationLaneRetryAfterRest))
	})
}

// First and second checks are one count: 3 first checks without an answer, then 3 second ones, are 6.
func TestLaneRest_FirstAndSecondChecksAddUpToOneLimit(t *testing.T) {
	b := microsoftRestBed(t)
	silent := msSilent(1, 3)
	res := b.upload("asked once", silent...)
	b.untilAllRetry(res.JobID, silent)
	require.False(t, b.laneGate().WebStopped)
	assert.Equal(t, 3, b.laneGate().WebASilent)
	b.exec(`UPDATE email_validation_rows SET retry_at = $1 WHERE state = 'retry'`, b.clock.Now())
	asked := webAsks(b)
	for i := 0; i < 40 && !b.laneGate().WebStopped; i++ {
		b.worker.ProcessWorkspace(b.ctx, b.ws)
		if !b.laneGate().WebStopped {
			assert.Less(t, webAsks(b)-asked, 3, "two second checks make five: no stop yet")
		}
		b.clock.Advance(31 * time.Second)
	}
	gate := b.laneGate()
	require.True(t, gate.WebStopped, "%s", b.log.text())
	assert.Equal(t, 3, webAsks(b)-asked, "the third second check is the sixth without an answer")
	assert.Equal(t, 6, gate.WebStoppedSilent)
	assert.Equal(t, 6, gate.WebStoppedOf)
	assert.Equal(t, 12, gate.WebRestHours)
}

// Second checks are no proof that Microsoft answers again: 5 of them in the last 2 hours do not let a
// second check go while a first check is due, and 5 first checks do. The repository's claim and its
// HasProbeWork say the same.
func TestLaneRest_SecondChecksAreNoProofForSecondChecks(t *testing.T) {
	b := microsoftRestBed(t)
	silent, fresh := msSilent(1, 5), msFine(1, 8)
	first := b.upload("asked before", silent...)
	b.untilAllRetry(first.JobID, silent)
	// The people never asked are waiting for a first check (their rules stage is done), the lane is not asked meanwhile.
	pauseMicrosoft(b, true)
	b.upload("never asked", fresh...)
	b.run(3, 31*time.Second, nil)
	pauseMicrosoft(b, false)
	b.exec(`UPDATE email_validation_rows SET retry_at = $1 WHERE state = 'retry'`, b.clock.Now().Add(-time.Minute))
	b.exec(`DELETE FROM email_validation_lane_checks`)

	claim := func() string {
		var email string
		_, err := b.repo.ProcessNextProbe(b.ctx, evWS, b.clock.Now(), domain.EmailValidationLaneWeb, nil,
			func(row domain.EmailValidationClaimedRow) (domain.EmailValidationDecision, error) {
				email = row.Email
				return domain.EmailValidationDecision{LastError: "left as it was"}, nil
			})
		require.NoError(t, err)
		return email
	}
	limits := domain.EmailValidationLaneLimits{A: domain.EmailValidationMaxWebStop, B: domain.EmailValidationMaxWebStop}
	record := func(second bool) {
		_, err := b.repo.RecordLaneCheck(b.ctx, evWS, domain.EmailValidationLaneWeb, domain.EmailValidationLaneWindowA, b.clock.Now().Add(-90*time.Minute), true, second, limits)
		require.NoError(t, err)
	}
	for i := 0; i < domain.EmailValidationLaneRetryProofChecks; i++ {
		record(true)
	}
	assert.Equal(t, fresh[0], claim(), "five second checks in the last two hours are no proof: a first check goes first")
	has, err := b.repo.HasProbeWork(b.ctx, evWS, b.clock.Now(), domain.EmailValidationLaneWeb, nil)
	require.NoError(t, err)
	assert.True(t, has)
	// The same number of first checks is the proof.
	b.exec(`DELETE FROM email_validation_lane_checks`)
	for i := 0; i < domain.EmailValidationLaneRetryProofChecks; i++ {
		record(false)
	}
	assert.Contains(t, silent, claim(), "five first checks are")
	// Four first checks and any number of second checks are not.
	b.exec(`DELETE FROM email_validation_lane_checks`)
	for i := 0; i < domain.EmailValidationLaneRetryProofChecks-1; i++ {
		record(false)
	}
	for i := 0; i < 10; i++ {
		record(true)
	}
	assert.NotContains(t, silent, claim(), "four first checks and ten second ones are not enough")
}

// What lets the second checks go is an answer, not a question: at outlook.com the stop allows 15 silent
// checks of 30, so five silent first checks must not open the door to everybody's last chance. The same for
// the mail-server lane of Microsoft (ms_mail), which has second checks too.
func TestLaneRest_SilentFirstChecksAreNoProof(t *testing.T) {
	for _, lane := range []string{domain.EmailValidationLaneWeb, domain.EmailValidationLaneMicrosoftMail} {
		t.Run(lane, func(t *testing.T) {
			var b *evBed
			var silent, fresh []string
			if lane == domain.EmailValidationLaneWeb {
				b = microsoftRestBed(t)
				silent, fresh = []string{"msnoanswer1@outlook.com", "msnoanswer2@outlook.com"}, []string{"msbrowser1@outlook.com", "msbrowser2@outlook.com"}
			} else {
				b = mailRestBed(t)
				silent, fresh = []string{"msnoanswer1@hotmail.com", "msnoanswer2@hotmail.com"}, []string{"mmsafe1@hotmail.com", "mmsafe2@hotmail.com"}
			}
			first := b.upload("asked before", silent...)
			b.untilAllRetry(first.JobID, silent)
			pauseMicrosoft(b, true)
			second := b.upload("never asked", fresh...)
			b.run(3, 31*time.Second, nil)
			require.Equal(t, lane, b.laneOfRow(first.JobID, silent[0]), "the lane under test")
			require.Equal(t, lane, b.laneOfRow(second.JobID, fresh[0]), "the lane under test")
			pauseMicrosoft(b, false)
			b.exec(`UPDATE email_validation_rows SET retry_at = $1 WHERE state = 'retry'`, b.clock.Now().Add(-time.Minute))
			b.exec(`DELETE FROM email_validation_lane_checks`)

			claim := func() string {
				var email string
				_, err := b.repo.ProcessNextProbe(b.ctx, evWS, b.clock.Now(), lane, nil,
					func(row domain.EmailValidationClaimedRow) (domain.EmailValidationDecision, error) {
						email = row.Email
						return domain.EmailValidationDecision{LastError: "left as it was"}, nil
					})
				require.NoError(t, err)
				return email
			}
			record := func(answered bool) {
				for i := 0; i < domain.EmailValidationLaneRetryProofChecks; i++ {
					res, err := b.repo.RecordLaneCheck(b.ctx, evWS, lane, domain.EmailValidationLaneWindowB, b.clock.Now().Add(-30*time.Minute), answered, false,
						domain.EmailValidationLaneLimits{A: 5, B: 15})
					require.NoError(t, err)
					require.False(t, res.Stopped)
				}
			}
			record(false)
			assert.Contains(t, fresh, claim(), "five silent first checks: the second ones still wait for first ones")
			record(true)
			assert.Contains(t, silent, claim(), "five answered ones: they may go")
		})
	}
}

func TestLaneRest_TheSecondCheckStaysAFlagOnTheStoredCheck(t *testing.T) {
	b := microsoftRestBed(t)
	for _, second := range []bool{false, true} {
		_, err := b.repo.RecordLaneCheck(b.ctx, evWS, domain.EmailValidationLaneWeb, domain.EmailValidationLaneWindowB, b.clock.Now(), false, second,
			domain.EmailValidationLaneLimits{A: 5, B: 15})
		require.NoError(t, err)
	}
	var got string
	require.NoError(t, b.db.QueryRow(`SELECT string_agg(second::text || '/' || lane_window, ',' ORDER BY id) FROM email_validation_lane_checks`).Scan(&got))
	assert.Equal(t, fmt.Sprintf("%t/b,%t/b", false, true), got)
}
