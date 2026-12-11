//go:build integration

package integration

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/Notifuse/notifuse/config"
	"github.com/Notifuse/notifuse/internal/app"
	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/tests/testutil"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// addressCheckEnv is a signed-in owner of a fresh workspace with one list, on the real Postgres.
type addressCheckEnv struct {
	t       *testing.T
	suite   *testutil.IntegrationTestSuite
	client  *testutil.APIClient
	factory *testutil.TestDataFactory
	ws      *domain.Workspace
	list    *domain.List
	db      *sql.DB
	tag     string
}

func newAddressCheckEnv(t *testing.T, appFactory func(*config.Config) testutil.AppInterface) *addressCheckEnv {
	t.Helper()
	testutil.SkipIfShort(t)
	testutil.SetupTestEnvironment()
	t.Cleanup(testutil.CleanupTestEnvironment)

	suite := testutil.NewIntegrationTestSuite(t, appFactory)
	t.Cleanup(suite.Cleanup)

	user, err := suite.DataFactory.CreateUser()
	require.NoError(t, err)
	ws, err := suite.DataFactory.CreateWorkspace()
	require.NoError(t, err)
	require.NoError(t, suite.DataFactory.AddUserToWorkspace(user.ID, ws.ID, "owner"))
	require.NoError(t, suite.APIClient.Login(user.Email, "password"))
	suite.APIClient.SetWorkspaceID(ws.ID)
	list, err := suite.DataFactory.CreateList(ws.ID)
	require.NoError(t, err)
	db, err := suite.DataFactory.GetWorkspaceDB(ws.ID)
	require.NoError(t, err)

	return &addressCheckEnv{t: t, suite: suite, client: suite.APIClient, factory: suite.DataFactory,
		ws: ws, list: list, db: db, tag: uuid.New().String()[:8]}
}

// addr is an address only this run uses.
func (e *addressCheckEnv) addr(local, domainName string) string {
	return fmt.Sprintf("%s-%s@%s", local, e.tag, domainName)
}

// call posts to an endpoint and returns the status and the decoded body.
func (e *addressCheckEnv) call(path string, body map[string]interface{}) (int, map[string]interface{}) {
	e.t.Helper()
	body["workspace_id"] = e.ws.ID
	resp, err := e.client.Post(path, body)
	require.NoError(e.t, err)
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(resp.Body)
	require.NoError(e.t, err)
	var decoded map[string]interface{}
	_ = json.Unmarshal(raw, &decoded)
	return resp.StatusCode, decoded
}

func (e *addressCheckEnv) importRows(extra map[string]interface{}, contacts ...map[string]interface{}) (int, map[string]interface{}) {
	e.t.Helper()
	body := map[string]interface{}{"contacts": contacts}
	for k, v := range extra {
		body[k] = v
	}
	return e.call("/api/contacts.import", body)
}

func (e *addressCheckEnv) contactExists(email string) bool {
	var n int
	require.NoError(e.t, e.db.QueryRow(`SELECT COUNT(*) FROM contacts WHERE email = $1`, email).Scan(&n))
	return n == 1
}

type storedCheck struct {
	Status string
	Reason sql.NullString
	Source sql.NullString
	At     sql.NullTime
}

func (e *addressCheckEnv) storedCheck(email string) storedCheck {
	e.t.Helper()
	var c storedCheck
	require.NoError(e.t, e.db.QueryRow(
		`SELECT email_check_status, email_check_reason, email_check_source, email_check_at FROM contacts WHERE email = $1`, email).
		Scan(&c.Status, &c.Reason, &c.Source, &c.At), "no contact %s", email)
	return c
}

func (e *addressCheckEnv) listStatus(email string) (string, bool) {
	var status string
	err := e.db.QueryRow(`SELECT status FROM contact_lists WHERE email = $1 AND list_id = $2`, email, e.list.ID).Scan(&status)
	if err == sql.ErrNoRows {
		return "", false
	}
	require.NoError(e.t, err)
	return status, true
}

func rejectedRows(t *testing.T, body map[string]interface{}) map[int]map[string]interface{} {
	t.Helper()
	raw, ok := body["rejected"].([]interface{})
	require.True(t, ok, "the answer carries a rejected array: %v", body)
	rows := map[int]map[string]interface{}{}
	for _, item := range raw {
		row := item.(map[string]interface{})
		rows[int(row["row"].(float64))] = row
	}
	return rows
}

// TestAddressCheck_Import is the check end to end on real Postgres: the console's CSV import
// path (contacts.import), the API upsert and lists.subscribe, with the workspace's own facts
// (suppressions, delivery history) read from the database. The harness runs the rules without DNS
// (its config is built by hand), so every domain here is judged by the other rules; the DNS rules
// have their own test below.
func TestAddressCheck_Import(t *testing.T) {
	e := newAddressCheckEnv(t, func(cfg *config.Config) testutil.AppInterface { return app.NewApp(cfg) })

	// A suppression for an address that has no contact at all: the memory the import reads.
	blocked := e.addr("blocked", "example.com")
	status, _ := e.call("/api/contactLists.suppress", map[string]interface{}{"emails": []string{blocked}, "status": "bounced"})
	require.Equal(t, http.StatusOK, status)

	// A contact with a delivered message on record: the mailbox is known to work.
	known := e.addr("known", "example.com")
	_, err := e.factory.CreateContact(e.ws.ID, testutil.WithContactEmail(known))
	require.NoError(t, err)
	template, err := e.factory.CreateTemplate(e.ws.ID)
	require.NoError(t, err)
	_, err = e.factory.CreateMessageHistory(e.ws.ID,
		testutil.WithMessageContact(known), testutil.WithMessageTemplate(template.ID), testutil.WithMessageDelivered(true))
	require.NoError(t, err)

	t.Run("a mixed batch imports the valid and risky rows and answers with the rest", func(t *testing.T) {
		okRow := e.addr("ok", "example.com")
		roleRow := fmt.Sprintf("info+%s@example.com", e.tag) // a +tag does not hide a role name
		typoRow := e.addr("slip", "gmial.com")
		tempRow := e.addr("temp", "mailinator.com")
		syntaxRow := "not an address " + e.tag

		code, body := e.importRows(
			map[string]interface{}{"subscribe_to_lists": []string{e.list.ID}},
			map[string]interface{}{"email": okRow, "first_name": "Ok"},
			map[string]interface{}{"email": typoRow},
			map[string]interface{}{"email": tempRow},
			map[string]interface{}{"email": syntaxRow},
			map[string]interface{}{"email": blocked},
			map[string]interface{}{"email": roleRow},
			map[string]interface{}{"email": known},
		)

		require.Equal(t, http.StatusOK, code, "%v", body)
		operations := body["operations"].([]interface{})
		assert.Len(t, operations, 3, "the ok, role and known rows are written")
		for _, op := range operations {
			assert.NotEqual(t, "error", op.(map[string]interface{})["action"], "%v", op)
		}

		rows := rejectedRows(t, body)
		require.Len(t, rows, 4)
		assert.Equal(t, "disposable", rows[2]["reason_code"])
		assert.Equal(t, typoRow, rows[2]["email"])
		assert.Equal(t, "", rows[2]["suggestion"], "AfterShip lists gmial.com as disposable and offers no suggestion for it")
		assert.NotEmpty(t, rows[2]["reason"])
		assert.Equal(t, "disposable", rows[3]["reason_code"])
		assert.Equal(t, "", rows[3]["suggestion"])
		assert.Equal(t, "syntax", rows[4]["reason_code"])
		assert.Equal(t, "suppressed_bounced", rows[5]["reason_code"])

		for _, rejected := range []string{typoRow, tempRow, syntaxRow, blocked} {
			assert.False(t, e.contactExists(rejected), "%s must not be stored", rejected)
			_, subscribed := e.listStatus(rejected)
			assert.False(t, subscribed, "%s must not be subscribed", rejected)
		}

		ok := e.storedCheck(okRow)
		assert.Equal(t, "risky", ok.Status)
		assert.Equal(t, "mailbox_unknown", ok.Reason.String)
		assert.Equal(t, "import_rules", ok.Source.String)
		assert.True(t, ok.At.Valid)
		assert.Equal(t, "role", e.storedCheck(roleRow).Reason.String)
		knownCheck := e.storedCheck(known)
		assert.Equal(t, "valid", knownCheck.Status, "a delivery on record makes the address valid")
		assert.Equal(t, "delivery_history", knownCheck.Source.String)
		assert.False(t, knownCheck.Reason.Valid)

		for _, imported := range []string{okRow, roleRow, known} {
			listStatus, subscribed := e.listStatus(imported)
			assert.True(t, subscribed, "%s is subscribed", imported)
			assert.Equal(t, "active", listStatus)
		}
	})

	t.Run("an import in which every row is rejected is a 200 with every row", func(t *testing.T) {
		code, body := e.importRows(nil,
			map[string]interface{}{"email": e.addr("a", "gmial.com")},
			map[string]interface{}{"email": e.addr("b", "yahooo.com")},
		)

		require.Equal(t, http.StatusOK, code, "%v", body)
		assert.Empty(t, body["operations"])
		rows := rejectedRows(t, body)
		require.Len(t, rows, 2)
		assert.Equal(t, e.addr("b", "yahoo.com"), rows[2]["suggestion"])
	})

	t.Run("a batch with nothing rejected carries an empty rejected array", func(t *testing.T) {
		code, body := e.importRows(nil, map[string]interface{}{"email": e.addr("fine", "example.com")})

		require.Equal(t, http.StatusOK, code)
		assert.Equal(t, []interface{}{}, body["rejected"])
	})

	t.Run("mark_only imports every row, marks the invalid ones and never subscribes them", func(t *testing.T) {
		okRow := e.addr("casino-ok", "example.com")
		typoRow := e.addr("casino-slip", "gmial.com")
		tempRow := e.addr("casino-temp", "mailinator.com")

		code, body := e.importRows(
			map[string]interface{}{"email_check": "mark_only", "subscribe_to_lists": []string{e.list.ID}},
			map[string]interface{}{"email": okRow},
			map[string]interface{}{"email": typoRow},
			map[string]interface{}{"email": tempRow},
			map[string]interface{}{"email": blocked},
		)

		require.Equal(t, http.StatusOK, code, "%v", body)
		assert.Empty(t, body["rejected"], "mark_only rejects nothing it can store")
		assert.Len(t, body["operations"], 4)

		assert.Equal(t, "risky", e.storedCheck(okRow).Status)
		assert.Equal(t, "invalid", e.storedCheck(typoRow).Status)
		assert.Equal(t, "disposable", e.storedCheck(typoRow).Reason.String)
		assert.Equal(t, "disposable", e.storedCheck(tempRow).Reason.String)
		assert.Equal(t, "suppressed_bounced", e.storedCheck(blocked).Reason.String)

		_, okSubscribed := e.listStatus(okRow)
		assert.True(t, okSubscribed)
		for _, invalid := range []string{typoRow, tempRow, blocked} {
			_, subscribed := e.listStatus(invalid)
			assert.False(t, subscribed, "%s is invalid and must stay off every list", invalid)
		}
	})

	t.Run("a refusal of the mode is a 400 and imports nothing", func(t *testing.T) {
		code, _ := e.importRows(map[string]interface{}{"email_check": "skip"}, map[string]interface{}{"email": e.addr("never", "example.com")})

		assert.Equal(t, http.StatusBadRequest, code)
		assert.False(t, e.contactExists(e.addr("never", "example.com")))
	})

	t.Run("a result of a background validator survives a re-import, but a hard fact overwrites it", func(t *testing.T) {
		validated := e.addr("validated", "example.com")
		code, _ := e.importRows(nil, map[string]interface{}{"email": validated})
		require.Equal(t, http.StatusOK, code)
		_, err := e.db.Exec(`UPDATE contacts SET email_check_status = 'valid', email_check_reason = NULL,
			email_check_source = 'unione_validation', email_check_at = NOW() WHERE email = $1`, validated)
		require.NoError(t, err)

		// The import's rules know less than the validator that asked the provider.
		code, _ = e.importRows(nil, map[string]interface{}{"email": validated})
		require.Equal(t, http.StatusOK, code)
		kept := e.storedCheck(validated)
		assert.Equal(t, "valid", kept.Status)
		assert.Equal(t, "unione_validation", kept.Source.String)

		// A hard bounce reported since is a fact the validator did not have.
		status, _ := e.call("/api/contactLists.suppress", map[string]interface{}{"emails": []string{validated}, "status": "bounced"})
		require.Equal(t, http.StatusOK, status)
		code, body := e.importRows(map[string]interface{}{"email_check": "mark_only"}, map[string]interface{}{"email": validated})
		require.Equal(t, http.StatusOK, code, "%v", body)
		after := e.storedCheck(validated)
		assert.Equal(t, "invalid", after.Status)
		assert.Equal(t, "suppressed_bounced", after.Reason.String)
		assert.Equal(t, "import_rules", after.Source.String)
	})

	t.Run("the contact API returns the four check fields", func(t *testing.T) {
		target := e.addr("shown", "example.com")
		code, _ := e.importRows(nil, map[string]interface{}{"email": target})
		require.Equal(t, http.StatusOK, code)

		var listed struct {
			Contacts []struct {
				Email            string `json:"email"`
				EmailCheckStatus string `json:"email_check_status"`
				EmailCheckReason string `json:"email_check_reason"`
				EmailCheckSource string `json:"email_check_source"`
				EmailCheckAt     string `json:"email_check_at"`
			} `json:"contacts"`
		}
		require.NoError(t, e.client.GetJSON("/api/contacts.list?workspace_id="+e.ws.ID+"&email="+target, &listed))
		require.Len(t, listed.Contacts, 1)
		assert.Equal(t, "risky", listed.Contacts[0].EmailCheckStatus)
		assert.Equal(t, "mailbox_unknown", listed.Contacts[0].EmailCheckReason)
		assert.Equal(t, "import_rules", listed.Contacts[0].EmailCheckSource)
		assert.NotEmpty(t, listed.Contacts[0].EmailCheckAt)

		var single struct {
			Contact struct {
				EmailCheckStatus string `json:"email_check_status"`
			} `json:"contact"`
		}
		require.NoError(t, e.client.GetJSON("/api/contacts.getByEmail?workspace_id="+e.ws.ID+"&email="+target, &single))
		assert.Equal(t, "risky", single.Contact.EmailCheckStatus)
	})
}

func TestAddressCheck_Upsert(t *testing.T) {
	e := newAddressCheckEnv(t, func(cfg *config.Config) testutil.AppInterface { return app.NewApp(cfg) })

	t.Run("a typo domain is a 200 with action rejected and nothing is stored", func(t *testing.T) {
		typo := e.addr("slip", "gmial.com")

		code, body := e.call("/api/contacts.upsert", map[string]interface{}{"contact": map[string]interface{}{"email": typo}})

		require.Equal(t, http.StatusOK, code, "%v", body)
		assert.Equal(t, "rejected", body["action"])
		rows := rejectedRows(t, body)
		require.Len(t, rows, 1)
		assert.Equal(t, "disposable", rows[1]["reason_code"])
		assert.Equal(t, "", rows[1]["suggestion"])
		assert.False(t, e.contactExists(typo))
	})

	// An address that is not an address is the check's to answer (reason `syntax`), in a 200, as
	// for an import row; it used to be refused as a malformed request before the check ran.
	for _, mode := range []string{"", "mark_only"} {
		t.Run("an address that is not an address is a 200 rejected with reason syntax, mode "+mode+", and nothing is stored", func(t *testing.T) {
			malformed := "Not An Address " + e.tag
			body := map[string]interface{}{"contact": map[string]interface{}{"email": malformed, "first_name": "Sam"}}
			if mode != "" {
				body["email_check"] = mode
			}

			code, answer := e.call("/api/contacts.upsert", body)

			require.Equal(t, http.StatusOK, code, "%v", answer)
			assert.Equal(t, "rejected", answer["action"])
			rows := rejectedRows(t, answer)
			require.Len(t, rows, 1)
			assert.Equal(t, "syntax", rows[1]["reason_code"])
			assert.Equal(t, strings.ToLower(malformed), rows[1]["email"], "the address as the check saw it")
			var stored int
			require.NoError(t, e.db.QueryRow(`SELECT COUNT(*) FROM contacts WHERE email LIKE $1`, "%"+e.tag).Scan(&stored))
			assert.Zero(t, stored, "no contact was written")
		})
	}

	t.Run("a contact with no address is still a 400", func(t *testing.T) {
		code, _ := e.call("/api/contacts.upsert", map[string]interface{}{"contact": map[string]interface{}{"first_name": "Sam"}})

		assert.Equal(t, http.StatusBadRequest, code)
	})

	t.Run("a risky address is stored and marked", func(t *testing.T) {
		target := fmt.Sprintf("info+%s@example.com", e.tag)

		code, body := e.call("/api/contacts.upsert", map[string]interface{}{"contact": map[string]interface{}{"email": target}})

		require.Equal(t, http.StatusOK, code, "%v", body)
		assert.Equal(t, "create", body["action"])
		check := e.storedCheck(target)
		assert.Equal(t, "risky", check.Status)
		assert.Equal(t, "role", check.Reason.String)
		stored := body["contact"].(map[string]interface{})
		assert.Equal(t, "risky", stored["email_check_status"], "the answer reads the row back, check fields included")
	})

	t.Run("mark_only stores an invalid address, marked invalid", func(t *testing.T) {
		typo := e.addr("casino-slip", "gmial.com")

		code, body := e.call("/api/contacts.upsert", map[string]interface{}{
			"email_check": "mark_only",
			"contact":     map[string]interface{}{"email": typo},
		})

		require.Equal(t, http.StatusOK, code, "%v", body)
		assert.Equal(t, "create", body["action"])
		assert.Equal(t, "invalid", e.storedCheck(typo).Status)
	})

	t.Run("an edit of a stored contact is not held up by a bounce reported since", func(t *testing.T) {
		target := e.addr("edited", "example.com")
		code, _ := e.call("/api/contacts.upsert", map[string]interface{}{"contact": map[string]interface{}{"email": target}})
		require.Equal(t, http.StatusOK, code)
		status, _ := e.call("/api/contactLists.suppress", map[string]interface{}{"emails": []string{target}, "status": "bounced"})
		require.Equal(t, http.StatusOK, status)

		// What the console's drawer sends when an operator corrects a name.
		code, body := e.call("/api/contacts.upsert", map[string]interface{}{
			"email_check": "mark_only",
			"contact":     map[string]interface{}{"email": target, "first_name": "Corrected"},
		})

		require.Equal(t, http.StatusOK, code, "%v", body)
		assert.Equal(t, "update", body["action"])
		assert.Equal(t, "invalid", e.storedCheck(target).Status)
	})
}

func TestAddressCheck_Subscribe(t *testing.T) {
	e := newAddressCheckEnv(t, func(cfg *config.Config) testutil.AppInterface { return app.NewApp(cfg) })

	t.Run("a rejected address creates no contact and no membership", func(t *testing.T) {
		typo := e.addr("slip", "gmial.com")

		code, body := e.call("/api/lists.subscribe", map[string]interface{}{
			"contact":  map[string]interface{}{"email": typo},
			"list_ids": []string{e.list.ID},
		})

		require.Equal(t, http.StatusOK, code, "%v", body)
		assert.Equal(t, true, body["success"])
		assert.Empty(t, body["contact_lists"])
		rows := rejectedRows(t, body)
		require.Len(t, rows, 1)
		assert.Equal(t, "disposable", rows[1]["reason_code"])
		assert.False(t, e.contactExists(typo))
	})

	t.Run("an address that is not an address is answered by the check, not by a generic 400", func(t *testing.T) {
		malformed := "not an address " + e.tag

		code, body := e.call("/api/lists.subscribe", map[string]interface{}{
			"contact":  map[string]interface{}{"email": malformed},
			"list_ids": []string{e.list.ID},
		})

		require.Equal(t, http.StatusOK, code, "%v", body)
		assert.Empty(t, body["contact_lists"])
		assert.Equal(t, "syntax", rejectedRows(t, body)[1]["reason_code"])
		var stored int
		require.NoError(t, e.db.QueryRow(`SELECT COUNT(*) FROM contacts WHERE email = $1`, malformed).Scan(&stored))
		assert.Zero(t, stored)
	})

	t.Run("a disposable address is refused, which the old whole-address lookup never did", func(t *testing.T) {
		temp := e.addr("fan", "mailinator.com")

		code, body := e.call("/api/lists.subscribe", map[string]interface{}{
			"contact":  map[string]interface{}{"email": temp},
			"list_ids": []string{e.list.ID},
		})

		require.Equal(t, http.StatusOK, code)
		assert.Equal(t, "disposable", rejectedRows(t, body)[1]["reason_code"])
		assert.False(t, e.contactExists(temp))
	})

	t.Run("an accepted address subscribes as before, its result stored", func(t *testing.T) {
		target := e.addr("reader", "example.com")

		code, body := e.call("/api/lists.subscribe", map[string]interface{}{
			"contact":  map[string]interface{}{"email": target},
			"list_ids": []string{e.list.ID},
		})

		require.Equal(t, http.StatusOK, code, "%v", body)
		assert.Len(t, body["contact_lists"], 1)
		assert.Empty(t, body["rejected"])
		assert.Equal(t, "risky", e.storedCheck(target).Status)
		listStatus, subscribed := e.listStatus(target)
		assert.True(t, subscribed)
		assert.Equal(t, "active", listStatus)
	})

	t.Run("mark_only stores an invalid address and subscribes it to nothing", func(t *testing.T) {
		typo := e.addr("casino-slip", "gmial.com")

		code, body := e.call("/api/lists.subscribe", map[string]interface{}{
			"email_check": "mark_only",
			"contact":     map[string]interface{}{"email": typo},
			"list_ids":    []string{e.list.ID},
		})

		require.Equal(t, http.StatusOK, code, "%v", body)
		assert.Empty(t, body["contact_lists"])
		assert.Equal(t, "invalid", e.storedCheck(typo).Status)
		_, subscribed := e.listStatus(typo)
		assert.False(t, subscribed)
	})
}

// publicSubscribe posts /subscribe as a public form does: no bearer token, and the answer is
// read raw, because what a visitor is told is the point.
func (e *addressCheckEnv) publicSubscribe(listID string, contact map[string]interface{}, extra map[string]interface{}) (int, string) {
	e.t.Helper()
	body := map[string]interface{}{"workspace_id": e.ws.ID, "contact": contact, "list_ids": []string{listID}}
	for k, v := range extra {
		body[k] = v
	}
	payload, err := json.Marshal(body)
	require.NoError(e.t, err)
	resp, err := (&http.Client{Timeout: 10 * time.Second}).Post(e.suite.ServerManager.GetURL()+"/subscribe", "application/json", bytes.NewReader(payload))
	require.NoError(e.t, err)
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(resp.Body)
	require.NoError(e.t, err)
	return resp.StatusCode, string(raw)
}

// The public /subscribe form runs the address check, and refuses what the check calls invalid
// with one generic sentence: no reason code, no reason, no suggestion, whatever the cause, and
// nothing is created. What passes subscribes as before. A suppressed address is answered like a
// success and nothing is written.
func TestAddressCheck_PublicSubscribe(t *testing.T) {
	e := newAddressCheckEnv(t, func(cfg *config.Config) testutil.AppInterface { return app.NewApp(cfg) })
	publicList, err := e.factory.CreateList(e.ws.ID, testutil.WithListPublic(true))
	require.NoError(t, err)
	const generic = `{"error":"Please check your email address."}`

	// An address that hard-bounced before, with no contact at all: the memory the check reads.
	bounced := e.addr("bounced", "example.com")
	status, _ := e.call("/api/contactLists.suppress", map[string]interface{}{"emails": []string{bounced}, "status": "bounced"})
	require.Equal(t, http.StatusOK, status)

	refused := map[string]string{
		"a typo domain":       e.addr("slip", "gmial.com"),
		"a disposable domain": e.addr("fan", "mailinator.com"),
	}
	for name, address := range refused {
		t.Run(name+" is refused with the one generic message and nothing is created", func(t *testing.T) {
			code, body := e.publicSubscribe(publicList.ID, map[string]interface{}{"email": address}, nil)

			assert.Equal(t, http.StatusBadRequest, code)
			assert.JSONEq(t, generic, body, "the same sentence whatever the reason")
			for _, leaked := range []string{"typo_domain", "disposable", "suppressed", "suggestion", "gmail.com", "reason"} {
				assert.NotContains(t, body, leaked)
			}
			assert.False(t, e.contactExists(address), "no contact is created")
			var memberships int
			require.NoError(t, e.db.QueryRow(`SELECT COUNT(*) FROM contact_lists WHERE email = $1`, address).Scan(&memberships))
			assert.Zero(t, memberships, "no membership is created")
		})
	}

	// A suppressed address is not refused on the open form: the answer is a success's, byte for
	// byte, and nothing is written (no contact, no membership, no double opt-in mail), so the form
	// cannot be used to ask whether an address is on the workspace's suppression list. The control
	// is a normal address on the same double opt-in list, which does get the confirmation mail.
	t.Run("a suppressed address is answered like a success and nothing is written, not even the confirmation mail", func(t *testing.T) {
		_, err := e.factory.SetupWorkspaceWithSMTPProvider(e.ws.ID)
		require.NoError(t, err)
		require.NoError(t, e.factory.SetWorkspaceCustomEndpointURL(e.ws.ID, e.suite.ServerManager.GetURL()))
		template, err := e.factory.CreateTemplate(e.ws.ID, testutil.WithTemplateSubject("Confirm "+e.tag))
		require.NoError(t, err)
		confirmList, err := e.factory.CreateList(e.ws.ID, testutil.WithListPublic(true), testutil.WithListDoubleOptin(true),
			func(l *domain.List) {
				l.DoubleOptInTemplate = &domain.TemplateReference{ID: template.ID, Version: template.Version}
			})
		require.NoError(t, err)

		control := e.addr("control", "example.com")
		code, controlBody := e.publicSubscribe(confirmList.ID, map[string]interface{}{"email": control}, nil)
		require.Equal(t, http.StatusOK, code, controlBody)
		_, err = waitForEmailAndGetMessage(t, control, 20*time.Second)
		require.NoError(t, err, "the control address is mailed its confirmation: the setup sends mail")

		for name, code := range map[string]string{"bounced": "bounced", "complained": "complained"} {
			address := e.addr("suppressed-"+name, "example.com")
			status, _ := e.call("/api/contactLists.suppress", map[string]interface{}{"emails": []string{address}, "status": code})
			require.Equal(t, http.StatusOK, status)

			gotCode, body := e.publicSubscribe(confirmList.ID, map[string]interface{}{"email": address}, nil)

			assert.Equal(t, http.StatusOK, gotCode, name)
			assert.Equal(t, controlBody, body, "the very answer of a normal success")
			assert.False(t, e.contactExists(address), "no contact")
			var memberships, messages int
			require.NoError(t, e.db.QueryRow(`SELECT COUNT(*) FROM contact_lists WHERE email = $1`, address).Scan(&memberships))
			require.NoError(t, e.db.QueryRow(`SELECT COUNT(*) FROM message_history WHERE contact_email = $1`, address).Scan(&messages))
			assert.Zero(t, memberships, "no membership")
			assert.Zero(t, messages, "no confirmation mail was sent")
			_, mailErr := waitForEmailAndGetMessage(t, address, 4*time.Second)
			assert.Error(t, mailErr, "nothing reached Mailpit for the suppressed address")
		}
	})

	t.Run("a malformed address gets the same generic message", func(t *testing.T) {
		code, body := e.publicSubscribe(publicList.ID, map[string]interface{}{"email": "not an address " + e.tag}, nil)

		assert.Equal(t, http.StatusBadRequest, code)
		assert.JSONEq(t, generic, body)
	})

	t.Run("a visitor cannot ask for mark_only", func(t *testing.T) {
		address := e.addr("slip-markonly", "gmial.com")

		code, body := e.publicSubscribe(publicList.ID, map[string]interface{}{"email": address}, map[string]interface{}{"email_check": "mark_only"})

		assert.Equal(t, http.StatusBadRequest, code)
		assert.JSONEq(t, generic, body)
		assert.False(t, e.contactExists(address), "nothing is stored, marked or not")
	})

	t.Run("an address that passes subscribes as before, its result stored", func(t *testing.T) {
		address := e.addr("reader", "example.com")

		code, body := e.publicSubscribe(publicList.ID, map[string]interface{}{"email": address}, nil)

		require.Equal(t, http.StatusOK, code, body)
		assert.JSONEq(t, `{"success":true}`, body)
		assert.Equal(t, "risky", e.storedCheck(address).Status)
		var memberStatus string
		require.NoError(t, e.db.QueryRow(`SELECT status FROM contact_lists WHERE email = $1 AND list_id = $2`, address, publicList.ID).Scan(&memberStatus))
		assert.Equal(t, "active", memberStatus)
	})
}

// With the DNS rules on, the public form refuses a domain that does not exist, from the real
// resolver (the reserved .invalid top-level domain is guaranteed NXDOMAIN, RFC 6761), with the same
// generic sentence. Skipped where the resolver cannot answer at all.
func TestAddressCheck_PublicSubscribeAgainstARealResolver(t *testing.T) {
	probeCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_, err := net.DefaultResolver.LookupHost(probeCtx, "address-check-probe.invalid")
	var dnsErr *net.DNSError
	if err == nil || !asDNSError(err, &dnsErr) || !dnsErr.IsNotFound {
		t.Skipf("this environment's resolver does not answer NXDOMAIN for .invalid (%v)", err)
	}

	e := newAddressCheckEnv(t, func(cfg *config.Config) testutil.AppInterface {
		cfg.AddressCheck.DNS = true
		return app.NewApp(cfg)
	})
	publicList, err := e.factory.CreateList(e.ws.ID, testutil.WithListPublic(true))
	require.NoError(t, err)
	dead := e.addr("ghost", "address-check-"+e.tag+".invalid")

	code, body := e.publicSubscribe(publicList.ID, map[string]interface{}{"email": dead}, nil)

	assert.Equal(t, http.StatusBadRequest, code)
	assert.JSONEq(t, `{"error":"Please check your email address."}`, body)
	assert.False(t, e.contactExists(dead))
}

// A contact and its check result are one write. A forced failure of the result save (a status
// longer than the column, which Postgres refuses) must undo the contact write with it, on every
// path: a half state would be an invalid address stored as "unchecked", which nothing keeps off a
// list or out of a send.
func TestAddressCheck_ContactAndItsCheckAreOneWrite(t *testing.T) {
	e := newAddressCheckEnv(t, func(cfg *config.Config) testutil.AppInterface { return app.NewApp(cfg) })
	ctx := context.Background()
	contacts := e.suite.ServerManager.GetApp().GetContactRepository()
	at := time.Now().UTC()
	tooLong := "invalid-" + e.tag + "-that-does-not-fit-twenty-characters" // email_check_status is VARCHAR(20)

	t.Run("a bulk write whose results cannot be stored writes no contact", func(t *testing.T) {
		first, second := e.addr("bulk-one", "example.com"), e.addr("bulk-two", "example.com")

		results, err := contacts.BulkUpsertContactsChecked(ctx, e.ws.ID,
			[]*domain.Contact{{Email: first}, {Email: second}},
			[]domain.EmailCheckWrite{
				{Email: first, Status: "valid", Source: "delivery_history", At: at},
				{Email: second, Status: tooLong, Reason: "typo_domain", Source: "import_rules", At: at},
			})

		require.Error(t, err)
		assert.Nil(t, results)
		assert.False(t, e.contactExists(first), "the contact whose own result was fine is rolled back too")
		assert.False(t, e.contactExists(second))
	})

	t.Run("a single write whose result cannot be stored writes no contact", func(t *testing.T) {
		one := e.addr("single-new", "example.com")

		_, err := contacts.UpsertContactChecked(ctx, e.ws.ID, &domain.Contact{Email: one},
			domain.EmailCheckWrite{Email: one, Status: tooLong, Source: "import_rules", At: at})

		require.Error(t, err)
		assert.False(t, e.contactExists(one))
	})

	t.Run("an update whose result cannot be stored changes nothing on the stored contact", func(t *testing.T) {
		existing := e.addr("single-old", "example.com")
		_, err := contacts.UpsertContact(ctx, e.ws.ID, &domain.Contact{
			Email: existing, FirstName: &domain.NullableString{String: "Before", IsNull: false}})
		require.NoError(t, err)

		_, err = contacts.UpsertContactChecked(ctx, e.ws.ID, &domain.Contact{
			Email: existing, FirstName: &domain.NullableString{String: "After", IsNull: false}},
			domain.EmailCheckWrite{Email: existing, Status: tooLong, Source: "import_rules", At: at})

		require.Error(t, err)
		var firstName string
		require.NoError(t, e.db.QueryRow(`SELECT first_name FROM contacts WHERE email = $1`, existing).Scan(&firstName))
		assert.Equal(t, "Before", firstName, "the update was rolled back with the result")
		assert.Equal(t, "unchecked", e.storedCheck(existing).Status)
	})

	t.Run("when both fit, both are stored", func(t *testing.T) {
		first, second := e.addr("both-one", "example.com"), e.addr("both-two", "example.com")

		results, err := contacts.BulkUpsertContactsChecked(ctx, e.ws.ID,
			[]*domain.Contact{{Email: first}, {Email: second}},
			[]domain.EmailCheckWrite{
				{Email: first, Status: "risky", Reason: "role", Source: "import_rules", At: at},
				{Email: second, Status: "invalid", Reason: "typo_domain", Source: "import_rules", At: at},
			})

		require.NoError(t, err)
		assert.Len(t, results, 2)
		assert.Equal(t, "risky", e.storedCheck(first).Status)
		assert.Equal(t, "invalid", e.storedCheck(second).Status)
		assert.Equal(t, "typo_domain", e.storedCheck(second).Reason.String)

		third := e.addr("both-three", "example.com")
		_, err = contacts.UpsertContactChecked(ctx, e.ws.ID, &domain.Contact{Email: third},
			domain.EmailCheckWrite{Email: third, Status: "valid", Source: "delivery_history", At: at})
		require.NoError(t, err)
		assert.Equal(t, "valid", e.storedCheck(third).Status)
	})
}

// With the DNS rules on, a name that does not exist is invalid, from the real resolver: the
// reserved .invalid top-level domain (RFC 6761) is guaranteed NXDOMAIN. Skipped where the
// resolver cannot answer at all (a sandbox with no DNS), since there is then nothing to prove.
func TestAddressCheck_ImportAgainstARealResolver(t *testing.T) {
	probeCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_, err := net.DefaultResolver.LookupHost(probeCtx, "address-check-probe.invalid")
	var dnsErr *net.DNSError
	if err == nil || !asDNSError(err, &dnsErr) || !dnsErr.IsNotFound {
		t.Skipf("this environment's resolver does not answer NXDOMAIN for .invalid (%v)", err)
	}

	e := newAddressCheckEnv(t, func(cfg *config.Config) testutil.AppInterface {
		cfg.AddressCheck.DNS = true
		return app.NewApp(cfg)
	})
	dead := e.addr("ghost", "address-check-"+e.tag+".invalid")

	code, body := e.importRows(nil, map[string]interface{}{"email": dead})

	require.Equal(t, http.StatusOK, code, "%v", body)
	rows := rejectedRows(t, body)
	require.Len(t, rows, 1)
	assert.Equal(t, "no_mail_domain", rows[1]["reason_code"])
	assert.False(t, e.contactExists(dead))

	// A resolver that answers: gmail.com has mail servers, so a plain address on it is merely risky.
	live := e.addr("someone", "gmail.com")
	code, body = e.importRows(nil, map[string]interface{}{"email": live})
	require.Equal(t, http.StatusOK, code, "%v", body)
	if len(rejectedRows(t, body)) == 0 {
		assert.Equal(t, "mailbox_unknown", e.storedCheck(live).Reason.String)
	} else {
		// The resolver answers .invalid but not the public internet: nothing more to prove.
		t.Logf("the public name did not resolve here: %v", body["rejected"])
	}
}

func asDNSError(err error, target **net.DNSError) bool {
	for err != nil {
		if d, ok := err.(*net.DNSError); ok {
			*target = d
			return true
		}
		u, ok := err.(interface{ Unwrap() error })
		if !ok {
			return false
		}
		err = u.Unwrap()
	}
	return false
}
