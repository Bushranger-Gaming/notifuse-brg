# Automation list: categories, tags, compact table, search

Owner ruling (Adrian, 8 Dec 2026): group automations by **one category plus free tags**. The compact list ships
**after the custom-fields fork (v44)**, so both roll onto the live CRM in one deploy.

## Why

The Kanga workspace has 13 automations today (5 live, 8 draft), and partner cross-sell will add many more. The page
shows 10 large cards per page. Each card holds a flow diagram, 4 statistics and a details block. There is no search and no
filter beyond the page itself. The CRM team already puts grouping and state into the names ("Cross-sell - BitStarz
to Kanga cold leads (draft)", "ON HOLD - do not switch on - ..."). Categories and tags take that information out of
the names.

## Scope

IN
1. **Data**: two new fields on an automation.
   - `category`: one per automation, optional, free text up to 64 characters. The editor suggests the workspace's
     existing categories, so the team reuses them without a settings page.
   - `tags`: a list of short labels, at most 20, each up to 32 characters. They are lowercased and trimmed, and
     duplicates are removed.
2. **API**: `automations.list` gains the filters `q` (name contains, case-insensitive), `category`, `tags` (match any)
   and `sort` (`name`, `updated_at`, `status`, `enrolled`; ascending or descending). It also returns
   `categories[]`: the distinct categories with their counts, used for the sidebar and suggestions.
   `automations.create` and `automations.update` accept `category` and `tags`.
3. **Console list page**:
   - **Table view is the default.** Columns: name, category, tags, status, trigger, list, sender, enrolled, active,
     completed, failed, last updated. Clicking a row expands it to show the flow diagram (the current
     AutomationFlowViewer). Row actions stay as today: edit, activate/pause, delete, with the same permission checks.
   - **Card view** stays available as a toggle. The choice is remembered per browser.
   - **Toolbar**:
     - a search box, debounced 300 ms;
     - a status filter (live / paused / draft);
     - a category filter, with counts;
     - a tags filter (multi-select).
     Filters, sort and page live in the URL, so a filtered view can be shared as a link.
   - **Group by category**: a switch that shows collapsible sections, each with a count. Automations without a
     category go under "No category".
   - **Page size**: 50 by default, adjustable (25, 50, 100).
4. **Editor**: on the automation's settings step, a category field (with suggestions) and a tags field (to add or
   remove tags).
5. **One-off backfill** for Kanga, run through the API after deploy:
   - Category is taken from the current name prefix: Welcome / Cross-sell / Cold campaign.
   - The `on-hold` tag is added where the name says ON HOLD; the partner brand becomes a tag (`bitstarz`, ...).
   - **Names are not changed.** Tony decides whether to clean them up.

OUT
- Automation folders or nesting. Bulk actions such as multi-select activate or pause (flow on/off is Tony's call;
  no bulk switch).
- A per-workspace category settings page. The suggestions come from the categories already in use.
- Tags on templates, broadcasts or lists. Same pattern later if wanted.

## Database (workspace DB)

- New major migration **v45**, after the fork's v44 (custom fields). Bump `config.VERSION` to 45.0. It adds a
  CHANGELOG feature bullet.
- `ALTER TABLE automations ADD COLUMN IF NOT EXISTS category VARCHAR(64)`
- `ADD COLUMN IF NOT EXISTS tags TEXT[] NOT NULL DEFAULT '{}'`
- Index: `CREATE INDEX IF NOT EXISTS idx_automations_tags ON automations USING GIN (tags)`, and a btree index on
  `(category)`. Both are cheap at this size, and they keep tag filters fast as the cross-sell flows grow.
- `automations` is not on the trigger-regeneration list in CLAUDE.md (contacts, contact_lists, lists,
  custom_events, contact_timeline), and trigger conditions never reference these columns. So no trigger heal is
  needed. The migration test proves this: a live automation still fires after the migration.

## Files and tests

| Implementation | Test file | Cases |
|---|---|---|
| `internal/migrations/v45.go` | `internal/migrations/v45_test.go` | adds both columns + indexes; idempotent on a second run; existing rows get `tags = '{}'`, `category NULL`; a live automation's trigger still fires after it |
| `internal/domain/automation.go` (fields, validation, normalisation; `ListAutomationsRequest`/`AutomationFilter` gain Q, Category, Tags, Sort) | `internal/domain/automation_test.go` | tag normalisation (case, trim, dedupe); limits (20 tags, 32/64 chars) refused with field errors; omitted `category`/`tags` on update keep stored values (same "omitted" pattern as `list_id`); `FromURLParams` parses repeated `tags`, `sort`, `q` |
| `internal/repository/automation_postgres.go` (List filters, sort whitelist, categories aggregate; Create/Update columns) | `internal/repository/automation_postgres_test.go` + integration test | `q` is parameterised, `%`/`_` escaped; `tags` any-match; unknown sort refused (no SQL injection through ORDER BY); counts ignore soft-deleted; totals match filters |
| `internal/service/automation_service.go` | `internal/service/automation_service_test.go` | passes filters through; update keeps omitted fields |
| `internal/http/automation_handler.go` | `internal/http/automation_handler_test.go` | GET list with filters; bad sort = 400; create/update round-trip category + tags |
| `console/src/services/api/automation.ts` (+ types) | `console/src/services/api/automation.test.ts` | list params serialised (repeated tags); new fields typed |
| `console/src/components/automations/AutomationsTable.tsx` (new) | `AutomationsTable.test.tsx` | columns render; row expand shows the flow; actions respect permissions; empty/filtered-empty states |
| `console/src/pages/AutomationsPage.tsx` (toolbar, view toggle, URL state, group-by, page size) | `console/src/pages/AutomationsPage.test.tsx` | search debounces and resets to page 1; filters in URL survive reload; view choice remembered; group sections counts |
| `console/src/components/automations/…` settings step (category + tags inputs) | its test | suggestions come from `categories[]`; tags normalised on input |

All new user-facing strings are wrapped for LinguiJS (`console/CLAUDE.md`). Ant Design `Table`, `Select` (tags mode)
and `AutoComplete` are used; no new dependency.

## Build and gates

1. Branch from `brg-main` **after** the custom-fields PR merges, so v45 follows v44 and there is no migration
   number clash.
2. Builder: GLM (self-contained brief). Reviewer: Codex (never the builder's family). Fix rounds follow `brg-round`.
3. Proof against the real stack, not mocks:
   - Run v44 + v45 on a copy of the Kanga workspace DB.
   - Take 1440 px and 390 px screenshots of the list: table, grouped, filtered, card view.
   - Run Playwright: search, filter, expand, paginate.
   - Quantitative check against the old page: automations visible without scrolling at 1440 px, and clicks to
     find a named automation.
4. Deploy: one roll of the fork image onto the live CRM with v44, on Adrian's word. Then run the Kanga backfill
   (step 5) through the API.
5. Tell Tony what changed: the names stay as they are, and he can now drop the "(draft)" / "ON HOLD" text from them.

## Test commands

`make test-migrations test-domain test-repo test-service test-http` and `make test-integration`, then
`cd console && npm test`.
