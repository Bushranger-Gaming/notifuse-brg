package service_test

// Real-PostgreSQL checks that a checked upload never loosens what protects a person already in the
// CRM: at the moment of the insert, whoever made the upload, and for a file that names them twice.

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/internal/service"
)

// flagged is a row of a file with the three protecting columns ("" for an empty cell).
func flagged(email, selfExcluded, marketing, disabled string) *domain.Contact {
	cell := func(v string) *domain.NullableString {
		if v == "" {
			return &domain.NullableString{IsNull: true}
		}
		return &domain.NullableString{String: v}
	}
	return &domain.Contact{Email: email, CustomString3: cell(selfExcluded), CustomString4: cell(marketing), CustomString5: cell(disabled)}
}

func (b *evBed) flags(email string) string {
	b.t.Helper()
	var out string
	require.NoError(b.t, b.db.QueryRow(`SELECT concat_ws(' ', COALESCE(custom_string_3, '-'), COALESCE(custom_string_4, '-'), COALESCE(custom_string_5, '-')) FROM contacts WHERE email = $1`, email).Scan(&out))
	return out
}

func (b *evBed) newsletter() {
	b.exec(`INSERT INTO lists (id, name, is_double_optin, is_public) VALUES ('newsletter', 'News', false, false) ON CONFLICT DO NOTHING`)
}

func TestUploadNeverLoosensAProtection(t *testing.T) {
	b := newEvBed(t, "UTC", defaultEvSettings())
	b.newsletter()
	hook := b.realContacts()
	b.exec(`INSERT INTO contacts (email, custom_string_3, custom_string_4, custom_string_5) VALUES
		('delivered1@example.test', 'true', 'false', 'true'), ('delivered2@example.test', 'false', 'true', 'false'), ('delivered3@example.test', 'false', 'true', 'false')`)
	res := b.stage(service.VerifiedStageInput{Name: "update", ListIDs: []string{"newsletter"}, ExistingContacts: domain.ExistingContactsUpdate, Contacts: []*domain.Contact{
		flagged("delivered1@example.test", "false", "true", "FALSE"),
		flagged("delivered2@example.test", "YES", "no", "1"),
		flagged("delivered3@example.test", "false", "true", "false"),
		flagged("delivered4@example.test", " True ", "", ""),
	}})
	// The casino excludes somebody after the file was staged and before they are written.
	hook.before = func(call int) {
		if call == 1 {
			b.exec(`UPDATE contacts SET custom_string_3 = 'true' WHERE email = 'delivered3@example.test'`)
		}
	}

	b.run(60, 10*time.Second, func() bool { return b.job(res.JobID).State == domain.EmailValidationJobFinished })

	job := b.job(res.JobID)
	require.Equal(t, domain.EmailValidationJobFinished, job.State, "%+v", job.Counts())
	assert.Equal(t, "true false true", b.flags("delivered1@example.test"), "nothing is loosened")
	assert.Equal(t, "true false true", b.flags("delivered2@example.test"), "everything may become stricter, in the casino's spelling")
	assert.Equal(t, "true true false", b.flags("delivered3@example.test"), "the flag set while the upload ran stands")
	assert.Equal(t, "true - -", b.flags("delivered4@example.test"), "a new person, in the casino's spelling")
	assert.Equal(t, 2, job.KeptStricter)
	assert.Empty(t, job.RejectReasons, "it is no reject reason")
	assert.Equal(t, 4, job.Counts().Inserted)
	view, err := b.svc.GetJob(b.ctx, evWS, res.JobID)
	require.NoError(t, err)
	assert.Equal(t, 2, view.Job.KeptStricter)
}

func TestUploadTheStrictRowOfAPersonWins(t *testing.T) {
	strict, loose := []string{"true", "false", "true"}, []string{"false", "true", "false"}
	row := func(email string, v []string) *domain.Contact { return flagged(email, v[0], v[1], v[2]) }

	t.Run("both in one call, in either order", func(t *testing.T) {
		b := newEvBed(t, "UTC", defaultEvSettings())
		b.newsletter()
		b.realContacts()
		res := b.stage(service.VerifiedStageInput{Name: "twice", ListIDs: []string{"newsletter"}, Contacts: []*domain.Contact{
			row("delivered1@example.test", strict), row("delivered1@example.test", loose),
			row("delivered2@example.test", loose), row("delivered2@example.test", strict)}})
		require.Equal(t, 2, res.DuplicatesInFile)
		b.run(60, 10*time.Second, func() bool { return b.job(res.JobID).State == domain.EmailValidationJobFinished })
		assert.Equal(t, "true false true", b.flags("delivered1@example.test"))
		assert.Equal(t, "true false true", b.flags("delivered2@example.test"))
	})

	t.Run("in two calls of one file, before and after the person was written", func(t *testing.T) {
		b := newEvBed(t, "UTC", defaultEvSettings())
		b.newsletter()
		b.realContacts()
		first := b.stage(service.VerifiedStageInput{Name: "parts", ListIDs: []string{"newsletter"}, ExistingContacts: domain.ExistingContactsUpdate, Contacts: []*domain.Contact{
			row("delivered1@example.test", loose), row("delivered3@example.test", loose), row("delivered4@example.test", strict)}})
		b.stage(service.VerifiedStageInput{JobID: first.JobID, Contacts: []*domain.Contact{row("delivered1@example.test", strict), row("delivered2@example.test", loose)}})
		b.run(5, 10*time.Second, func() bool { return b.count(`SELECT COUNT(*) FROM contacts`) == 4 })
		require.Equal(t, "true false true", b.flags("delivered1@example.test"), "the waiting row was tightened")
		require.Equal(t, "false true false", b.flags("delivered3@example.test"))

		b.stage(service.VerifiedStageInput{JobID: first.JobID, Contacts: []*domain.Contact{
			row("delivered3@example.test", strict), row("delivered4@example.test", loose), row("delivered5@example.test", loose)}})
		assert.Equal(t, "true false true", b.flags("delivered3@example.test"), "already written: the contact is tightened")
		assert.Equal(t, "true false true", b.flags("delivered4@example.test"), "and a later loose row changes nothing")
		assert.Equal(t, "false true false", b.flags("delivered2@example.test"), "nobody else is touched")
	})

	t.Run("a person left alone as already a contact stays alone", func(t *testing.T) {
		b := newEvBed(t, "UTC", defaultEvSettings())
		b.newsletter()
		b.realContacts()
		b.seedContact("delivered1@example.test", "Old")
		first := b.stage(service.VerifiedStageInput{Name: "skip", ListIDs: []string{"newsletter"}, Contacts: []*domain.Contact{row("delivered1@example.test", loose), row("delivered2@example.test", loose)}})
		b.stage(service.VerifiedStageInput{JobID: first.JobID, Contacts: []*domain.Contact{row("delivered1@example.test", strict)}})
		assert.Equal(t, "- - -", b.flags("delivered1@example.test"))
	})
}

// Rows an older version of the server staged hold the spelling of the file: it is settled when they
// are written.
func TestUploadSettlesTheSpellingOfRowsStagedBefore(t *testing.T) {
	b := newEvBed(t, "UTC", defaultEvSettings())
	b.newsletter()
	b.realContacts()
	res := b.stage(service.VerifiedStageInput{Name: "old", ListIDs: []string{"newsletter"}, Contacts: []*domain.Contact{flagged("delivered1@example.test", "true", "false", "true")}})
	b.exec(`UPDATE email_validation_rows SET contact = contact || '{"custom_string_3": " TRUE", "custom_string_4": "No", "custom_string_5": "1"}'`)
	b.run(60, 10*time.Second, func() bool { return b.job(res.JobID).State == domain.EmailValidationJobFinished })
	assert.Equal(t, "true false true", b.flags("delivered1@example.test"))
}

// Somebody who may not be mailed joins none of the upload's lists, judged on what the CRM holds after
// the write: the file's word, the casino's, or the one the casino set while the upload ran. They are
// updated like the others, and nobody is taken off a list.
func TestUploadLeavesProtectedPeopleOffItsLists(t *testing.T) {
	b := newEvBed(t, "UTC", defaultEvSettings())
	b.exec(`INSERT INTO lists (id, name, is_double_optin, is_public) VALUES ('newsletter', 'News', false, false), ('vip', 'VIP', false, false)`)
	hook := b.realContacts()
	b.exec(`INSERT INTO contacts (email, custom_string_3, custom_string_4, custom_string_5) VALUES
		('delivered1@example.test', 'true', NULL, NULL), ('delivered2@example.test', NULL, 'false', NULL), ('delivered3@example.test', NULL, NULL, 'true'),
		('delivered4@example.test', 'false', 'true', 'false'), ('delivered5@example.test', 'false', 'true', 'false')`)
	b.exec(`INSERT INTO contact_lists (email, list_id, status) VALUES ('delivered1@example.test', 'vip', 'active')`)
	named := func(contact *domain.Contact) *domain.Contact {
		contact.FirstName = &domain.NullableString{String: "New"}
		return contact
	}
	res := b.stage(service.VerifiedStageInput{Name: "update", ListIDs: []string{"newsletter", "vip"}, ExistingContacts: domain.ExistingContactsUpdate, Contacts: []*domain.Contact{
		named(flagged("delivered1@example.test", "false", "true", "false")), named(flagged("delivered2@example.test", "", "", "")),
		named(flagged("delivered3@example.test", "", "", "")), named(flagged("delivered4@example.test", "", "", "")),
		named(flagged("delivered5@example.test", "", "", "")), named(flagged("delivered6@example.test", "yes", "", "")),
		named(flagged("delivered7@example.test", "", "", "")),
	}})
	hook.before = func(call int) {
		if call == 1 {
			b.exec(`UPDATE contacts SET custom_string_5 = 'true' WHERE email = 'delivered5@example.test'`)
		}
	}

	b.run(60, 10*time.Second, func() bool { return b.job(res.JobID).State == domain.EmailValidationJobFinished })

	lists := func(email string) int { return b.memberships(email) }
	assert.Equal(t, 1, lists("delivered1@example.test"), "self-excluded: joins none, and stays on the one they were on")
	assert.Equal(t, 0, lists("delivered2@example.test"), "marketing not allowed")
	assert.Equal(t, 0, lists("delivered3@example.test"), "account disabled")
	assert.Equal(t, 2, lists("delivered4@example.test"), "nothing protects them: both lists")
	assert.Equal(t, 0, lists("delivered5@example.test"), "disabled while the upload ran")
	assert.Equal(t, 0, lists("delivered6@example.test"), "a new person the file itself calls self-excluded")
	assert.Equal(t, 2, lists("delivered7@example.test"), "a new person nobody protects")
	assert.Equal(t, 0, b.subscribedEvents("delivered3@example.test", "newsletter"), "nothing a flow could start on")
	assert.Equal(t, 7, b.count(`SELECT COUNT(*) FROM contacts WHERE first_name = 'New'`), "they are all updated")

	view, err := b.svc.GetJob(b.ctx, evWS, res.JobID)
	require.NoError(t, err)
	assert.Equal(t, 5, view.Job.LeftOffLists)
	assert.Equal(t, 1, view.Job.KeptStricter)
	assert.Equal(t, 7, view.Job.Counts.Inserted)
	assert.Empty(t, view.Job.Rejects)
}

// The default upload leaves existing contacts alone: the new ones are judged by the file alone.
func TestUploadThatSkipsContactsLeavesANewProtectedPersonOff(t *testing.T) {
	b := newEvBed(t, "UTC", defaultEvSettings())
	b.newsletter()
	b.realContacts()
	res := b.stage(service.VerifiedStageInput{Name: "new", ListIDs: []string{"newsletter"}, Contacts: []*domain.Contact{
		flagged("delivered1@example.test", "", "no", ""), flagged("delivered2@example.test", "false", "true", "false")}})
	b.run(60, 10*time.Second, func() bool { return b.job(res.JobID).State == domain.EmailValidationJobFinished })
	assert.Equal(t, 0, b.memberships("delivered1@example.test"))
	assert.Equal(t, 1, b.memberships("delivered2@example.test"))
	assert.Equal(t, 1, b.job(res.JobID).LeftOffLists)
}

// An upload with no list has none to be left off.
func TestUploadWithNoListLeavesNobodyOff(t *testing.T) {
	b := newEvBed(t, "UTC", defaultEvSettings())
	b.realContacts()
	res := b.stage(service.VerifiedStageInput{Name: "no list", Contacts: []*domain.Contact{flagged("delivered1@example.test", "true", "", "")}})
	b.run(60, 10*time.Second, func() bool { return b.job(res.JobID).State == domain.EmailValidationJobFinished })
	require.Equal(t, 1, b.job(res.JobID).Counts().Inserted)
	assert.Zero(t, b.job(res.JobID).LeftOffLists)
}
