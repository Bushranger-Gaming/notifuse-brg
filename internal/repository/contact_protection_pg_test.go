package repository

// Real-PostgreSQL checks that an import never loosens what protects a person already in the CRM.

import (
	"context"
	"database/sql"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Notifuse/notifuse/internal/domain"
)

// protectedContact is a contact whose one protecting field holds the value (nil for none).
func protectedContact(email, field string, value *domain.NullableString) *domain.Contact {
	contact := &domain.Contact{Email: email}
	for i, slot := range contact.CustomStringSlots() {
		if domain.CustomFieldColumnNames()[i] == field {
			*slot = value
		}
	}
	return contact
}

func TestImportFillsOrTightensAProtectionAndNeverLoosensIt(t *testing.T) {
	senders, db := newSenderDomainPG(t)
	repo := NewContactRepository(senders.workspaceRepo)
	ctx := context.Background()
	protection := domain.DefaultSendingRules().ContactProtection()
	text := func(v string) *domain.NullableString { return &domain.NullableString{String: v} }

	for _, field := range []struct{ name, strict, loose string }{
		{"custom_string_3", "true", "false"}, {"custom_string_4", "false", "true"}, {"custom_string_5", "true", "false"},
	} {
		for i, c := range []struct {
			what     string
			stored   interface{}
			imported *domain.NullableString
			want     interface{}
			kept     bool
		}{
			{"strict stays against loose", field.strict, text(field.loose), field.strict, true},
			{"strict stays against strict", field.strict, text(field.strict), field.strict, false},
			{"strict stays when the file says nothing", field.strict, nil, field.strict, false},
			{"strict stays against an empty cell", field.strict, &domain.NullableString{IsNull: true}, field.strict, false},
			{"strict stays against a blank", field.strict, text("  "), field.strict, false},
			{"strict stays against an unknown word", field.strict, text("maybe"), field.strict, true},
			{"a strict value spelled otherwise stays too", " " + map[string]string{"true": "YES", "false": "No"}[field.strict], text(field.loose), " " + map[string]string{"true": "YES", "false": "No"}[field.strict], true},
			{"loose becomes strict", field.loose, text(field.strict), field.strict, false},
			{"loose stays loose", field.loose, text(field.loose), field.loose, false},
			{"loose stays when the file says nothing", field.loose, nil, field.loose, false},
			{"empty is filled with strict", nil, text(field.strict), field.strict, false},
			{"empty is filled with loose", nil, text(field.loose), field.loose, false},
			{"a stored blank is empty", "", text(field.loose), field.loose, false},
			{"empty stays empty", nil, nil, nil, false},
		} {
			t.Run(field.name+": "+c.what, func(t *testing.T) {
				for _, path := range []string{"import", "upload"} {
					email := fmt.Sprintf("p%d-%s-%s@example.com", i, path, field.name)
					_, err := db.Exec(`INSERT INTO contacts (email, first_name, `+field.name+`) VALUES ($1, 'Old', $2)`, email, c.stored)
					require.NoError(t, err)
					contact := protectedContact(email, field.name, c.imported)
					contact.FirstName = text("New")
					protection.Settle(contact)

					var kept bool
					if path == "import" {
						results, err := repo.BulkUpsertContactsProtected(ctx, senderDomainPGWorkspace, []*domain.Contact{contact}, nil, protection)
						require.NoError(t, err)
						require.Len(t, results, 1)
						assert.False(t, results[0].IsNew)
						kept = results[0].KeptStricter
					} else {
						tx, err := db.BeginTx(ctx, nil)
						require.NoError(t, err)
						outcome, err := repo.WriteVerifiedContacts(ctx, tx, domain.VerifiedContactsWrite{Contacts: []*domain.Contact{contact}, Protection: protection})
						require.NoError(t, err)
						require.NoError(t, tx.Commit())
						kept = len(outcome.KeptStricter) == 1
					}

					var got sql.NullString
					var name string
					require.NoError(t, db.QueryRow(`SELECT `+field.name+`, first_name FROM contacts WHERE email = $1`, email).Scan(&got, &name))
					if c.want == nil {
						assert.False(t, got.Valid, path)
					} else {
						assert.Equal(t, c.want, got.String, path)
					}
					assert.Equal(t, c.kept, kept, "%s: counted", path)
					assert.Equal(t, "New", name, "%s: the other fields are written as ever", path)
				}
			})
		}
	}
}

// A rule with several strict words: one of them stored is not swapped for another by a file.
func TestImportLeavesTheCasinosOwnStrictWord(t *testing.T) {
	senders, db := newSenderDomainPG(t)
	repo := NewContactRepository(senders.workspaceRepo)
	rules := domain.DefaultSendingRules()
	rules.CancelOnRelease.Checks[0].BlockIfEquals = []string{"excluded", "cooling off"}
	_, err := db.Exec(`INSERT INTO contacts (email, custom_string_3) VALUES ('a@example.com', 'excluded')`)
	require.NoError(t, err)
	_, err = repo.BulkUpsertContactsProtected(context.Background(), senderDomainPGWorkspace,
		[]*domain.Contact{protectedContact("a@example.com", "custom_string_3", &domain.NullableString{String: "cooling off"})}, nil, rules.ContactProtection())
	require.NoError(t, err)
	var got string
	require.NoError(t, db.QueryRow(`SELECT custom_string_3 FROM contacts`).Scan(&got))
	assert.Equal(t, "excluded", got)
}

// The casino sets the flag while the import is being written: the import waits for that write and
// then reads the row as it is.
func TestImportSeesAFlagSetWhileItWaited(t *testing.T) {
	senders, db := newSenderDomainPG(t)
	repo := NewContactRepository(senders.workspaceRepo)
	ctx := context.Background()
	_, err := db.Exec(`INSERT INTO contacts (email, custom_string_3) VALUES ('a@example.com', 'false')`)
	require.NoError(t, err)
	casino, err := db.BeginTx(ctx, nil)
	require.NoError(t, err)
	_, err = casino.Exec(`UPDATE contacts SET custom_string_3 = 'true' WHERE email = 'a@example.com'`)
	require.NoError(t, err)

	done := make(chan error, 1)
	var results []domain.BulkUpsertResult
	go func() {
		var err error
		results, err = repo.BulkUpsertContactsProtected(ctx, senderDomainPGWorkspace,
			[]*domain.Contact{protectedContact("a@example.com", "custom_string_3", &domain.NullableString{String: "false"})}, nil, domain.DefaultSendingRules().ContactProtection())
		done <- err
	}()
	select {
	case <-done:
		t.Fatal("the import did not wait for the casino's write")
	case <-time.After(300 * time.Millisecond):
	}
	require.NoError(t, casino.Commit())
	require.NoError(t, <-done)

	var got string
	require.NoError(t, db.QueryRow(`SELECT custom_string_3 FROM contacts WHERE email = 'a@example.com'`).Scan(&got))
	assert.Equal(t, "true", got)
	assert.True(t, results[0].KeptStricter)
}

// The sync's write (its API key) has no protection: it sets the fields both ways, as before.
func TestTheSyncsOwnWriteSetsTheProtectionBothWays(t *testing.T) {
	senders, db := newSenderDomainPG(t)
	repo := NewContactRepository(senders.workspaceRepo)
	for _, value := range []string{"true", "false", "true", "false"} {
		contact := protectedContact("a@example.com", "custom_string_3", &domain.NullableString{String: value})
		contact.CustomString4, contact.CustomString5 = &domain.NullableString{String: value}, &domain.NullableString{String: value}
		_, err := repo.BulkUpsertContacts(context.Background(), senderDomainPGWorkspace, []*domain.Contact{contact})
		require.NoError(t, err)
		var got string
		require.NoError(t, db.QueryRow(`SELECT custom_string_3 || ' ' || custom_string_4 || ' ' || custom_string_5 FROM contacts`).Scan(&got))
		assert.Equal(t, value+" "+value+" "+value, got)
	}
}

// A workspace whose rule names another kind of field is protected on it all the same.
func TestImportProtectsAFieldThatIsNoText(t *testing.T) {
	senders, db := newSenderDomainPG(t)
	repo := NewContactRepository(senders.workspaceRepo)
	rules := domain.DefaultSendingRules()
	rules.CancelOnRelease.Checks[0] = domain.CancelOnReleaseCheck{Field: "custom_number_1", BlockIfEquals: []string{"9"}}
	_, err := db.Exec(`INSERT INTO contacts (email, custom_number_1) VALUES ('a@example.com', 9), ('b@example.com', 2)`)
	require.NoError(t, err)
	number := func(v float64) *domain.NullableFloat64 { return &domain.NullableFloat64{Float64: v} }
	_, err = repo.BulkUpsertContactsProtected(context.Background(), senderDomainPGWorkspace, []*domain.Contact{
		{Email: "a@example.com", CustomNumber1: number(1)}, {Email: "b@example.com", CustomNumber1: number(9)}}, nil, rules.ContactProtection())
	require.NoError(t, err)
	var a, b float64
	require.NoError(t, db.QueryRow(`SELECT (SELECT custom_number_1 FROM contacts WHERE email = 'a@example.com'), (SELECT custom_number_1 FROM contacts WHERE email = 'b@example.com')`).Scan(&a, &b))
	assert.Equal(t, []float64{9, 9}, []float64{a, b})
}
