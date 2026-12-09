//go:build integration
// +build integration

package integration

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/Notifuse/notifuse/config"
	"github.com/Notifuse/notifuse/internal/app"
	"github.com/Notifuse/notifuse/internal/domain"
	"github.com/Notifuse/notifuse/tests/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestListPageFiltersAPI drives the classification (category and tags) of broadcasts,
// lists, templates and transactional notifications through the API against a real
// PostgreSQL: the statements the mocked repository tests can only pin as text. A
// template update that binds more arguments than its statement has placeholders, for
// one, passes every mock and fails here on the first save.
func TestListPageFiltersAPI(t *testing.T) {
	testutil.SkipIfShort(t)
	testutil.SetupTestEnvironment()
	defer testutil.CleanupTestEnvironment()

	suite := testutil.NewIntegrationTestSuite(t, func(cfg *config.Config) testutil.AppInterface {
		return app.NewApp(cfg)
	})
	defer suite.Cleanup()

	client := suite.APIClient
	factory := suite.DataFactory

	user, err := factory.CreateUser()
	require.NoError(t, err)
	workspace, err := factory.CreateWorkspace()
	require.NoError(t, err)
	workspaceID := workspace.ID
	require.NoError(t, factory.AddUserToWorkspace(user.ID, workspaceID, "owner"))
	require.NoError(t, client.Login(user.Email, "password"))
	client.SetWorkspaceID(workspaceID)

	type apiResult struct {
		status int
		body   map[string]interface{}
		raw    string
	}
	send := func(t *testing.T, resp *http.Response, err error) apiResult {
		t.Helper()
		require.NoError(t, err)
		raw, readErr := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		require.NoError(t, readErr)
		result := apiResult{status: resp.StatusCode, raw: string(raw)}
		_ = json.Unmarshal(raw, &result.body)
		return result
	}
	post := func(t *testing.T, endpoint string, body interface{}) apiResult {
		t.Helper()
		resp, err := client.Post(endpoint, body)
		return send(t, resp, err)
	}
	object := func(t *testing.T, result apiResult, key string) map[string]interface{} {
		t.Helper()
		value, ok := result.body[key].(map[string]interface{})
		require.Truef(t, ok, "expected %q in %s", key, result.raw)
		return value
	}
	stringsOf := func(value interface{}) []string {
		out := []string{}
		items, _ := value.([]interface{})
		for _, item := range items {
			out = append(out, fmt.Sprint(item))
		}
		return out
	}

	// ---------------------------------------------------------------- templates ---

	t.Run("templates: the first update succeeds and tags travel with every new version", func(t *testing.T) {
		templateID := fmt.Sprintf("tags-%d", time.Now().UnixNano())
		mjmlSrc := "<mjml><mj-body><mj-section><mj-column><mj-text>Hi</mj-text></mj-column></mj-section></mj-body></mjml>"
		payload := func(name string, extra map[string]interface{}) map[string]interface{} {
			body := map[string]interface{}{
				"workspace_id": workspaceID,
				"id":           templateID,
				"name":         name,
				"channel":      "email",
				"category":     "marketing",
				"email": map[string]interface{}{
					"editor_mode":      "code",
					"mjml_source":      mjmlSrc,
					"subject":          "Welcome aboard",
					"compiled_preview": mjmlSrc,
				},
			}
			for key, value := range extra {
				body[key] = value
			}
			return body
		}
		latestTags := func(t *testing.T) []string {
			t.Helper()
			resp, err := client.GetTemplate(templateID)
			result := send(t, resp, err)
			require.Equal(t, http.StatusOK, result.status, result.raw)
			return stringsOf(object(t, result, "template")["tags"])
		}

		created := post(t, "/api/templates.create", payload("Tagged", map[string]interface{}{
			"tags": []string{" Welcome ", "VIP", "welcome"},
		}))
		require.Equal(t, http.StatusCreated, created.status, created.raw)
		assert.Equal(t, []string{"welcome", "vip"}, latestTags(t), "stored trimmed, lowercase, deduplicated")

		// An update that names no tags keeps them on the new version.
		updated := post(t, "/api/templates.update", payload("Renamed", nil))
		require.Equal(t, http.StatusOK, updated.status, updated.raw)
		assert.Equal(t, float64(2), object(t, updated, "template")["version"])
		assert.Equal(t, []string{"welcome", "vip"}, latestTags(t))

		// An update that names tags replaces them.
		updated = post(t, "/api/templates.update", payload("Retagged", map[string]interface{}{
			"tags": []string{"onboarding"},
		}))
		require.Equal(t, http.StatusOK, updated.status, updated.raw)
		assert.Equal(t, []string{"onboarding"}, latestTags(t))

		// An explicit empty list clears them.
		updated = post(t, "/api/templates.update", payload("Cleared", map[string]interface{}{
			"tags": []string{},
		}))
		require.Equal(t, http.StatusOK, updated.status, updated.raw)
		assert.Empty(t, latestTags(t))

		// Too many tags is the client's mistake: 400, nothing written.
		tooMany := make([]string, 21)
		for i := range tooMany {
			tooMany[i] = fmt.Sprintf("tag%d", i)
		}
		refused := post(t, "/api/templates.update", payload("Too many", map[string]interface{}{"tags": tooMany}))
		assert.Equal(t, http.StatusBadRequest, refused.status, refused.raw)
		refused = post(t, "/api/templates.create", payload("Too many", map[string]interface{}{
			"id": templateID + "x", "tags": tooMany,
		}))
		assert.Equal(t, http.StatusBadRequest, refused.status, refused.raw)
	})

	// -------------------------------------------------------------------- lists ---

	t.Run("lists: bounds are a 400, an update that names no classification keeps it, the notification center never shows it", func(t *testing.T) {
		listID := "cls" + strings.ReplaceAll(fmt.Sprint(time.Now().UnixNano()), "-", "")[:12]
		create := func(extra map[string]interface{}) apiResult {
			body := map[string]interface{}{"workspace_id": workspaceID, "id": listID, "name": "Classified", "is_public": true}
			for key, value := range extra {
				body[key] = value
			}
			resp, err := client.CreateList(body)
			return send(t, resp, err)
		}
		getList := func(t *testing.T) map[string]interface{} {
			t.Helper()
			resp, err := client.GetList(listID)
			result := send(t, resp, err)
			require.Equal(t, http.StatusOK, result.status, result.raw)
			return object(t, result, "list")
		}
		update := func(extra map[string]interface{}) apiResult {
			body := map[string]interface{}{
				"workspace_id": workspaceID, "id": listID, "name": "Classified",
				"is_double_optin": false, "is_public": true,
			}
			for key, value := range extra {
				body[key] = value
			}
			return post(t, "/api/lists.update", body)
		}

		// Out-of-bounds classification is refused with a 400, not a 500.
		tooMany := make([]string, 21)
		for i := range tooMany {
			tooMany[i] = fmt.Sprintf("tag%d", i)
		}
		assert.Equal(t, http.StatusBadRequest, create(map[string]interface{}{"category": strings.Repeat("c", 65)}).status)
		assert.Equal(t, http.StatusBadRequest, create(map[string]interface{}{"tags": tooMany}).status)

		created := create(map[string]interface{}{"category": "Retention", "tags": []string{"VIP", " churn-risk "}})
		require.Equal(t, http.StatusCreated, created.status, created.raw)
		list := getList(t)
		assert.Equal(t, "Retention", list["category"])
		assert.Equal(t, []string{"vip", "churn-risk"}, stringsOf(list["tags"]))

		assert.Equal(t, http.StatusBadRequest, update(map[string]interface{}{"category": strings.Repeat("c", 65)}).status)
		assert.Equal(t, http.StatusBadRequest, update(map[string]interface{}{"tags": tooMany}).status)

		// Changing only is_public keeps the category and the tags.
		changed := update(map[string]interface{}{"is_public": false})
		require.Equal(t, http.StatusOK, changed.status, changed.raw)
		list = getList(t)
		assert.Equal(t, false, list["is_public"])
		assert.Equal(t, "Retention", list["category"])
		assert.Equal(t, []string{"vip", "churn-risk"}, stringsOf(list["tags"]))

		// Naming only the category keeps the tags.
		changed = update(map[string]interface{}{"is_public": true, "category": "Launch"})
		require.Equal(t, http.StatusOK, changed.status, changed.raw)
		list = getList(t)
		assert.Equal(t, "Launch", list["category"])
		assert.Equal(t, []string{"vip", "churn-risk"}, stringsOf(list["tags"]))

		// The notification center lists the public lists to the contact: without the filing.
		email := fmt.Sprintf("cls-%d@example.com", time.Now().UnixNano())
		_, err := factory.CreateContact(workspaceID, testutil.WithContactEmail(email))
		require.NoError(t, err)
		resp, err := (&http.Client{Timeout: 10 * time.Second}).Get(fmt.Sprintf(
			"%s/preferences?workspace_id=%s&email=%s&email_hmac=%s",
			suite.ServerManager.GetURL(), workspaceID, email, domain.ComputeEmailHMAC(email, workspace.Settings.SecretKey)))
		preferences := send(t, resp, err)
		require.Equal(t, http.StatusOK, preferences.status, preferences.raw)
		publicLists, _ := preferences.body["public_lists"].([]interface{})
		var shown map[string]interface{}
		for _, entry := range publicLists {
			if fields, ok := entry.(map[string]interface{}); ok && fields["id"] == listID {
				shown = fields
			}
		}
		require.NotNil(t, shown, "the public list is offered to the contact: %s", preferences.raw)
		assert.NotContains(t, shown, "category")
		assert.NotContains(t, shown, "tags")
		assert.NotContains(t, preferences.raw, "churn-risk")

		// An explicit empty category and empty tags clear them.
		changed = update(map[string]interface{}{"category": "", "tags": []string{}})
		require.Equal(t, http.StatusOK, changed.status, changed.raw)
		list = getList(t)
		assert.NotContains(t, list, "category")
		assert.NotContains(t, list, "tags")
	})

	// --------------------------------------------------------------- broadcasts ---

	t.Run("broadcasts: category, tags, sender and subject filters run on PostgreSQL", func(t *testing.T) {
		welcomeTemplate, err := factory.CreateTemplate(workspaceID,
			testutil.WithTemplateSubject("Welcome to the club"),
			func(tpl *domain.Template) { tpl.Email.SenderID = "sender-a" })
		require.NoError(t, err)
		promoTemplate, err := factory.CreateTemplate(workspaceID,
			testutil.WithTemplateSubject("Big Weekend Sale"),
			func(tpl *domain.Template) { tpl.Email.SenderID = "sender-b" })
		require.NoError(t, err)

		classified := func(category string, tags ...string) testutil.BroadcastOption {
			return func(b *domain.Broadcast) { b.Category = category; b.Tags = tags }
		}
		welcome, err := factory.CreateBroadcast(workspaceID,
			testutil.WithBroadcastName("Plain name one"),
			testutil.WithBroadcastTemplateID(welcomeTemplate.ID),
			classified("retention", "vip", "q4"))
		require.NoError(t, err)
		promo, err := factory.CreateBroadcast(workspaceID,
			testutil.WithBroadcastName("Plain name two"),
			testutil.WithBroadcastTemplateID(promoTemplate.ID),
			classified("promo", "sale"))
		require.NoError(t, err)
		bare, err := factory.CreateBroadcast(workspaceID,
			testutil.WithBroadcastName("Plain name three"),
			testutil.WithBroadcastTemplateID(promoTemplate.ID))
		require.NoError(t, err)
		// A broadcast saved without variations stores "variations": null, which the
		// search must read as none instead of failing the whole list.
		noVariations, err := factory.CreateBroadcast(workspaceID,
			testutil.WithBroadcastName("Plain name four"),
			func(b *domain.Broadcast) { b.TestSettings.Variations = nil })
		require.NoError(t, err)

		list := func(t *testing.T, params map[string]string) (ids []string, body map[string]interface{}) {
			t.Helper()
			params["limit"] = "100"
			resp, err := client.ListBroadcasts(params)
			result := send(t, resp, err)
			require.Equal(t, http.StatusOK, result.status, result.raw)
			for _, entry := range result.body["broadcasts"].([]interface{}) {
				id, _ := entry.(map[string]interface{})["id"].(string)
				ids = append(ids, id)
			}
			return ids, result.body
		}

		ids, body := list(t, map[string]string{"tags": "VIP"})
		assert.ElementsMatch(t, []string{welcome.ID}, ids, "?tags=VIP matches what was saved as vip")
		ids, _ = list(t, map[string]string{"tags": " Sale "})
		assert.ElementsMatch(t, []string{promo.ID}, ids)
		ids, _ = list(t, map[string]string{"category": "promo"})
		assert.ElementsMatch(t, []string{promo.ID}, ids)
		ids, _ = list(t, map[string]string{"category": domain.NoCategory})
		assert.ElementsMatch(t, []string{bare.ID, noVariations.ID}, ids)
		ids, _ = list(t, map[string]string{"search": "weekend sale"})
		assert.ElementsMatch(t, []string{promo.ID, bare.ID}, ids, "search matches the subject of the template a variation sends")
		ids, _ = list(t, map[string]string{"search": "plain name"})
		assert.Len(t, ids, 4, "search still matches the name, whether or not there are variations")
		ids, _ = list(t, map[string]string{"sender": "sender-a"})
		assert.ElementsMatch(t, []string{welcome.ID}, ids)
		ids, _ = list(t, map[string]string{"sender": "sender-b", "tags": "sale", "category": "promo", "search": "Weekend"})
		assert.ElementsMatch(t, []string{promo.ID}, ids, "every filter at once")

		// The aggregates cover the whole workspace, whatever the filter.
		_, body = list(t, map[string]string{"tags": "vip"})
		tagCounts := map[string]float64{}
		for _, entry := range body["tags"].([]interface{}) {
			fields := entry.(map[string]interface{})
			tagCounts[fmt.Sprint(fields["tag"])] = fields["count"].(float64)
		}
		assert.Equal(t, map[string]float64{"vip": 1, "q4": 1, "sale": 1}, tagCounts)
	})

	t.Run("broadcasts: create and update with category and tags, and an update that names neither keeps them", func(t *testing.T) {
		list, err := factory.CreateList(workspaceID)
		require.NoError(t, err)
		template, err := factory.CreateTemplate(workspaceID)
		require.NoError(t, err)

		resp, err := client.CreateBroadcast(map[string]interface{}{
			"workspace_id": workspaceID,
			"name":         "Classified broadcast",
			"category":     "  Promo ",
			"tags":         []string{"Q4", "vip", "q4"},
			"audience":     map[string]interface{}{"list": list.ID, "exclude_unsubscribed": true},
			"test_settings": map[string]interface{}{
				"enabled":    false,
				"variations": []map[string]interface{}{{"template_id": template.ID}},
			},
		})
		created := send(t, resp, err)
		require.Equal(t, http.StatusCreated, created.status, created.raw)
		id := object(t, created, "broadcast")["id"].(string)

		read := func(t *testing.T) map[string]interface{} {
			t.Helper()
			resp, err := client.GetBroadcast(id)
			result := send(t, resp, err)
			require.Equal(t, http.StatusOK, result.status, result.raw)
			return object(t, result, "broadcast")
		}
		update := func(extra map[string]interface{}) apiResult {
			body := map[string]interface{}{"workspace_id": workspaceID, "id": id, "name": "Classified broadcast"}
			for key, value := range extra {
				body[key] = value
			}
			resp, err := client.UpdateBroadcast(body)
			return send(t, resp, err)
		}

		stored := read(t)
		assert.Equal(t, "Promo", stored["category"])
		assert.Equal(t, []string{"q4", "vip"}, stringsOf(stored["tags"]))

		renamed := update(map[string]interface{}{"name": "Renamed broadcast"})
		require.Equal(t, http.StatusOK, renamed.status, renamed.raw)
		stored = read(t)
		assert.Equal(t, "Renamed broadcast", stored["name"])
		assert.Equal(t, "Promo", stored["category"], "an update that names neither keeps the category")
		assert.Equal(t, []string{"q4", "vip"}, stringsOf(stored["tags"]), "and the tags")

		replaced := update(map[string]interface{}{"category": "Launch", "tags": []string{"Beta"}})
		require.Equal(t, http.StatusOK, replaced.status, replaced.raw)
		stored = read(t)
		assert.Equal(t, "Launch", stored["category"])
		assert.Equal(t, []string{"beta"}, stringsOf(stored["tags"]))

		cleared := update(map[string]interface{}{"category": "", "tags": []string{}})
		require.Equal(t, http.StatusOK, cleared.status, cleared.raw)
		stored = read(t)
		assert.Empty(t, stored["category"])
		assert.Empty(t, stringsOf(stored["tags"]))

		tooMany := make([]string, 21)
		for i := range tooMany {
			tooMany[i] = fmt.Sprintf("tag%d", i)
		}
		assert.Equal(t, http.StatusBadRequest, update(map[string]interface{}{"tags": tooMany}).status)
	})

	// -------------------------------------------------------------- transactional ---

	t.Run("transactional: the tags filter matches whatever case it is typed in", func(t *testing.T) {
		template, err := factory.CreateTemplate(workspaceID)
		require.NoError(t, err)
		channels := domain.ChannelTemplates{
			domain.TransactionalChannelEmail: domain.ChannelTemplate{TemplateID: template.ID, Settings: map[string]interface{}{}},
		}
		auth, err := factory.CreateTransactionalNotification(workspaceID,
			testutil.WithTransactionalNotificationName("Password reset"),
			testutil.WithTransactionalNotificationChannels(channels),
			func(n *domain.TransactionalNotification) { n.Tags = []string{"auth", "security"} })
		require.NoError(t, err)
		_, err = factory.CreateTransactionalNotification(workspaceID,
			testutil.WithTransactionalNotificationName("Order shipped"),
			testutil.WithTransactionalNotificationChannels(channels),
			func(n *domain.TransactionalNotification) { n.Tags = []string{"orders"} })
		require.NoError(t, err)

		resp, err := client.ListTransactionalNotifications(map[string]string{"tags": " AUTH "})
		result := send(t, resp, err)
		require.Equal(t, http.StatusOK, result.status, result.raw)
		notifications, _ := result.body["notifications"].([]interface{})
		require.Len(t, notifications, 1, result.raw)
		found := notifications[0].(map[string]interface{})
		assert.Equal(t, auth.ID, found["id"])
		assert.Equal(t, []string{"auth", "security"}, stringsOf(found["tags"]))

		// Create and update through the API: the tags are stored normalised, an update that
		// names none keeps them, one that names them replaces them.
		created := post(t, "/api/transactional.create", map[string]interface{}{
			"workspace_id": workspaceID,
			"notification": map[string]interface{}{
				"id":          "tagged-api",
				"name":        "Tagged through the API",
				"description": "tags",
				"channels":    map[string]interface{}{"email": map[string]interface{}{"template_id": template.ID}},
				"tags":        []string{" Billing ", "BILLING", "Receipts"},
			},
		})
		require.Equal(t, http.StatusCreated, created.status, created.raw)
		tagsOf := func(t *testing.T) []string {
			t.Helper()
			resp, err := client.GetTransactionalNotification("tagged-api")
			result := send(t, resp, err)
			require.Equal(t, http.StatusOK, result.status, result.raw)
			return stringsOf(object(t, result, "notification")["tags"])
		}
		assert.Equal(t, []string{"billing", "receipts"}, tagsOf(t))

		resp, err = client.UpdateTransactionalNotification("tagged-api", map[string]interface{}{"description": "only the description"})
		require.Equal(t, http.StatusOK, send(t, resp, err).status)
		assert.Equal(t, []string{"billing", "receipts"}, tagsOf(t), "an update that names no tags keeps them")

		resp, err = client.UpdateTransactionalNotification("tagged-api", map[string]interface{}{"tags": []string{"Invoices"}})
		require.Equal(t, http.StatusOK, send(t, resp, err).status)
		assert.Equal(t, []string{"invoices"}, tagsOf(t))

		resp, err = client.UpdateTransactionalNotification("tagged-api", map[string]interface{}{"tags": []string{}})
		require.Equal(t, http.StatusOK, send(t, resp, err).status)
		assert.Empty(t, tagsOf(t))

		resp, err = client.ListTransactionalNotifications(map[string]string{"search": "reset", "tags": "orders"})
		result = send(t, resp, err)
		require.Equal(t, http.StatusOK, result.status, result.raw)
		assert.Empty(t, result.body["notifications"], "search and tags are both applied")
	})
}
