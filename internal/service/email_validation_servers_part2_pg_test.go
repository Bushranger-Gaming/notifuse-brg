package service_test

// Part 2 of several checker servers: a refusal outlives the worker (a real case of the day-1 script, 13 Dec: killed passes lost the refusals they
// held, the same four people were asked first again by every pass and it looked like a spell), how often a person was asked per server, and what a
// stop for refusals says about the people it came from.

import (
	"fmt"
	"testing"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/service"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A refusal is stored before anything else is asked of it (the state, the server and the wait are in
// the database the moment the answer is decided), and a worker killed and started again asks the next
// person, not the same one.
func TestServers_ARefusalOutlivesTheWorker(t *testing.T) {
	b := newMailBed(t, 2)
	b.mailSettings().MicrosoftMailServer.RefusalsInARow = 3
	// Server 2 refuses one person; everybody else it answers as the address says.
	b.answers(2, dualAnswers("mmrefused"))
	job := b.upload("refused once", append([]string{"dual1@hotmail.com"}, mailFile("mmsafe", "hotmail.com", 1, 5)...)...)
	b.runOn([]int{2}, 200, 20*time.Second, func() bool {
		return b.facts(job.JobID, "dual1@hotmail.com").Reason == domain.EmailValidationReasonMSInvalidWaiting
	})
	f := b.facts(job.JobID, "dual1@hotmail.com")
	require.Equal(t, domain.EmailValidationReasonMSInvalidWaiting, f.Reason, "the refusal waits for a good answer\n%s", b.log.text())
	require.Equal(t, domain.EmailValidationRowWaiting, f.State)
	require.Equal(t, 2, f.Server, "the wait belongs to the server whose answer it waits for")
	require.NotNil(t, f.RetryAt)
	require.Equal(t, 1, b.gateOf(2).MailInvalidStreak, "the count is in the database, not in the worker")

	// Killed and started again: nothing but the database is kept.
	b.worker = service.NewEmailValidationWorker(b.svc, b.checker, b.importer, b.log)
	assert.Equal(t, 1, b.gateOf(2).MailInvalidStreak, "the state survived the restart")
	askedBefore := len(b.asksOf(2))
	require.Greater(t, askedBefore, 0)
	// The others are decided (the refused person's own second check is ask_again_hours out: the job
	// itself waits for it, and no pass asks her again before that).
	b.runOn([]int{2}, 200, 20*time.Second, func() bool {
		return b.count(`SELECT COUNT(*) FROM email_validation_rows WHERE job_id = $1 AND state IN ('waiting', 'retry', 'staged')`, job.JobID) <= 1
	})
	assert.LessOrEqual(t, b.count(`SELECT COUNT(*) FROM email_validation_rows WHERE job_id = $1 AND state IN ('waiting', 'retry', 'staged')`, job.JobID), 1,
		"everybody but the refused person is decided\n%s", b.log.text())
	count := 0
	for _, a := range b.asksOf(2) {
		if a.email == "dual1@hotmail.com" {
			count++
		}
	}
	assert.Equal(t, 1, count, "the person whose refusal waits for a confirmation is not asked first again by every pass")
	assert.Greater(t, len(b.asksOf(2)), askedBefore, "the next person was asked")
}

// A worker killed between the checker's answer and the commit of the row's decision loses the count
// with the row, never keeps it without the row: a count without its row makes a stop out of nobody
// (the refusal's count and the row's decision are ONE transaction). What is lost: everything of that
// answer — the row's wait and the streak — and the person is asked again, using no try.
func TestServers_AKillBetweenTheAnswerAndTheCommitLosesTheCountWithTheRow(t *testing.T) {
	b := newMailBed(t, 2)
	b.mailSettings().MicrosoftMailServer.RefusalsInARow = 5
	// The streak builds from the answers themselves: four refusals, each with its row, then the
	// fifth whose decision write is lost, as a kill between the answer and the commit would lose it.
	b.mailSettings().MicrosoftMailServer.RefusalsInARow = 5
	b.exec(`CREATE OR REPLACE FUNCTION ev_kill_before_commit() RETURNS trigger AS $$
		BEGIN
			IF NEW.email = 'crash@hotmail.com' AND NEW.reason_code = 'ms_invalid_waiting' THEN
				RAISE EXCEPTION 'the decision write is lost';
			END IF;
			RETURN NEW;
		END $$ LANGUAGE plpgsql`)
	b.exec(`CREATE TRIGGER ev_crash BEFORE UPDATE ON email_validation_rows FOR EACH ROW EXECUTE FUNCTION ev_kill_before_commit()`)
	b.answers(2, func(email string) string {
		if email == domain.EmailValidationTestAddress || evMadeUp(email) || evMadeUpHotmail(email) {
			return ""
		}
		return "mmrefused"
	})
	// The person whose decision write is lost comes last in the file: a pass that claims her and
	// fails claims nobody else (one row a pass), so the four before her are refused first.
	job := b.upload("the answer that never lands", append(refusedFile(1, 4), "crash@hotmail.com")...)
	askedCrash := func() int {
		n := 0
		for _, a := range b.asksOf(2) {
			if a.email == "crash@hotmail.com" {
				n++
			}
		}
		return n
	}
	b.runOn([]int{2}, 100, 20*time.Second, func() bool { return askedCrash() >= 1 })
	require.GreaterOrEqual(t, askedCrash(), 1, "the fifth refusal was asked and its decision write lost\n%s", b.log.text())
	assert.NotContains(t, b.log.text(), "stopped the Microsoft mail-server lane",
		"a stop lost with its transaction is never announced")
	f := b.facts(job.JobID, "crash@hotmail.com")
	assert.NotEqual(t, domain.EmailValidationReasonMSInvalidWaiting, f.Reason,
		"the row's wait was lost with the decision, so the count did not run ahead of it")
	assert.Equal(t, 4, b.gateOf(2).MailInvalidStreak,
		"the streak counts only refusals whose row was written: no stop out of nobody")
	assert.False(t, b.gateOf(2).Mail.Stopped, "four refusals with rows, not five")
	var asked string
	require.NoError(t, b.db.QueryRow(`SELECT asked::text FROM email_validation_rows WHERE job_id = $1 AND email = 'crash@hotmail.com'`, job.JobID).Scan(&asked))
	assert.Equal(t, "{}", asked, "an answer whose decision was lost counts nowhere")

	// Without the kill the same refusal lands with its row, and the count reaches its limit with it.
	b.exec(`DROP TRIGGER ev_crash ON email_validation_rows`)
	b.runOn([]int{2}, 100, 20*time.Second, func() bool { return b.gateOf(2).Mail.Stopped })
	assert.True(t, b.gateOf(2).Mail.Stopped, "the fifth refusal, with its row, stopped the lane\n%s", b.log.text())
	f = b.facts(job.JobID, "crash@hotmail.com")
	assert.Equal(t, domain.EmailValidationReasonMSInvalidWaiting, f.Reason, "the refusal that reached the limit waits like the others")
	assert.Zero(t, b.gateOf(2).MailInvalidStreak, "the streak starts over at the stop, as it always did")
	assert.Greater(t, b.gateOf(2).Mail.RefusalPeople, 0, "and the stop says how many people it came from")
}

// How often a person was asked, per server, on the row and in the rows API; a checker that answers
// nothing about a person (a server that is down never uses up a try, R13) counts nowhere.
func TestServers_HowOftenAPersonWasAskedPerServer(t *testing.T) {
	b := newMailBed(t, 2)
	// The first check of one person is asked by server 1 and refused (confirmed by a good answer of
	// server 1); the second check, ask_again_hours later, by server 2.
	b.answers(1, dualAnswers("mmrefused"))
	first := b.upload("first", append([]string{"dual1@hotmail.com"}, mailFile("mmsafe", "hotmail.com", 1, 3)...)...)
	b.only(1)
	b.runAll(first.JobID, 400, 20*time.Second, func() bool {
		return b.facts(first.JobID, "dual1@hotmail.com").Reason == domain.EmailValidationReasonMSInvalidOnce
	})
	require.Equal(t, domain.EmailValidationReasonMSInvalidOnce, b.facts(first.JobID, "dual1@hotmail.com").Reason, "server 1 made its note\n%s", b.log.text())
	f := b.facts(first.JobID, "dual1@hotmail.com")
	require.NotNil(t, f.RetryAt)

	// Server 1 goes off; the note's time comes; server 2 asks the second check.
	b.only(2)
	b.clock.t = f.RetryAt.Add(time.Minute)
	b.runAll(first.JobID, 400, 20*time.Second, b.finished(first.JobID))
	assert.Equal(t, domain.EmailValidationJobFinished, b.job(first.JobID).State, "the second check by server 2 decided it\n%s", b.log.text())

	rows, err := b.repo.ListRows(b.ctx, evWS, first.JobID, 0, 100, nil, nil)
	require.NoError(t, err)
	askedOf := map[string]map[string]int{}
	for _, r := range rows {
		askedOf[r.Email] = r.Asked
	}
	assert.Equal(t, map[string]int{"1": 1, "2": 1}, askedOf["dual1@hotmail.com"], "asked once by each server, in the rows API")
	for _, email := range mailFile("mmsafe", "hotmail.com", 1, 3) {
		assert.Len(t, askedOf[email], 1, "%s was asked by one server", email)
	}
}

// A stop for refusals says how many different people the refusals in a row came from, in its log line
// and on the row the status reads ("3 refusals from 2 people": a spell that kept asking the same few
// is not read as a wide one).
func TestServers_AStopForRefusalsSaysHowManyPeopleTheyCameFrom(t *testing.T) {
	b := newMailBed(t, 2)
	b.mailSettings().MicrosoftMailServer.RefusalsInARow = 3
	// Three refusals in a row, two people: the first person is asked, refused, and (her note made and
	// due) asked again before the others.
	b.answers(2, func(email string) string {
		if email == domain.EmailValidationTestAddress || evMadeUp(email) || evMadeUpHotmail(email) {
			return ""
		}
		return "mmrefused"
	})
	job := b.upload("three refusals", "person1@hotmail.com", "person2@hotmail.com", "person3@hotmail.com", "person4@hotmail.com")
	_ = job
	b.runOn([]int{2}, 400, 20*time.Second, func() bool { return b.gateOf(2).Mail.Stopped })
	require.True(t, b.gateOf(2).Mail.Stopped, "three refusals in a row stopped the lane\n%s", b.log.text())
	people := b.gateOf(2).Mail.RefusalPeople
	assert.Greater(t, people, 0, "the stop says how many people the refusals came from")
	assert.LessOrEqual(t, people, 4)
	assert.Contains(t, b.log.text(), fmt.Sprintf("refusals in a row: Microsoft may be refusing us from %d people", people),
		"the log line says it too")
	assert.False(t, b.gateOf(1).Mail.Stopped)

	// The count itself, deterministically: the people of a stop for refusals are the DIFFERENT people
	// whose refusals wait on the server's answer when it stops (two rows of one person are one person,
	// and another server's refusals are nobody here).
	other := newMailBed(t, 2)
	var jobID, jobID2 string
	require.NoError(t, other.db.QueryRow(`INSERT INTO email_validation_jobs (kind, name, state, total, n_waiting) VALUES ('upload', 'seed', 'running', 3, 3) RETURNING id`).Scan(&jobID))
	require.NoError(t, other.db.QueryRow(`INSERT INTO email_validation_jobs (kind, name, state, total, n_waiting) VALUES ('upload', 'seed 2', 'running', 2, 2) RETURNING id`).Scan(&jobID2))
	// The same person waits in two uploads (four rows of server 2, three people); a refusal of server 1 is not server 2's.
	for i, seed := range []struct {
		job    string
		email  string
		server int
	}{
		{jobID, "same@hotmail.com", 2}, {jobID, "other@hotmail.com", 2}, {jobID, "ones@hotmail.com", 2},
		{jobID2, "same@hotmail.com", 2}, {jobID2, "firstserver@hotmail.com", 1},
	} {
		_, err := other.db.Exec(`INSERT INTO email_validation_rows (job_id, row_number, email, state, reason_code, retry_at, lane, provider_group, attempts, server)
			VALUES ($1, $2, $3, 'waiting', 'ms_invalid_waiting', NOW() + INTERVAL '2 hours', 'ms_mail', 'microsoft', 1, $4)`, seed.job, i+1, seed.email, seed.server)
		require.NoError(t, err)
	}
	stop, err := other.repo.ForServer(2).StopLane(other.ctx, evWS, domain.EmailValidationLaneMicrosoftMail, other.clock.Now(), domain.EmailValidationMailStopRefusalsText(3), domain.EmailValidationLaneRests{})
	require.NoError(t, err)
	assert.True(t, stop.Stopped)
	assert.Equal(t, 3, stop.RefusalPeople, "five rows, three people of server 2: one of them waits in two uploads")
	gate := other.gateOf(2)
	assert.Equal(t, 3, gate.Mail.RefusalPeople, "the status reads it off the stop's own record")
}
