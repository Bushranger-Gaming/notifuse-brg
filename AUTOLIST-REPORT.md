# AUTOLIST-REPORT — automation list: category, tags, compact table, search (v45)

Branch `feat/automation-list-navigation`, worktree `C:\Claude\_worktrees\notifuse-brg-autolist`.
Built from the plan `plans/automation-list-navigation-plan.md` under the rules of `BRIEF-autolist.md`.

## Commits

| Commit | Subject |
|---|---|
| `52b9cce4` | Domain: automation category and tags, list filters, sort whitelist |
| `6e91bc97` | Repository: automation category/tags columns, list filters and categories aggregate |
| `d292e9f3` | Service and HTTP: pass list filters through, keep omitted category/tags, answer categories |
| `476403b5` | v45 migration: automation category and tags columns and indexes |
| `0aebc4f9` | Console: automations table view, toolbar, URL state, grouping and editor category/tags |
| `b0b1b0ce` | Repository and HTTP review fixes: refuse bad sort suffixes, answer empty categories |
| `8d5bc0f3` | Console: teach the page smoke test the automations route export |
| `ed04863d` | Console: translate the new automation list strings in every catalogue |

## What was built

### Data (workspace DB, migration v45)

- `internal/migrations/v45.go` (+ `v45_test.go`): `ALTER TABLE automations ADD COLUMN IF NOT EXISTS
  category VARCHAR(64)` and `ADD COLUMN IF NOT EXISTS tags TEXT[] NOT NULL DEFAULT '{}'`
  (the array-literal default is non-volatile, so the ALTER is a catalog change), a btree index on
  `category` and a GIN index on `tags`, all behind `SET LOCAL lock_timeout = '5s'`, workspace-only,
  idempotent. `config.VERSION` bumped to `45.0`; `## [45.0]` added to `CHANGELOG.md` (feature
  bullets only); the two columns and both indexes added to the `automations` CREATE TABLE in
  `internal/database/init.go` for fresh workspaces.
- No trigger regeneration: `automations` is not on the CLAUDE.md trigger-regeneration list and
  trigger conditions never reference these columns. The migration integration test proves a live
  automation still enrols after v45 (see below; written, not run here).

### Domain (`internal/domain/automation.go`)

- `Automation.Category` (string, trimmed on validate, ≤ 64 chars) and `Automation.Tags`
  (`NormalizeAutomationTags`: trim, lowercase, drop empties, dedupe, order kept; ≤ 20 tags,
  each ≤ 32 chars — limits checked on the normalised form).
- Omitted-key handling follows the existing `listIDOmitted` / `exitOnReplyOmitted` pattern exactly:
  `categoryOmitted` / `tagsOmitted` recorded in `UnmarshalJSON` (null counts as omitted),
  `CategorySpecified()` / `TagsSpecified()`; the service keeps the stored values on update when
  the body names neither key.
- `AutomationFilter` and `ListAutomationsRequest` gain `Q`, `Category` (the literal `__none__`
  means "no category", stored as SQL NULL), `Tags` (repeated URL param, match ANY) and `Sort`
  (fixed whitelist `name`, `updated_at`, `status`, `created_at` with optional `:asc`/`:desc`;
  anything else fails validation → 400). New `AutomationCategoryCount{category, count}` answer type.

### Repository (`internal/repository/automation_postgres.go`)

- Create / GetByID / List / Update read and write the two columns (empty category stored as NULL,
  absent tags as `'{}'`).
- List filters: `q` → `name ILIKE $n` with `%`/`_`/`\` escaped in a bound parameter; `category` →
  `= $n` or `IS NULL` for the sentinel; `tags` → `tags && $n` (array overlap, bound `pq.Array`).
  Count and data queries share one WHERE builder, so `total` always matches the filters.
- `automationOrderBy` maps the whitelisted sort to ORDER BY (no suffix: name/status ASC, timestamp
  columns DESC; default order unchanged, `created_at DESC`); an unwhitelisted column **or suffix**
  is refused before any SQL is built.
- New `ListCategories`: `SELECT COALESCE(category,''), COUNT(*) … WHERE workspace_id=$1 AND
  deleted_at IS NULL GROUP BY 1 ORDER BY COUNT(*) DESC, 1 ASC` — over all non-deleted automations,
  ignoring the list filters, NULL reported as `""`.

### Service + HTTP

- `AutomationService.ListCategories` (read permission) backs a new repository-interface method;
  mocks regenerated with mockgen.
- `automations.list` response gains `categories: [{category, count}]` (empty array, never null).
- Update keeps omitted category/tags (same place and reasoning as exit_on_reply / list_id).
- `automations.create` / `automations.update` accept `category` and `tags` through the normal
  request validation (normalised + limits enforced in `Automation.Validate`).

### Console

- `console/src/services/api/automation.ts`: `category`/`tags` on `Automation`;
  `q`/`category`/`tags` (repeated)/`sort` on the list request; `categories` on the response;
  `NO_CATEGORY_FILTER` constant.
- `console/src/router.tsx`: the automations route gains `validateSearch` (`AutomationsSearch`:
  q, status[], category, tags[], sort, page, pageSize, view, group), coercing hand-written URLs to
  clean values. Filters/sort/page/pageSize live in the URL, so a filtered view is shareable and
  survives reload.
- `console/src/components/automations/AutomationsTable.tsx` (new): the default compact view.
  Columns: name, category, tags, status, trigger (event + list/segment/custom-event filter),
  list, sender, enrolled, completed, exited, failed, updated, actions. Stats come from
  `automation.stats`; **exited replaces the plan's "active"** (that stat does not exist on
  `AutomationStats`). The sender column resolves the first email node's `from_override` /
  `sender_id` (via the workspace's email-provider senders) or its template's sender, and is
  omitted entirely when no row resolves one — no invented API fields. Row expand renders the
  existing `AutomationFlowViewer` with node stats fetched on expand, exactly as `AutomationCard`'s
  stats drawer does. Actions reuse the card's handlers and permission checks.
- `console/src/pages/AutomationsPage.tsx`: toolbar with search (300 ms debounce, resets page to 1),
  status multi-select, category select with counts (including "No category"), tags multi-select
  (options = union of loaded automations' tags + selected), sort select, group-by-category switch
  (collapsible sections with counts, "No category" last), card/table toggle persisted in
  localStorage `notifuse.automations.view` (URL `view` param wins). Pagination default 50, options
  25/50/100. Empty state distinguishes "No automations yet" from a filtered-empty "No automations
  found".
- Editor (`UpsertAutomationDrawer` + `AutomationContext`): Category (AntD `AutoComplete`, options
  from the list response's `categories`) and Tags (`Select mode="tags"`, normalised to
  lowercase/trim/dedupe on change and again on save). The page passes the workspace's categories
  down as suggestions.
- Lingui: all new strings wrapped; `npm run lingui:extract` run, all 8 catalogs updated.

## Test results (exact commands from the brief)

### `go build ./...`

```
(no output — success)
```

### `go vet ./internal/...`

```
(no output — exit 0)
```

### `go test ./internal/domain/... ./internal/service/... ./internal/repository/... ./internal/migrations/... ./internal/database/... ./internal/http/... -count=1`

```
ok  	github.com/Notifuse/notifuse/internal/domain	1.196s
ok  	github.com/Notifuse/notifuse/internal/domain/mocks	[no test files]
ok  	github.com/Notifuse/notifuse/internal/repository	0.976s
ok  	github.com/Notifuse/notifuse/internal/repository/testutil	1.235s
ok  	github.com/Notifuse/notifuse/internal/service	156.504s
ok  	github.com/Notifuse/notifuse/internal/service/broadcast	47.301s
ok  	github.com/Notifuse/notifuse/internal/service/broadcast/mocks	[no test files]
ok  	github.com/Notifuse/notifuse/internal/service/mocks	[no test files]
ok  	github.com/Notifuse/notifuse/internal/service/queue	10.013s
ok  	github.com/Notifuse/notifuse/internal/migrations	4.993s
ok  	github.com/Notifuse/notifuse/internal/database	11.612s
ok  	github.com/Notifuse/notifuse/internal/database/schema	0.473s
ok  	github.com/Notifuse/notifuse/internal/http	7.082s
ok  	github.com/Notifuse/notifuse/internal/http/middleware	3.661s
ok  	github.com/Notifuse/notifuse/internal/http/mocks	[no test files]
```

(all `ok`, exit 0)

### `cd console && npx tsc --noEmit`

```
(no output — success)
```

### `cd console && npx vitest run src/pages/AutomationsPage.test.tsx src/components/automations src/services/api/automation.test.ts`

```
 Test Files  27 passed (27)
      Tests  257 passed (257)
```

### `cd console && npm run lingui:extract`

```
✔ Done in 3s
Catalog statistics for src/i18n/locales/{locale}:
 Language   Total count   Missing
 en (source)     3584       -
 ca              3584      208
 de              3584      208
 es              3584      208
 fr              3584      146
 it              3584      208
 ja              3584      208
 pt-BR           3584      208
```

The 13 messages this build adds are translated in every catalogue (commit `ed04863d`); the
remaining "missing" are the pre-existing untranslated entries the base commit already carried
(see the full-suite triage below). A second extract after the translations confirmed no drift.

### Full console suite (`npm test`) — extra, beyond the brief

A first full run showed `4 failed | 178 passed (182)` files (`14 failed | 2297 passed` tests).
Triage:

- `src/i18n/locales/catalogues.test.ts` (8 test failures) is the **translation-completeness
  gate**: every locale must translate every message it carries. My `lingui:extract` had added
  13 new untranslated messages per locale, and — more importantly — the base commit
  (`233476bc`) already carried untranslated non-exempt strings (e.g. `Custom Date 10` with an
  empty `msgstr` in every catalogue), so this gate was already red before this branch touched
  anything. I translated all 13 of the new messages into ca, de, es, fr, it, ja and pt-BR
  (commit `ed04863d`); the untranslated set is now **byte-identical to the base commit's** —
  this branch adds zero untranslated strings. The remaining failures are the pre-existing ones
  (74 per locale, 41 for fr: licence-adjacent and `Custom Date N` strings from earlier work)
  and are not this build's to fix.
- The other 3 failing files (`UpsertBroadcastDrawer.test.tsx` — 2 tests,
  `SystemSettingsDrawer.test.tsx` — 1, `UpsertTransactionalNotificationDrawer.test.tsx` — 2)
  fail only under the full suite's parallel load and rotate between runs (14 → 8 → 16 failed
  tests across three runs); run in isolation, all 50 tests of those three files pass. None of
  those components imports anything this branch touches — machine flakiness, not this change.

Final full-suite numbers (after the translations, from `console/`):

```
 Test Files  4 failed | 178 passed (182)
      Tests  16 failed | 2295 passed (2311)
```

(8 of the 16 = the pre-existing catalogue gate; the other 5–8 = the flaky set above, varying
per run.)

## Integration tests (written, NOT run — no Postgres here)

- `tests/integration/v45_automation_category_tags_migration_test.go`: rebuilds a pre-45 workspace
  (columns dropped) with a live, firing automation, runs v45 twice through the real
  `UpdateWorkspace`, then checks the column shapes (category nullable, tags NOT NULL DEFAULT
  `'{}'`), existing rows (NULL / `'{}'`), both indexes, and that the live automation's trigger
  still enrols a contact after the migration.
- `tests/integration/automation_list_navigation_test.go`: over the real HTTP stack — `q`
  substring + case-insensitivity + literal `%`/`_`, exact `category` and `__none__`, `tags`
  match-any, `sort=name` ordering, unknown sort → 400, `categories` ignoring the filters with
  NULL as `""`, and the create/update round-trip (lowercasing on save, omission keeping stored
  values).
- `go vet -tags integration ./tests/integration/` passes (they compile); running them needs
  `INTEGRATION_TESTS=true` and a Postgres the brief forbids starting (`No docker`).

## Self-review (brief rule 10)

What I checked over `git diff 233476bc..HEAD`:

- Every sqlmock fixture touched by the two new columns (Create/GetByID/List/Update/UpdateTx/
  UpdateIfStatus/IncludeDeleted) — column order matches the SELECT, values in the right positions.
- Squirrel rendering pitfalls verified empirically: `sq.Eq{"name ILIKE": …}` renders broken SQL
  (`name ILIKE = $1`), so the LIKE uses `sq.ILike` and the tags overlap uses `sq.Expr("tags && ?")`
  with a bound `pq.Array`; map-key ordering (alphabetical) is asserted in the tests.
- Found and fixed in review: the repository sort parser accepted any suffix after `:` (only the
  column was whitelisted) — now the suffix too must be `asc`/`desc` (`b0b1b0ce`); the list answer
  could serialise `categories: null` on a workspace with no automations — now `[]`.
- Omitted-category/tags preservation sits after `GetByID` and before `UpdateIfStatus`, mirroring
  `list_id`; status transitions (activate/pause) round-trip the fields through GetByID's scan, so
  they cannot be lost by a transition.
- `AutomationsPage`: search debounce cancels its timer on re-render; URL patches are functional
  (`prev => ({...prev, ...patch})`) so concurrent filter changes don't clobber each other; page
  resets to 1 on every filter change; the localStorage view is only a default, the URL param wins.
- Console regression sweep beyond the brief's targets: the router change broke
  `src/__tests__/pages.smoke.test.tsx` (its `../router` mock lacked `workspaceAutomationsRoute`) —
  mock updated, suite green again. The full `npm test` then exposed the i18n completeness gate
  (see the suite section): the 13 new messages are now translated in all seven catalogues, and
  the still-failing entries were proven pre-existing by diffing the untranslated sets of every
  catalogue against the base commit (`same-set: True` for each locale).

## Every file changed

Backend:
- `CHANGELOG.md`
- `config/config.go`
- `internal/database/init.go`
- `internal/domain/automation.go`
- `internal/domain/automation_test.go`
- `internal/domain/mocks/mock_automation_repository.go` (regenerated)
- `internal/domain/mocks/mock_automation_service.go` (regenerated)
- `internal/http/automation_handler.go`
- `internal/http/automation_handler_test.go`
- `internal/migrations/manager_runwindow_test.go`
- `internal/migrations/v45.go` (new)
- `internal/migrations/v45_test.go` (new)
- `internal/repository/automation_postgres.go`
- `internal/repository/automation_postgres_test.go`
- `internal/repository/automation_update_test.go`
- `internal/service/automation_service.go`
- `internal/service/automation_service_test.go`
- `tests/integration/automation_list_navigation_test.go` (new)
- `tests/integration/v45_automation_category_tags_migration_test.go` (new)

Console:
- `console/src/components/automations/AutomationsTable.tsx` (new)
- `console/src/components/automations/AutomationsTable.test.tsx` (new)
- `console/src/components/automations/UpsertAutomationDrawer.tsx`
- `console/src/components/automations/UpsertAutomationDrawer.test.tsx` (new)
- `console/src/components/automations/context/AutomationContext.tsx`
- `console/src/components/automations/context/automationContextValue.ts`
- `console/src/i18n/locales/{ca,de,en,es,fr,it,ja,pt-BR}.po` (lingui extract)
- `console/src/pages/AutomationsPage.tsx`
- `console/src/pages/AutomationsPage.test.tsx`
- `console/src/router.tsx`
- `console/src/services/api/automation.ts`
- `console/src/services/api/automation.test.ts`
- `console/src/__tests__/pages.smoke.test.tsx` (router mock gained the automations route)

## Deviations and things not done

- **Sort whitelist**: the plan lists `enrolled` as a sortable column; the brief's hard rule 6
  fixes the whitelist to `name`, `updated_at`, `status`, `created_at` — the brief wins. `enrolled`
  is a JSONB stat, not a column, so it would need a different ordering mechanism anyway.
- **Table "active" column**: the plan's column list says "active", but `AutomationStats` carries
  enrolled/completed/exited/failed — there is no active stat. The table shows exited instead (the
  card's four stats), as the brief's "stats from automation.stats" requires.
- **Integration tests not run**: no Postgres in this environment (`No docker` hard rule). Written
  and compiling (`go vet -tags integration`).
- **Playwright / screenshots / quantitative old-vs-new comparison** (plan's "Build and gates"
  step 3): not run here — they need the real stack; they remain for the deploy-time proof on the
  CRM host, together with the Kanga backfill (plan step 5), which is deliberately out of this
  build (names are not touched).
- `BRIEF-autolist.md` left untracked, as it came with the worktree.
