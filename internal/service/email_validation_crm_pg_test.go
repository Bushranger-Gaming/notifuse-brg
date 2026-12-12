package service_test

// Real-PostgreSQL checks of what the verified upload does about people the workspace already
// knows (round 4): addresses that are contacts already, addresses on the suppression list, the
// insert that writes a contact and ALL the job's lists as one, and a file worked in its own order.
// The contacts are written by the real ContactService and the real repositories; the probe and the
// rules facts are the fakes of email_validation_pg_test.go (every address named delivered* has an
// earlier delivery, so the file passes without asking the probe, and nothing leaves this host).

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/repository"
	"github.com/Notifuse/notifuse/internal/service"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// evHookImporter is the real contact import with two hooks: something to do before a batch is
// written (a player signs up, an address is suppressed), and a call that fails (the worker killed).
type evHookImporter struct {
	inner  *service.ContactService
	before func(call int)
	// failFrom, when set, fails every call from that call number on (a worker that was killed).
	failFrom int
	calls    int32
	// fault, when set, is returned by every call (a fault of the database that is not about a row).
	fault error
}

func (h *evHookImporter) ImportVerified(ctx context.Context, tx *sql.Tx, workspaceID string, rows []service.VerifiedRow, listIDs []string, skipExisting bool, at time.Time) (*service.VerifiedImportOutcome, error) {
	n := int(atomic.AddInt32(&h.calls, 1))
	if h.before != nil {
		h.before(n)
	}
	if h.fault != nil {
		return nil, h.fault
	}
	if h.failFrom != 0 && n >= h.failFrom {
		return nil, errors.New("the worker was killed")
	}
	return h.inner.ImportVerified(ctx, tx, workspaceID, rows, listIDs, skipExisting, at)
}

// realContacts makes the bed's worker write contacts through the real import.
func (b *evBed) realContacts() *evHookImporter {
	contactRepo := repository.NewContactRepository(b.wsRepo)
	contacts := service.NewContactService(contactRepo, b.wsRepo, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, b.log)
	hook := &evHookImporter{inner: contacts}
	b.worker = service.NewEmailValidationWorker(b.svc, b.checker, hook, b.log)
	b.worker.SetClock(b.clock.Now)
	return hook
}

func (b *evBed) exec(query string, args ...any) {
	b.t.Helper()
	_, err := b.db.Exec(query, args...)
	require.NoError(b.t, err)
}

func (b *evBed) count(query string, args ...any) int {
	b.t.Helper()
	var n int
	require.NoError(b.t, b.db.QueryRow(query, args...).Scan(&n))
	return n
}

func (b *evBed) seedContact(email, firstName string, lists ...string) {
	b.t.Helper()
	b.exec(`INSERT INTO contacts (email, first_name) VALUES ($1, $2)`, email, firstName)
	for _, list := range lists {
		b.exec(`INSERT INTO contact_lists (email, list_id, status) VALUES ($1, $2, 'active')`, email, list)
	}
}

func (b *evBed) subscribedEvents(email, list string) int {
	return b.count(`SELECT COUNT(*) FROM contact_timeline WHERE email = $1 AND kind = 'list.subscribed' AND changes->'list_id'->>'new' = $2`, email, list)
}

func (b *evBed) memberships(email string) int {
	return b.count(`SELECT COUNT(*) FROM contact_lists WHERE email = $1`, email)
}

func evContacts(first string, emails ...string) []*domain.Contact {
	out := make([]*domain.Contact, len(emails))
	for i, e := range emails {
		out[i] = &domain.Contact{Email: e}
		if first != "" {
			out[i].FirstName = &domain.NullableString{String: first}
		}
	}
	return out
}

func (b *evBed) stage(in service.VerifiedStageInput) *domain.EmailValidationStageResult {
	b.t.Helper()
	if in.Kind == "" {
		in.Kind = domain.EmailValidationJobUpload
	}
	res, err := b.svc.StageAuthorized(b.ctx, evWS, in)
	require.NoError(b.t, err)
	return res
}

func (b *evBed) finish(jobID string) *domain.EmailValidationJob {
	b.t.Helper()
	b.run(40, 10*time.Second, func() bool { return b.job(jobID).State == domain.EmailValidationJobFinished })
	job := b.job(jobID)
	require.Equal(b.t, domain.EmailValidationJobFinished, job.State, "%+v %s", job.Counts(), b.log.text())
	return job
}

// ---- people we already know ----------------------------------------------------------------------

// An address that is already a contact is, by default, not checked, not added to the job's lists
// and not changed in any field: its row ends skipped with reason already_contact, it is counted on
// its own (counts.already_in_crm), in the dry-run split and in the report, and it takes no probe.
// Case does not matter. With existing_contacts "update" it is checked and upserted as before.
func TestEmailValidationExisting_ContactsAreLeftAloneByDefault(t *testing.T) {
	b := newEvBed(t, "UTC", defaultEvSettings())
	b.realContacts()
	b.seedContact("delivered-known1@example.test", "Original", "oldlist")
	b.seedContact("delivered-known2@example.test", "Original", "oldlist")

	contacts := evContacts("Uploaded", "delivered-new1@example.test", "Delivered-KNOWN1@Example.Test", "delivered-known2@example.test", "delivered-new2@example.test")
	lists := []string{"newsletter", "crosssell"}

	// The dry run says the split and stages nothing.
	dry := b.stage(service.VerifiedStageInput{Name: "dry", ListIDs: lists, Contacts: contacts, DryRun: true})
	assert.Equal(t, 2, dry.NewRows)
	assert.Equal(t, 2, dry.AlreadyInCRM)
	assert.Equal(t, 0, dry.Suppressed)
	assert.Empty(t, dry.JobID)
	assert.Equal(t, 0, b.count(`SELECT COUNT(*) FROM email_validation_jobs`))

	res := b.stage(service.VerifiedStageInput{Name: "default", ListIDs: lists, Contacts: contacts})
	assert.Equal(t, 2, res.NewRows)
	assert.Equal(t, 2, res.AlreadyInCRM)
	counts := b.job(res.JobID).Counts()
	assert.Equal(t, 2, counts.AlreadyInCRM, "counted on its own the moment it is staged")
	assert.Equal(t, 4, counts.Total)
	assert.Equal(t, domain.ExistingContactsSkip, b.job(res.JobID).ExistingContacts)
	skipped := b.rowState(res.JobID, "delivered-known1@example.test")
	assert.Equal(t, domain.EmailValidationRowSkipped, skipped.State)
	assert.Equal(t, domain.EmailValidationReasonAlreadyContact, skipped.ReasonCode)
	assert.Equal(t, "already in CRM", skipped.Outcome)

	job := b.finish(res.JobID)
	counts = job.Counts()
	assert.Equal(t, 2, counts.AlreadyInCRM)
	assert.Equal(t, 2, counts.Inserted)
	assert.Equal(t, 2, counts.Checked, "the ones left alone were not checked")
	assert.Equal(t, 0, counts.Rejected)
	assert.Zero(t, b.probe.count(), "an address already a contact asks no probe")
	assertJobIdentity(t, b, res.JobID)

	// The known contacts are exactly as they were: fields, lists and check status.
	for _, email := range []string{"delivered-known1@example.test", "delivered-known2@example.test"} {
		var first, status string
		require.NoError(t, b.db.QueryRow(`SELECT first_name, email_check_status FROM contacts WHERE email = $1`, email).Scan(&first, &status))
		assert.Equal(t, "Original", first)
		assert.Equal(t, "unchecked", status)
		assert.Equal(t, 1, b.memberships(email), "still only on its old list")
		assert.Equal(t, 0, b.subscribedEvents(email, "newsletter")+b.subscribedEvents(email, "crosssell"))
	}
	// The new ones are inserted, on both lists, with what the check said.
	for _, email := range []string{"delivered-new1@example.test", "delivered-new2@example.test"} {
		assert.Equal(t, 2, b.memberships(email))
		var first, status, source string
		require.NoError(t, b.db.QueryRow(`SELECT first_name, email_check_status, email_check_source FROM contacts WHERE email = $1`, email).Scan(&first, &status, &source))
		assert.Equal(t, "Uploaded", first)
		assert.Equal(t, "valid", status)
		assert.Equal(t, "delivery_history", source)
	}

	// The report names them, and an address skipped here does not hold the address in an upload:
	// the same people uploaded again are judged afresh.
	var report strings.Builder
	_, err := b.svc.Report(b.ctx, evWS, res.JobID, &report)
	require.NoError(t, err)
	assert.Contains(t, report.String(), ",already in CRM,")
	assert.Contains(t, report.String(), domain.EmailValidationReasonAlreadyContact)
	again := b.stage(service.VerifiedStageInput{Name: "again", ListIDs: lists, Contacts: contacts[1:3], DryRun: true})
	assert.Equal(t, 2, again.AlreadyInCRM)
	assert.Equal(t, 0, again.AlreadyInJob)

	// "update": the same kind of address is checked and upserted into the lists, as an import does today.
	b.seedContact("delivered-known3@example.test", "Original", "oldlist")
	upd := b.stage(service.VerifiedStageInput{Name: "update", ListIDs: lists, Contacts: evContacts("Changed", "delivered-known3@example.test"), ExistingContacts: domain.ExistingContactsUpdate})
	assert.Equal(t, 1, upd.NewRows)
	assert.Equal(t, 0, upd.AlreadyInCRM)
	updJob := b.finish(upd.JobID)
	assert.Equal(t, 0, updJob.Counts().AlreadyInCRM)
	var first string
	require.NoError(t, b.db.QueryRow(`SELECT first_name FROM contacts WHERE email = 'delivered-known3@example.test'`).Scan(&first))
	assert.Equal(t, "Changed", first)
	assert.Equal(t, 3, b.memberships("delivered-known3@example.test"))

	// A wrong value is refused.
	_, err = b.svc.StageAuthorized(b.ctx, evWS, service.VerifiedStageInput{Kind: domain.EmailValidationJobUpload, Contacts: contacts, ExistingContacts: "merge"})
	require.Error(t, err)
}

// The upload can run for days: a player who signs up while their address waits is judged again
// inside the insert. The insert is ON CONFLICT DO NOTHING, so their contact and lists are untouched
// and their row ends already_contact, passed counts taken back. Nothing else of the batch is lost.
func TestEmailValidationExisting_ASignUpDuringTheUploadIsLeftAlone(t *testing.T) {
	b := newEvBed(t, "UTC", defaultEvSettings())
	hook := b.realContacts()
	hook.before = func(call int) {
		if call == 1 {
			// The player signs up (their contact and list written and committed by another connection).
			b.seedContact("delivered-racer@example.test", "Signed up", "signup")
		}
	}
	res := b.stage(service.VerifiedStageInput{Name: "race", ListIDs: []string{"newsletter", "crosssell"},
		Contacts: evContacts("Uploaded", "delivered-racer@example.test", "delivered-other@example.test")})
	assert.Equal(t, 2, res.NewRows, "at staging the racer was not a contact")

	job := b.finish(res.JobID)
	racer := b.rowState(res.JobID, "delivered-racer@example.test")
	assert.Equal(t, domain.EmailValidationRowSkipped, racer.State)
	assert.Equal(t, domain.EmailValidationReasonAlreadyContact, racer.ReasonCode)
	assert.Empty(t, racer.Result, "it did not pass: nothing was written for it")
	var first string
	require.NoError(t, b.db.QueryRow(`SELECT first_name FROM contacts WHERE email = 'delivered-racer@example.test'`).Scan(&first))
	assert.Equal(t, "Signed up", first)
	assert.Equal(t, 1, b.memberships("delivered-racer@example.test"), "only the list they signed up to")
	assert.Equal(t, 2, b.memberships("delivered-other@example.test"))

	counts := job.Counts()
	assert.Equal(t, 1, counts.AlreadyInCRM)
	assert.Equal(t, 1, counts.Passed, "the racer's pass was taken back")
	assert.Equal(t, 1, counts.Inserted)
	assertJobIdentity(t, b, res.JobID)
	totals, err := b.svc.Totals(b.ctx, evWS, 30)
	require.NoError(t, err)
	assert.Equal(t, 1, totals.AlreadyInCRM)
	assert.Equal(t, 1, totals.SkippedDelivered, "one delivered pass is left (the other person)")
}

// An address on the suppression list is refused before any check, whatever existing_contacts says,
// as its own count in the dry run, the job, the report and the breakdown. An address that is both a
// contact and suppressed counts once, as suppressed. One that lands on the list after it was staged
// is refused again at the insert, with nothing written.
func TestEmailValidationExisting_SuppressedAddressesAreRefusedBeforeAnyCheck(t *testing.T) {
	b := newEvBed(t, "UTC", defaultEvSettings())
	hook := b.realContacts()
	b.exec(`INSERT INTO email_suppressions (email, cause, source) VALUES ('delivered-bounced@example.test', 'bounced', 'test'), ('delivered-both@example.test', 'complained', 'test')`)
	b.seedContact("delivered-both@example.test", "Original", "oldlist")
	hook.before = func(call int) {
		if call == 1 {
			b.exec(`INSERT INTO email_suppressions (email, cause, source) VALUES ('delivered-late@example.test', 'bounced', 'test')`)
		}
	}
	emails := []string{"delivered-ok@example.test", "delivered-bounced@example.test", "delivered-both@example.test", "delivered-late@example.test"}
	lists := []string{"newsletter", "crosssell"}

	for _, mode := range []string{domain.ExistingContactsSkip, domain.ExistingContactsUpdate} {
		dry := b.stage(service.VerifiedStageInput{Name: "dry " + mode, ListIDs: lists, Contacts: evContacts("", emails...), ExistingContacts: mode, DryRun: true})
		assert.Equal(t, 2, dry.Suppressed, mode)
		assert.Equal(t, 0, dry.AlreadyInCRM, "%s: a contact that is also suppressed counts once, as suppressed", mode)
		assert.Equal(t, 2, dry.NewRows, mode)
	}

	res := b.stage(service.VerifiedStageInput{Name: "suppressed", ListIDs: lists, Contacts: evContacts("Uploaded", emails...)})
	assert.Equal(t, 2, res.Suppressed)
	bounced := b.rowState(res.JobID, "delivered-bounced@example.test")
	assert.Equal(t, domain.EmailValidationRowSkipped, bounced.State, "counted apart from rejected")
	assert.Equal(t, "suppressed", bounced.Outcome)
	assert.Equal(t, domain.EmailValidationReasonSuppressed, bounced.ReasonCode)
	assert.Equal(t, domain.EmailValidationStageRules, bounced.Stage)

	job := b.finish(res.JobID)
	counts := job.Counts()
	assert.Equal(t, 3, counts.Suppressed, "two at staging, one at the insert")
	assert.Equal(t, 0, counts.Rejected, "suppressed is not rejected")
	assert.Equal(t, 1, counts.Inserted)
	assert.Equal(t, 0, counts.AlreadyInCRM)
	assert.Empty(t, job.RejectReasons, "the reject reasons never hold suppressed")
	assert.Equal(t, counts.Total, counts.Sum())
	assert.Zero(t, b.probe.count(), "a suppressed address is never asked")
	assertJobIdentity(t, b, res.JobID)

	assert.Equal(t, 2, b.memberships("delivered-ok@example.test"))
	assert.Equal(t, 0, b.count(`SELECT COUNT(*) FROM contacts WHERE email IN ('delivered-bounced@example.test', 'delivered-late@example.test')`), "no contact written for a suppressed address")
	var first string
	require.NoError(t, b.db.QueryRow(`SELECT first_name FROM contacts WHERE email = 'delivered-both@example.test'`).Scan(&first))
	assert.Equal(t, "Original", first)
	assert.Equal(t, 1, b.memberships("delivered-both@example.test"))
	late := b.rowState(res.JobID, "delivered-late@example.test")
	assert.Equal(t, domain.EmailValidationReasonSuppressed, late.ReasonCode, "refused again at the insert")

	var report strings.Builder
	_, err := b.svc.Report(b.ctx, evWS, res.JobID, &report)
	require.NoError(t, err)
	// Each lists with its own outcome (the word is in the outcome column and the code in the reason one).
	assert.Equal(t, 6, strings.Count(report.String(), ",suppressed,"), "three rows, each with outcome and reason code")
	assert.Zero(t, strings.Count(report.String(), ",rejected,"))
	totals, err := b.svc.Totals(b.ctx, evWS, 30)
	require.NoError(t, err)
	assert.Equal(t, 3, totals.Suppressed)
	assert.Zero(t, totals.Rejected)
	assert.Empty(t, totals.RejectsByReason)

	// Both modes: the same refusal in "update".
	upd := b.stage(service.VerifiedStageInput{Name: "update", ListIDs: lists, Contacts: evContacts("Changed", "delivered-both@example.test", "delivered-bounced@example.test"), ExistingContacts: domain.ExistingContactsUpdate, ImportAllAnyway: true})
	assert.Equal(t, 2, upd.Suppressed)
	updJob := b.finish(upd.JobID)
	assert.Equal(t, 2, updJob.Counts().Suppressed)
	require.NoError(t, b.db.QueryRow(`SELECT first_name FROM contacts WHERE email = 'delivered-both@example.test'`).Scan(&first))
	assert.Equal(t, "Original", first, "update mode does not touch a suppressed contact either")
}

// The identity every counter rests on, now with the contacts left alone.
func assertJobIdentity(t *testing.T, b *evBed, jobID string) {
	t.Helper()
	stored := b.job(jobID)
	counted, err := b.repo.RecountJob(b.ctx, evWS, jobID)
	require.NoError(t, err)
	assert.Equal(t, counted.AlreadyInCRM, stored.AlreadyInCRM, "already in crm")
	assert.Equal(t, counted.Suppressed, stored.Suppressed, "suppressed")
	assert.Zero(t, stored.RejectReasons[domain.EmailValidationReasonSuppressed], "suppressed is never a reject reason")
	assert.Equal(t, counted.Rejected, stored.Rejected, "rejected")
	assert.Equal(t, counted.RejectReasons, stored.RejectReasons, "rejects by reason")
	assert.Equal(t, counted.PassedSafe+counted.PassedRisky+counted.Skipped, stored.PassedSafe+stored.PassedRisky+stored.Skipped, "passed")
	assert.Equal(t, counted.Approved, stored.Approved, "approved")
	sum := stored.Staged + stored.Waiting + stored.Retry + stored.PassedSafe + stored.PassedRisky + stored.Skipped + stored.NotChecked + stored.Rejected + stored.AlreadyInCRM + stored.Suppressed + stored.Cancelled
	assert.Equal(t, stored.Total, sum, "every row of the job is in exactly one counter")
	assert.Equal(t, stored.Total, stored.Counts().Sum(), "and the counts the page shows add up to the total")
}

// ---- several lists, one step -----------------------------------------------------------------------

func evLists(n int) []string {
	lists := make([]string, n)
	for i := range lists {
		lists[i] = fmt.Sprintf("list%d", i+1)
	}
	return lists
}

func (b *evBed) createFlow(id, listID string, status domain.AutomationStatus) {
	b.t.Helper()
	repo := repository.NewAutomationRepositoryWithDB(b.db, service.NewAutomationTriggerGenerator(service.NewQueryBuilder()))
	root := id + "-root"
	list := listID
	automation := &domain.Automation{
		ID: id, WorkspaceID: evWS, Name: id, Status: status, ListID: listID,
		Trigger:    &domain.TimelineTriggerConfig{EventKind: "list.subscribed", ListID: &list, Frequency: domain.TriggerFrequencyOnce},
		RootNodeID: root,
		Nodes:      []*domain.AutomationNode{{ID: root, AutomationID: id, Type: domain.NodeTypeTrigger, Config: map[string]interface{}{}}},
		Stats:      &domain.AutomationStats{},
	}
	require.NoError(b.t, repo.Create(b.ctx, evWS, automation))
	if status == domain.AutomationStatusLive {
		require.NoError(b.t, repo.CreateAutomationTrigger(b.ctx, evWS, automation))
	}
}

func (b *evBed) enrolments(flow string) int {
	return b.count(`SELECT COUNT(*) FROM contact_automations WHERE automation_id = $1`, flow)
}

// One job takes several lists. A passed row gets the contact, ALL the job's memberships and its own
// state in ONE transaction: seven memberships and exactly seven list.subscribed events each, none
// before the check is done; a live flow on one list enrols each person once; a paused flow on
// another enrols nobody.
func TestEmailValidationLists_SevenListsInOneStep(t *testing.T) {
	b := newEvBed(t, "UTC", defaultEvSettings())
	hook := b.realContacts()
	lists := evLists(7)
	b.createFlow("flow-live", "list3", domain.AutomationStatusLive)
	b.createFlow("flow-paused", "list5", domain.AutomationStatusPaused)

	emails := make([]string, 30)
	for i := range emails {
		emails[i] = fmt.Sprintf("delivered-multi%d@example.test", i)
	}
	eventsBeforeTheFirstInsert := -1
	hook.before = func(call int) {
		if call == 1 {
			eventsBeforeTheFirstInsert = b.count(`SELECT COUNT(*) FROM contact_timeline WHERE kind = 'list.subscribed'`)
		}
	}
	res := b.stage(service.VerifiedStageInput{Name: "seven", ListIDs: lists, Contacts: evContacts("", emails...)})
	assert.Equal(t, lists, b.job(res.JobID).ListIDs, "the job answers its list ids")
	assert.Equal(t, 0, b.count(`SELECT COUNT(*) FROM contact_timeline WHERE kind = 'list.subscribed'`), "nobody is subscribed by staging")

	job := b.finish(res.JobID)
	assert.Equal(t, 0, eventsBeforeTheFirstInsert, "no subscription event before the check is done")
	assert.Equal(t, len(emails), job.Counts().Inserted)
	for _, email := range emails {
		assert.Equal(t, 7, b.memberships(email), "seven memberships")
		for _, list := range lists {
			if got := b.subscribedEvents(email, list); got != 1 {
				t.Fatalf("a person has %d list.subscribed events for one list, want exactly 1", got)
			}
		}
	}
	assert.Equal(t, 7*len(emails), b.count(`SELECT COUNT(*) FROM contact_timeline WHERE kind = 'list.subscribed'`))
	assert.Equal(t, len(emails), b.enrolments("flow-live"), "the live flow enrols each person once")
	assert.Equal(t, 0, b.enrolments("flow-paused"), "a paused flow enrols nobody")
	assert.Equal(t, 1, b.count(`SELECT COUNT(DISTINCT contact_email) FROM contact_automations WHERE automation_id = 'flow-live' AND contact_email = $1`, emails[0]))
}

// A failure at the list write leaves no contact, no membership and no event, and the row approved;
// the work goes on when the list is right.
func TestEmailValidationLists_AFailedListWriteLeavesNothingAndTheRowApproved(t *testing.T) {
	b := newEvBed(t, "UTC", defaultEvSettings())
	b.realContacts()
	badList := strings.Repeat("x", 40) // longer than a list id can be: the write of the memberships fails
	// Twelve rows: a batch of ten or more in which every row is refused is the batch's fault (the list
	// is wrong), so it stays approved; a smaller one ends row by row (D13).
	broken := []string{"delivered-a@example.test", "delivered-b@example.test", "delivered-c@example.test"}
	for i := 0; i < 9; i++ {
		broken = append(broken, fmt.Sprintf("delivered-x%d@example.test", i))
	}
	res := b.stage(service.VerifiedStageInput{Name: "broken", ListIDs: []string{"list1", badList}, Contacts: evContacts("", broken...)})

	b.run(6, 10*time.Second, nil)
	assert.Equal(t, 0, b.count(`SELECT COUNT(*) FROM contacts`), "no contact is left without its lists")
	assert.Equal(t, 0, b.count(`SELECT COUNT(*) FROM contact_lists`))
	assert.Equal(t, 0, b.count(`SELECT COUNT(*) FROM contact_timeline`), "no event of any kind")
	job := b.job(res.JobID)
	assert.Equal(t, domain.EmailValidationJobRunning, job.State)
	assert.Equal(t, 12, job.Approved, "every row waits approved")
	assert.Equal(t, 0, job.Counts().Inserted)
	assertJobIdentity(t, b, res.JobID)
	assert.NotContains(t, b.log.text(), "delivered-a@example.test", "no address in a log")
	assert.Contains(t, b.log.text(), "database error 22001", "the log names the cause: the code and the condition")

	b.exec(`UPDATE email_validation_jobs SET list_ids = ARRAY['list1', 'list2'] WHERE id = $1`, res.JobID)
	done := b.finish(res.JobID)
	assert.Equal(t, 12, done.Counts().Inserted)
	assert.Equal(t, 2, b.memberships("delivered-a@example.test"))
}

// The worker is killed between two batches and started again: nobody is subscribed twice, there is
// no second event, and a live flow on one of the lists started once per person.
func TestEmailValidationLists_KilledBetweenTwoBatchesAndStartedAgain(t *testing.T) {
	b := newEvBed(t, "UTC", defaultEvSettings())
	hook := b.realContacts()
	hook.failFrom = 2 // the second batch of 500 is lost with the worker
	lists := evLists(3)
	b.createFlow("flow-live", "list2", domain.AutomationStatusLive)
	emails := make([]string, 1200)
	for i := range emails {
		emails[i] = fmt.Sprintf("delivered-kill%04d@example.test", i)
	}
	res := b.stage(service.VerifiedStageInput{Name: "killed", ListIDs: lists, Contacts: evContacts("", emails...)})

	b.run(6, 10*time.Second, nil)
	killed := b.job(res.JobID)
	assert.Equal(t, 500, killed.Counts().Inserted, "the first batch is written whole, the second not at all")
	assert.Equal(t, 500, b.count(`SELECT COUNT(*) FROM contacts`))
	assert.Equal(t, 1500, b.count(`SELECT COUNT(*) FROM contact_lists`))

	// A new worker takes over (the same code, a fresh instance, as after a restart).
	hook.failFrom = 0
	b.worker = service.NewEmailValidationWorker(b.svc, b.checker, hook, b.log)
	b.worker.SetClock(b.clock.Now)
	done := b.finish(res.JobID)
	assert.Equal(t, 1200, done.Counts().Inserted)
	assert.Equal(t, 1200, b.count(`SELECT COUNT(*) FROM contacts`))
	assert.Equal(t, 3600, b.count(`SELECT COUNT(*) FROM contact_lists`))
	assert.Equal(t, 3600, b.count(`SELECT COUNT(*) FROM contact_timeline WHERE kind = 'list.subscribed'`), "one event per person per list, none twice")
	assert.Equal(t, 0, b.count(`SELECT COUNT(*) FROM (SELECT email, changes->'list_id'->>'new' AS l FROM contact_timeline WHERE kind = 'list.subscribed' GROUP BY 1, 2 HAVING COUNT(*) > 1) d`))
	assert.Equal(t, 1200, b.enrolments("flow-live"))
	assert.Equal(t, 0, b.count(`SELECT COUNT(*) FROM (SELECT contact_email FROM contact_automations GROUP BY 1 HAVING COUNT(*) > 1) d`), "the flow started once per person")
}

// ---- file order ---------------------------------------------------------------------------------------

// A file sent in three parts, the last part first, each naming the lines before it, is worked and
// inserted in the file's own order, whatever the order the parts reached the server in.
func TestEmailValidationOrder_PartsStagedOutOfOrderAreInsertedInFileOrder(t *testing.T) {
	b := newEvBed(t, "UTC", defaultEvSettings())
	part := func(name string, from, to int) []*domain.Contact {
		emails := make([]string, 0, to-from)
		for i := from; i < to; i++ {
			emails = append(emails, fmt.Sprintf("delivered-%s%03d@example.test", name, i))
		}
		return evContacts("", emails...)
	}
	zero, hundred, twohundred := 0, 100, 200
	first := b.stage(service.VerifiedStageInput{Name: "ordered", ListIDs: []string{"newsletter"}, Contacts: part("f", 200, 250), RowOffset: &twohundred})
	b.stage(service.VerifiedStageInput{JobID: first.JobID, Contacts: part("f", 0, 100), RowOffset: &zero})
	b.stage(service.VerifiedStageInput{JobID: first.JobID, Contacts: part("f", 100, 200), RowOffset: &hundred})
	// A fourth part with no offset continues after the last line.
	b.stage(service.VerifiedStageInput{JobID: first.JobID, Contacts: part("f", 250, 260)})
	b.finish(first.JobID)

	got := b.importer.order()
	require.Len(t, got, 260)
	for i, email := range got {
		if want := fmt.Sprintf("delivered-f%03d@example.test", i); email != want {
			t.Fatalf("insert number %d went out of file order", i)
		}
	}
	// The report is in file order too.
	var report strings.Builder
	_, err := b.svc.Report(b.ctx, evWS, first.JobID, &report)
	require.NoError(t, err)
	lines := strings.Split(strings.TrimSpace(report.String()), "\n")
	require.Len(t, lines, 261)
	assert.True(t, strings.HasPrefix(lines[1], "delivered-f000@"))
	assert.True(t, strings.HasPrefix(lines[260], "delivered-f259@"))
}

// ---- the numbers of a big file -------------------------------------------------------------------------

// 30,000 staged rows with 10,000 of them contacts already: the contacts are found with one query
// for the whole stage, the rest are checked and inserted, and the 10,000 are untouched. The time of
// each step is logged.
func TestEmailValidationExisting_ThirtyThousandRowsWithTenThousandKnown(t *testing.T) {
	if testing.Short() {
		t.Skip("a big file")
	}
	b := newEvBed(t, "UTC", defaultEvSettings())
	b.realContacts()
	b.exec(`INSERT INTO contacts (email, first_name)
		SELECT 'delivered-big' || n || '@example.test', 'Original' FROM generate_series(1, 30000, 3) AS n`)
	require.Equal(t, 10000, b.count(`SELECT COUNT(*) FROM contacts`))

	emails := make([]string, 30000)
	for i := range emails {
		emails[i] = fmt.Sprintf("delivered-big%d@example.test", i+1)
	}
	startedAt := time.Now()
	res := b.stage(service.VerifiedStageInput{Name: "big", ListIDs: []string{"newsletter", "crosssell"}, Contacts: evContacts("Uploaded", emails...)})
	t.Logf("staging 30,000 rows with 10,000 known: %s", time.Since(startedAt).Round(time.Millisecond))
	assert.Equal(t, 20000, res.NewRows)
	assert.Equal(t, 10000, res.AlreadyInCRM)
	// The one question the stage asked the contacts table about its addresses is a single statement.
	assert.Equal(t, 10000, b.job(res.JobID).Counts().AlreadyInCRM)

	startedAt = time.Now()
	job := b.finish(res.JobID)
	t.Logf("checking and inserting the 20,000 new rows: %s", time.Since(startedAt).Round(time.Millisecond))
	counts := job.Counts()
	assert.Equal(t, 20000, counts.Inserted)
	assert.Equal(t, 10000, counts.AlreadyInCRM)
	assert.Equal(t, 30000, counts.Total)
	assert.Equal(t, 30000, b.count(`SELECT COUNT(*) FROM contacts`))
	assert.Equal(t, 10000, b.count(`SELECT COUNT(*) FROM contacts WHERE first_name = 'Original'`), "the known ones keep their fields")
	assert.Equal(t, 40000, b.count(`SELECT COUNT(*) FROM contact_lists`), "only the new ones were put on the lists")
	assertJobIdentity(t, b, res.JobID)
}

// ---- a second big file while a first one runs ------------------------------------------------------------

// A 250,000-row job is being worked through by the worker (rules, insert, the counters moving on
// every batch) when two more files of 50,000 and 100,000 rows are staged: both are accepted, and
// the worker goes on. Build B saw this answer 500 "Failed to stage the import" on the test server.
func TestEmailValidationBigFiles_AStageWhileABigJobRuns(t *testing.T) {
	if testing.Short() {
		t.Skip("a big file")
	}
	b := newEvBed(t, "UTC", defaultEvSettings())
	b.realContacts()
	b.exec(`INSERT INTO email_validation_jobs (id, kind, name, list_ids, state, total, n_staged, created_at)
		VALUES ('11111111-1111-1111-1111-111111111111', 'upload', 'big', ARRAY['newsletter'], 'running', 250000, 250000, NOW() - INTERVAL '1 hour')`)
	b.exec(`INSERT INTO email_validation_rows (job_id, row_number, email, contact, state)
		SELECT '11111111-1111-1111-1111-111111111111', n, 'run' || n || '@gmail.com',
		       jsonb_build_object('email', 'run' || n || '@gmail.com'), 'staged'
		FROM generate_series(1, 250000) AS n`)
	b.exec(`ANALYZE email_validation_rows`)

	ctx, stop := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		for ctx.Err() == nil {
			b.worker.ProcessWorkspace(ctx, b.ws)
		}
	}()
	defer func() { stop(); <-done }()
	// The console polls the job list and the job's status while it runs.
	for i := 0; i < 3; i++ {
		go func() {
			for ctx.Err() == nil {
				_, _ = b.svc.ListJobs(b.ctx, evWS, "", 50)
				_, _ = b.svc.GetJob(b.ctx, evWS, "11111111-1111-1111-1111-111111111111")
				time.Sleep(20 * time.Millisecond)
			}
		}()
	}

	for _, size := range []int{50000, 100000} {
		emails := make([]string, size)
		for i := range emails {
			emails[i] = fmt.Sprintf("delivered-second%d-%d@example.test", size, i)
		}
		startedAt := time.Now()
		res, err := b.svc.StageAuthorized(b.ctx, evWS, service.VerifiedStageInput{Kind: domain.EmailValidationJobUpload, Name: fmt.Sprintf("second %d", size),
			ListIDs: []string{"newsletter"}, Contacts: evContacts("", emails...)})
		t.Logf("staging %d rows while the worker runs over the big job: %s, error: %v", size, time.Since(startedAt).Round(time.Millisecond), err)
		require.NoError(t, err)
		assert.Equal(t, size, res.NewRows)

		// And as a part appended to the very job the worker is working through (the console sends a
		// big file in parts of a job).
		appended := make([]string, size)
		for i := range appended {
			appended[i] = fmt.Sprintf("delivered-part%d-%d@example.test", size, i)
		}
		startedAt = time.Now()
		res, err = b.svc.StageAuthorized(b.ctx, evWS, service.VerifiedStageInput{Kind: domain.EmailValidationJobUpload, JobID: "11111111-1111-1111-1111-111111111111",
			Contacts: evContacts("", appended...)})
		t.Logf("appending %d rows to the job the worker is working through: %s, error: %v", size, time.Since(startedAt).Round(time.Millisecond), err)
		require.NoError(t, err)
		assert.Equal(t, size, res.NewRows)
	}
	assert.Greater(t, b.count(`SELECT COUNT(*) FROM email_validation_rows WHERE job_id = '11111111-1111-1111-1111-111111111111' AND state <> 'staged'`), 0, "the worker was working on the big job")
}

// Rows with characters a database cannot hold (a NUL byte, bytes that are not UTF-8) must not take
// the whole stage down with them: each is refused on its own and the rest are staged.
func TestEmailValidationBigFiles_AnUnstorableRowDoesNotFailTheStage(t *testing.T) {
	b := newEvBed(t, "UTC", defaultEvSettings())
	b.realContacts()
	contacts := evContacts("Fine", "delivered-fine1@example.test", "delivered-fine2@example.test")
	nul := &domain.Contact{Email: "delivered-nul@example.test", FirstName: &domain.NullableString{String: "Bad" + string(rune(0)) + "Name"}}
	badBytes := &domain.Contact{Email: "delivered-bytes@example.test", LastName: &domain.NullableString{String: "Bad" + string([]byte{0xff, 0xfe}) + "Name"}}
	nulAddress := &domain.Contact{Email: "delivered-addr" + string(rune(0)) + "@example.test"}
	contacts = append(contacts, nul, badBytes, nulAddress)
	res, err := b.svc.StageAuthorized(b.ctx, evWS, service.VerifiedStageInput{Kind: domain.EmailValidationJobUpload, Name: "odd" + string(rune(0)),
		ListIDs: []string{"newsletter"}, Contacts: contacts})
	require.NoError(t, err, "one row the database cannot hold must not fail the whole stage")
	assert.Equal(t, 3, res.NewRows)
	assert.Equal(t, 2, res.Unusable)

	job := b.finish(res.JobID)
	counts := job.Counts()
	assert.Equal(t, 3, counts.Inserted, "the fine rows and the one with bad bytes (kept as a replacement character)")
	assert.Equal(t, 2, counts.Rejected)
	assert.Equal(t, domain.EmailValidationRowRejected, b.rowState(res.JobID, "delivered-nul@example.test").State)
	assert.Equal(t, domain.EmailValidationReasonInvalidContact, b.rowState(res.JobID, "delivered-nul@example.test").ReasonCode)
	assert.Equal(t, "syntax", b.rowState(res.JobID, "delivered-addr@example.test").ReasonCode)
	assert.Equal(t, 3, b.count(`SELECT COUNT(*) FROM contacts`))
}

// A refusal by the database is named in the error and the log without quoting what it was asked:
// its code and condition, never an address.
func TestEmailValidationBigFiles_AFailedStageNamesTheCauseWithoutAnAddress(t *testing.T) {
	b := newEvBed(t, "UTC", defaultEvSettings())
	b.exec(`DROP TABLE email_validation_rows CASCADE`)
	_, err := b.svc.StageAuthorized(b.ctx, evWS, service.VerifiedStageInput{Kind: domain.EmailValidationJobUpload, Name: "broken",
		ListIDs: []string{"newsletter"}, Contacts: evContacts("", "secret-person@example.test")})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "database error 42P01 (undefined_table)")
	assert.NotContains(t, err.Error(), "secret-person")
	assert.NotContains(t, b.log.text(), "secret-person")
}

// ---- what a job says about itself ---------------------------------------------------------------------

// While the free rules of a job are still running, waiting_reason says so and never blames the
// validator; while the validator is down, there is no next start and no finish time, never "now".
func TestEmailValidationStatus_RulesRunningAndValidatorDown(t *testing.T) {
	// The endpoint is a port nothing listens on: every probe fails as a transport error.
	settings := defaultEvSettings()
	settings.EndpointURL = "http://127.0.0.1:1"
	b := newEvBed(t, "UTC", settings)
	res := b.stage(service.VerifiedStageInput{Name: "waiting", ListIDs: []string{"newsletter"}, Contacts: evContacts("", "someone1@gmail.com", "someone2@gmail.com")})
	status, err := b.svc.GetJob(b.ctx, evWS, res.JobID)
	require.NoError(t, err)
	assert.Equal(t, domain.EmailValidationWaitingCheckingRules, status.Job.WaitingReason, "staged rows: the free rules have not run")
	require.NotNil(t, status.Job.ETA)
	require.NotNil(t, status.Job.ETA.NextStartAt, "nothing says the validator is down yet")

	// A probe fails while the rules still have rows to do: still the rules, not the validator.
	require.NoError(t, b.repo.RecordProbeResult(b.ctx, evWS, b.clock.Now(), "the endpoint did not answer"))
	status, err = b.svc.GetJob(b.ctx, evWS, res.JobID)
	require.NoError(t, err)
	assert.Equal(t, domain.EmailValidationWaitingCheckingRules, status.Job.WaitingReason)
	assert.Nil(t, status.Job.ETA.NextStartAt, "a validator that is down promises no start")
	assert.Nil(t, status.Job.ETA.FinishAt)

	// The rules finish (they need no validator): now the rows wait on it, and say so, with no time.
	b.worker.ProcessWorkspace(b.ctx, b.ws)
	job := b.job(res.JobID)
	require.Equal(t, 0, job.Staged, "the free rules are done")
	require.Equal(t, 2, job.Waiting)
	status, err = b.svc.GetJob(b.ctx, evWS, res.JobID)
	require.NoError(t, err)
	assert.Equal(t, domain.EmailValidationWaitingValidatorUnreachable, status.Job.WaitingReason)
	require.NotNil(t, status.Job.ETA)
	assert.Nil(t, status.Job.ETA.NextStartAt)
	assert.Nil(t, status.Job.ETA.FinishAt)
	assert.Equal(t, 2, status.Job.ETA.PendingByGroup[domain.EmailValidationGroupGmail])

	// The failure is old now (nothing has failed for a quarter of an hour): a start and a finish are promised again.
	b.clock.Advance(16 * time.Minute)
	status, err = b.svc.GetJob(b.ctx, evWS, res.JobID)
	require.NoError(t, err)
	assert.Empty(t, status.Job.WaitingReason)
	require.NotNil(t, status.Job.ETA.NextStartAt)
	require.NotNil(t, status.Job.ETA.FinishAt)
}

// The ETA counts only the addresses that need a mailbox check, per provider group, each at its own
// pace: Yahoo and Microsoft are off by default, so their addresses are added as not checked and are
// in no number of it.
func TestEmailValidationStatus_ETAIsPerProviderGroupAndLeavesOutWhatNeedsNoCheck(t *testing.T) {
	b := newEvBed(t, "UTC", defaultEvSettings())
	var contacts []string
	add := func(n int, format string) {
		for i := 0; i < n; i++ {
			contacts = append(contacts, fmt.Sprintf(format, i))
		}
	}
	add(10, "g%d@gmail.com")
	add(5, "y%d@yahoo.com")
	add(3, "m%d@outlook.com")
	add(4, "o%d@example.test")
	res := b.stage(service.VerifiedStageInput{Name: "groups", ListIDs: []string{"newsletter"}, Contacts: evContacts("", contacts...)})

	status, err := b.svc.GetJob(b.ctx, evWS, res.JobID)
	require.NoError(t, err)
	eta := status.Job.ETA
	require.NotNil(t, eta)
	assert.Equal(t, map[string]int{domain.EmailValidationGroupGmail: 10, domain.EmailValidationGroupOther: 4}, eta.PendingByGroup, "the groups that are not asked are not in it")
	assert.Equal(t, 8, eta.NoCheck)
	require.NotNil(t, eta.NextStartAt)
	require.NotNil(t, eta.FinishAt)
	gmail, other := eta.Groups[domain.EmailValidationGroupGmail], eta.Groups[domain.EmailValidationGroupOther]
	assert.Equal(t, 2, gmail.PacePerMinute)
	assert.Equal(t, 10, gmail.Pending)
	require.NotNil(t, gmail.FinishAt)
	require.NotNil(t, other.FinishAt)
	assert.Equal(t, 5*time.Minute, gmail.FinishAt.Sub(*eta.NextStartAt), "10 Gmail addresses at 2 a minute")
	assert.Equal(t, 2*time.Minute, other.FinishAt.Sub(*eta.NextStartAt), "4 others at 2 a minute, in parallel")
	assert.Equal(t, *gmail.FinishAt, *eta.FinishAt, "the job ends with its slowest group")
	assertPendingGroupsMatchRows(t, b, res.JobID)

	// After the rules stage the people of the off providers wait out the five minutes of the off
	// grace first (a provider switched off a moment ago is not told apart from one off since the
	// server started, and adding people unchecked cannot be undone); the pass also asked the probe
	// for one Gmail address, which is decided now.
	b.worker.ProcessWorkspace(b.ctx, b.ws)
	status, err = b.svc.GetJob(b.ctx, evWS, res.JobID)
	require.NoError(t, err)
	assert.Equal(t, map[string]int{domain.EmailValidationGroupGmail: 9, domain.EmailValidationGroupOther: 4}, status.Job.ETA.PendingByGroup)
	assert.Equal(t, 8, status.Job.ETA.NoCheck, "still undecided: their providers are off, but not for five minutes yet")
	assert.Equal(t, 0, status.Job.Counts.NotChecked)
	assertPendingGroupsMatchRows(t, b, res.JobID)
	b.clock.Advance(6 * time.Minute)
	b.worker.ProcessWorkspace(b.ctx, b.ws)
	status, err = b.svc.GetJob(b.ctx, evWS, res.JobID)
	require.NoError(t, err)
	assert.Equal(t, 0, status.Job.ETA.NoCheck, "the not-checked ones are inserted and out of the pending counts for good")
	assert.Equal(t, 8, status.Job.Counts.NotChecked)
	assertPendingGroupsMatchRows(t, b, res.JobID)

	// A second job behind it: its rows ahead are counted by group, the unchecked ones left out.
	second := b.stage(service.VerifiedStageInput{Name: "second", ListIDs: []string{"newsletter"}, Contacts: evContacts("", "z1@gmail.com", "z2@yahoo.com")})
	status, err = b.svc.GetJob(b.ctx, evWS, second.JobID)
	require.NoError(t, err)
	assert.Equal(t, 8, status.Job.ETA.RowsAhead, "the first job's 8 Gmail people; its 4 others are in another queue, its Yahoo and Microsoft rows need no check")
	assert.Equal(t, map[string]int{domain.EmailValidationGroupGmail: 1}, status.Job.ETA.PendingByGroup)
	assert.Equal(t, 1, status.Job.ETA.NoCheck)
	assert.Equal(t, domain.EmailValidationWaitingCheckingRules, status.Job.WaitingReason)
	b.worker.ProcessWorkspace(b.ctx, b.ws)
	status, err = b.svc.GetJob(b.ctx, evWS, second.JobID)
	require.NoError(t, err)
	assert.Equal(t, domain.EmailValidationWaitingQueued, status.Job.WaitingReason, "behind the first job")
	assertPendingGroupsMatchRows(t, b, second.JobID)

	// Cancelling clears the pending counts with the rows.
	require.NoError(t, b.svc.CancelJob(b.ctx, evWS, res.JobID))
	assertPendingGroupsMatchRows(t, b, res.JobID)
	assert.Empty(t, b.job(res.JobID).PendingGroups)
}

// The per-group pending counts the ETA is served from are exactly the rows' own.
func assertPendingGroupsMatchRows(t *testing.T, b *evBed, jobID string) {
	t.Helper()
	counted, err := b.repo.RecountJob(b.ctx, evWS, jobID)
	require.NoError(t, err)
	assert.Equal(t, counted.PendingGroups, b.job(jobID).PendingGroups, "pending per group")
}
