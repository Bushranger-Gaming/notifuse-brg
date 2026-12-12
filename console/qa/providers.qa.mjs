// QA of Settings > Integrations > Email validation > Edit: the Providers card and the question Save asks, and of the
// lines the pages of an import and of a check say about a paused or slow provider, against a REAL Notifuse server,
// never a mock of its API.
//
//   QA_BASE=http://host:port QA_MAIL=http://host:8025 QA_OUT=/tmp/qa-out QA_EMIT=1 node qa/providers.qa.mjs
//   (in a throwaway container: crmb.sh test <worktree> "export QA_SCRIPT=providers.qa.mjs; $(cat qa-run.sh)" pgmail)
//
// What it needs: a server of this tree WITH the provider pause (groups.<provider>.paused, waiting_by_group in the
// status, the result filter of jobRows), the console it serves at /console/, its Postgres (PGHOST, PGUSER,
// PGPASSWORD) and its mailbox (Mailpit) for the sign-in code. It makes the workspace QA_WORKSPACE (default qademo, zone
// Australia/Brisbane), puts the email validation integration in place with NON-DEFAULT values for everything the form
// does not show, seeds uploads whose waiting people are staged, waiting and retry (one running, one paused), and then
//   - proves with real saves from the form, read back through the API, that each choice of both providers is stored as
//     said, that a save sends only the providers whose choice changed and only their method and paused, and that every
//     other stored setting is kept as it was;
//   - proves the number of the warning against the server's waiting_by_group, the three buttons of the question, the
//     400 the server gives for a checking method of Yahoo, a member's 403, an old stored Yahoo method, and aol.com;
//   - shows every state of the design (G1 to G11, Yahoo, the stop) at 1440, 1728 and 390 wide, with a check for a sideways
//     scroll on every phone screenshot;
//   - reads the pages of an import and of a check, the history, the start page and the split of the check's results.
// Screenshots go to QA_OUT; with QA_EMIT=1 a line "@@FILE <name> <base64>@@" is printed for each, so a run in a throwaway
// container can bring them back. Test data: only made-up addresses at example.test, outlook.com, yahoo.com and aol.com
// with "qa+" names, in uploads and checks that nothing is sent for. The checker's endpoint is a name that cannot resolve
// (validator.invalid): the live checker is never contacted. The failed or slow read of the number is made on the wire by
// Playwright (a real request that is delayed or aborted), because a real server cannot be made to fail on cue.
import { chromium } from '@playwright/test'
import { execFileSync } from 'node:child_process'
import fs from 'node:fs'
import path from 'node:path'

const BASE = (process.env.QA_BASE || '').replace(/\/$/, '')
const MAIL = (process.env.QA_MAIL || '').replace(/\/$/, '')
const WS = process.env.QA_WORKSPACE || 'qademo'
const ROOT = process.env.QA_ROOT || 'qa+root@example.test'
const OUT = process.env.QA_OUT || 'qa-out'
const EMIT = process.env.QA_EMIT === '1'
const WIDTHS = (process.env.QA_WIDTHS || '1440,1728,390').split(',').map(Number)
const ZONE = 'Australia/Brisbane'
const HEIGHT = 900
if (!BASE || !MAIL) throw new Error('QA_BASE and QA_MAIL are required')
fs.mkdirSync(OUT, { recursive: true })

// The drawing is set in Inter and the console is not (its Ant Design theme names the system fonts), so lines break in
// other places in a picture of the console than in the drawing. With QA_FORCE_INTER=1 Inter, which is not in the
// container, is fetched once from its npm package and forced on every page, to compare the pictures line by line. Without
// it the pages are the console's own, which is what the checks above are about.
function loadInter() {
  if (process.env.QA_FORCE_INTER !== '1') return ''
  const dir = process.env.QA_FONT_DIR || '/tmp/fonts'
  try {
    fs.mkdirSync(dir, { recursive: true })
    if (!fs.existsSync(path.join(dir, 'inter-latin-400-normal.woff2'))) {
      const tgz = execFileSync('npm', ['pack', '@fontsource/inter@5', '--silent'], { cwd: dir, encoding: 'utf8', timeout: 90000 }).trim().split('\n').pop()
      execFileSync('tar', ['xzf', tgz, '--strip-components=2', '-C', dir, 'package/files/inter-latin-400-normal.woff2', 'package/files/inter-latin-500-normal.woff2', 'package/files/inter-latin-600-normal.woff2'], { cwd: dir })
    }
    const face = (weight) => `@font-face{font-family:Inter;font-weight:${weight};font-style:normal;src:url(data:font/woff2;base64,${fs.readFileSync(path.join(dir, `inter-latin-${weight}-normal.woff2`)).toString('base64')}) format('woff2')}`
    return [400, 500, 600].map(face).join('') + '*{font-family:Inter,sans-serif !important}'
  } catch (error) {
    console.log(`no Inter: ${String(error).slice(0, 120)}`)
    return ''
  }
}
const INTER = loadInter()

const results = []
function check(name, ok, detail = '') {
  results.push({ name, ok, detail })
  console.log(`${ok ? 'PASS' : 'FAIL'} ${name}${detail ? ` -- ${detail}` : ''}`)
}
const sleep = (ms) => new Promise((resolve) => setTimeout(resolve, ms))

// ---------------------------------------------------------------------------------------------
// The server, through its own API.
// ---------------------------------------------------------------------------------------------
let token = ''
async function raw(method, pathname, body, base = BASE, as = token) {
  const response = await fetch(base + pathname, {
    method,
    headers: { 'Content-Type': 'application/json', ...(as && base === BASE ? { Authorization: `Bearer ${as}` } : {}) },
    body: body === undefined ? undefined : JSON.stringify(body)
  })
  const text = await response.text()
  let json = {}
  try {
    json = text ? JSON.parse(text) : {}
  } catch {
    json = { raw: text.slice(0, 200) }
  }
  return { status: response.status, json, text }
}
async function api(method, pathname, body) {
  const { status, json } = await raw(method, pathname, body)
  if (status >= 400) throw new Error(`${method} ${pathname}: HTTP ${status} ${JSON.stringify(json).slice(0, 300)}`)
  return json
}

async function signInAs(email) {
  const seen = new Set(((await raw('GET', '/api/v1/messages', undefined, MAIL)).json.messages || []).map((m) => m.ID))
  const signin = await raw('POST', '/api/user.signin', { email }, BASE, '')
  if (signin.status >= 400) throw new Error(`sign-in refused: ${signin.status} ${JSON.stringify(signin.json)}`)
  let code = signin.json.code
  for (let i = 0; i < 60 && !code; i++) {
    await sleep(500)
    const fresh = ((await raw('GET', '/api/v1/messages', undefined, MAIL)).json.messages || []).filter((m) => !seen.has(m.ID))
    if (fresh.length > 0) {
      const message = (await raw('GET', `/api/v1/message/${fresh[0].ID}`, undefined, MAIL)).json
      code = /\b(\d{6})\b/.exec(`${message.Text || ''} ${message.Subject || ''}`)?.[1]
    }
  }
  const verified = await raw('POST', '/api/user.verify', { email, code }, BASE, '')
  if (!verified.json.token) throw new Error(`sign-in failed: ${verified.status}`)
  return verified.json.token
}

async function ensureWorkspace() {
  if ((await raw('GET', `/api/workspaces.get?id=${WS}`)).status === 200) return
  await api('POST', '/api/workspaces.create', {
    id: WS,
    name: 'QA demo',
    settings: { timezone: ZONE, website_url: 'https://example.test', default_language: 'en', languages: ['en'] }
  })
}

// ---------------------------------------------------------------------------------------------
// The integration: every setting the form does not show has a NON-DEFAULT value, so that a save that resets one shows.
// ---------------------------------------------------------------------------------------------
// The throwaway stock Reacher of the container (crmb.sh test ... pgmailreacher): a checker that answers, for the pages
// where a job waits at a paused provider (a checker that does not answer is the reason before it). Never the live one.
const REACHER = process.env.REACHER_TEST_URL || ''
const HIDDEN = {
  endpoint_url: 'https://validator.invalid',
  access_client_id: 'qa-client-id.access',
  access_client_secret: 'qa-placeholder-secret',
  enabled: true,
  pace_per_minute: 6,
  daily_cap: 1234,
  unknown_retry_minutes: 45,
  typo_suggestions: false,
  disposable_check: false,
  probe_ip: '203.0.113.7',
  control_address: 'qa-control@example.test',
  web_stop_max: 9,
  web_stop_outlook_max: 11
}
const OTHER_GROUPS = {
  gmail: { method: 'smtp', pace_per_minute: 7, unknown_policy: 'not_checked' },
  apple: { method: 'smtp', pace_per_minute: 5 },
  other: { method: 'smtp', pace_per_minute: 9, unknown_page_policy: 'not_checked' }
}
const MS_HIDDEN = { pace_per_minute: 3, seconds_between_checks: 180, unknown_policy: 'not_checked', unknown_page_policy: 'not_checked', safe_proves_mailbox: false }

/** The two choices as the groups of a save that sets them: ms is check | pause | off, yahoo is off | pause. */
function settingsFor({ ms = 'check', yahoo = 'off' } = {}) {
  return {
    ...HIDDEN,
    groups: {
      ...OTHER_GROUPS,
      microsoft: { ...MS_HIDDEN, method: ms === 'off' ? 'off' : 'browser', paused: ms === 'pause' },
      yahoo: { method: 'off', paused: yahoo === 'pause' }
    }
  }
}

async function integration() {
  const workspace = (await api('GET', `/api/workspaces.get?id=${WS}`)).workspace
  return (workspace.integrations || []).find((i) => i.type === 'email_validation')
}
const settingsOf = async () => (await integration())?.email_validation_settings

/** Puts the integration in a state through the API, the way a script does. */
async function setIntegration(settings) {
  const existing = await integration()
  if (existing) {
    await api('POST', '/api/workspaces.updateIntegration', {
      workspace_id: WS,
      integration_id: existing.id,
      name: 'Email validation',
      email_validation_settings: settings
    })
  } else {
    await api('POST', '/api/workspaces.createIntegration', {
      workspace_id: WS,
      name: 'Email validation',
      type: 'email_validation',
      email_validation_settings: settings
    })
  }
}
const reset = (choices) => setIntegration(settingsFor(choices))

/** The validator answers (the container's Reacher, no Cloudflare Access) or does not (the name that cannot resolve). */
async function setReachable(on, choices) {
  const base = settingsFor(choices)
  if (on) {
    delete base.access_client_id
    delete base.access_client_secret
    base.endpoint_url = REACHER
  }
  await setIntegration(base)
  if (on) {
    // The server remembers the answer of its reachability call for a while: ask it now.
    const stored = await integration()
    for (let i = 0; i < 20; i++) {
      const test = await raw('POST', '/api/emailValidation.testConnection', { workspace_id: WS, integration_id: stored.id })
      const status = await api('GET', `/api/emailValidation.status?workspace_id=${WS}`)
      if (test.json.reachable === true && status.reachable === true) return true
      await sleep(1500)
    }
    return false
  }
  return true
}

/** What the stored settings say Microsoft and Yahoo are set to, read the way the console reads them. */
function choicesOf(settings) {
  const read = (provider) => {
    const group = settings?.groups?.[provider] || {}
    if (group.paused === true) return 'pause'
    if (provider === 'microsoft' && (group.method === 'browser' || group.method === 'smtp')) return 'check'
    return 'off'
  }
  return { ms: read('microsoft'), yahoo: read('yahoo') }
}

/** The leaf paths where two settings differ, the secret's encrypted form left out. */
function diff(a, b, prefix = '') {
  if (a === b) return []
  if (a && b && typeof a === 'object' && typeof b === 'object') {
    const keys = new Set([...Object.keys(a), ...Object.keys(b)])
    return [...keys].filter((k) => !k.startsWith('encrypted')).flatMap((k) => diff(a[k], b[k], prefix ? `${prefix}.${k}` : k))
  }
  return JSON.stringify(a) === JSON.stringify(b) ? [] : [prefix]
}
/** A stored `paused: false` and an absent one are the same thing. */
const normalise = (settings) => {
  const copy = JSON.parse(JSON.stringify(settings || {}))
  for (const group of Object.values(copy.groups || {})) if (group.paused === false) delete group.paused
  return copy
}

// ---------------------------------------------------------------------------------------------
// The database: seeded uploads, the stop of the Microsoft lane, a member.
// ---------------------------------------------------------------------------------------------
const DB = `notifuse_ws_${WS.replace(/-/g, '_')}`
function psql(db, text) {
  return execFileSync('psql', ['-X', '-q', '-t', '-A', '-v', 'ON_ERROR_STOP=1', '-d', db], {
    input: text,
    encoding: 'utf8',
    env: process.env,
    stdio: ['pipe', 'pipe', 'inherit']
  }).trim()
}
const sql = (text) => psql(DB, text)
const sysSql = (text) => psql('notifuse_system', text)
const lit = (value) => `'${String(value).replace(/'/g, "''")}'`
const DOMAIN = { microsoft: 'outlook.com', yahoo: 'yahoo.com', gmail: 'gmail.com' }
const SEED_PREFIX = 'qa-prov-'

/**
 * An upload as the worker leaves it: its counters and its rows. `people` is a list of { group, state, n } with state
 * staged, waiting or retry; the server's pending_groups of the job is their sum by group.
 */
function seedUpload({ name, state = 'running', people }) {
  const count = (s) => people.filter((p) => p.state === s).reduce((sum, p) => sum + p.n, 0)
  const pending = {}
  for (const p of people) pending[p.group] = (pending[p.group] || 0) + p.n
  const total = people.reduce((sum, p) => sum + p.n, 0)
  const id = sql(`
    INSERT INTO email_validation_jobs (kind, name, list_ids, state, created_by, created_at, updated_at, total,
      n_staged, n_waiting, n_retry, n_approved, n_passed_safe, n_passed_risky, n_skipped, n_not_checked, n_already_in_crm, n_suppressed,
      n_rejected, n_cancelled, rejects, pending_groups)
    VALUES ('upload', ${lit(SEED_PREFIX + name)}, ARRAY['qacold']::text[], ${lit(state)}, 'adrian@example.test', now() - interval '2 hours', now(), ${total},
      ${count('staged')}, ${count('waiting')}, ${count('retry')}, 0, 0, 0, 0, 0, 0, 0, 0, 0, '{}'::jsonb, ${lit(JSON.stringify(pending))}::jsonb)
    RETURNING id;`).split('\n')[0].trim()
  let base = 0
  for (const p of people) {
    sql(`
      INSERT INTO email_validation_rows (job_id, row_number, email, state, attempts, retry_at, provider_group)
      SELECT ${lit(id)}, ${base} + g, 'qa+${name}-${p.group}-${p.state}-' || lpad(g::text, 6, '0') || '@${DOMAIN[p.group]}', ${lit(p.state)},
             ${p.state === 'retry' ? 1 : 0}, ${p.state === 'retry' ? "now() + interval '30 minutes'" : 'NULL'}, ${lit(p.group)}
      FROM generate_series(1, ${p.n}) g;`)
    base += p.n
  }
  return id
}

function clearSeeds() {
  sql(`DELETE FROM email_validation_rows WHERE job_id IN (SELECT id FROM email_validation_jobs WHERE name LIKE '${SEED_PREFIX}%');
       DELETE FROM email_validation_jobs WHERE name LIKE '${SEED_PREFIX}%';`)
}

/** The waiting people of the design: 5,400 at Microsoft and 120 at Yahoo over a running and a paused upload. */
const WAITING = { microsoft: 5400, yahoo: 120 }
function seedWaiting() {
  clearSeeds()
  const running = seedUpload({
    name: 'running',
    people: [
      { group: 'microsoft', state: 'staged', n: 100 },
      { group: 'microsoft', state: 'waiting', n: 3000 },
      { group: 'microsoft', state: 'retry', n: 50 }
    ]
  })
  const paused = seedUpload({
    name: 'paused',
    state: 'paused',
    people: [
      { group: 'microsoft', state: 'waiting', n: 2250 },
      { group: 'yahoo', state: 'waiting', n: 120 }
    ]
  })
  return { running, paused }
}

/** The free rules are over for a seeded upload: what was staged waits for its check, as the worker leaves it. */
function endRules(jobId) {
  sql(`UPDATE email_validation_rows SET state = 'waiting' WHERE job_id = ${lit(jobId)} AND state = 'staged';
       UPDATE email_validation_jobs SET n_waiting = n_waiting + n_staged, n_staged = 0 WHERE id = ${lit(jobId)};`)
}

function stopLane() {
  sql(`UPDATE email_validation_state SET web_stopped = TRUE, web_stopped_at = '2026-12-12T09:52:00Z', web_stopped_silent = 6, web_stopped_of = 30,
         web_stopped_window = 'a', web_a_silent = 6, web_a_of = 30, web_b_silent = 2, web_b_of = 30,
         web_restarted_at = NULL, web_restarted_by = NULL, web_restart_reason = NULL WHERE id = 1;`)
}
function clearLane() {
  sql(`UPDATE email_validation_state SET web_stopped = FALSE, web_stopped_at = NULL, web_stopped_silent = 0, web_stopped_of = 0, web_stopped_window = NULL,
         web_a_silent = 0, web_a_of = 0, web_b_silent = 0, web_b_of = 0, web_restarted_at = NULL, web_restarted_by = NULL, web_restart_reason = NULL WHERE id = 1;`)
}

function seedMember(email, role, permissions) {
  const id = sysSql(`
    INSERT INTO users (id, type, email, name, language, created_at, updated_at)
    VALUES (gen_random_uuid(), 'user', ${lit(email)}, ${lit(email.split('@')[0])}, 'en', now(), now())
    ON CONFLICT (email) DO UPDATE SET updated_at = now() RETURNING id;`).split('\n')[0].trim()
  sysSql(`
    INSERT INTO user_workspaces (user_id, workspace_id, role, permissions, created_at, updated_at)
    VALUES (${lit(id)}, ${lit(WS)}, ${lit(role)}, ${lit(JSON.stringify(permissions))}::jsonb, now(), now())
    ON CONFLICT (user_id, workspace_id) DO UPDATE SET role = EXCLUDED.role, permissions = EXCLUDED.permissions, updated_at = now();`)
  return id
}

/** A finished check with every kind of passed row: safe, risky, delivered and not checked, and some rejected. */
function seedFinishedCheck() {
  const id = '4f6a2a10-2222-4222-8222-000000000001'
  const rows = [
    ...Array.from({ length: 6 }, (_, i) => ({ email: `qa+ok${i + 1}@example.test`, state: 'passed', result: 'safe' })),
    ...Array.from({ length: 2 }, (_, i) => ({ email: `qa+risk${i + 1}@example.test`, state: 'passed', result: 'risky' })),
    ...Array.from({ length: 2 }, (_, i) => ({ email: `qa+deliv${i + 1}@example.test`, state: 'passed', result: 'delivered' })),
    ...Array.from({ length: 4 }, (_, i) => ({ email: `qa+yahoo${i + 1}@yahoo.com`, state: 'passed', result: 'not_checked' })),
    ...Array.from({ length: 3 }, (_, i) => ({ email: `qa+gone${i + 1}@example.test`, state: 'rejected', code: 'invalid', reason: 'The mail server says this mailbox does not exist' }))
  ]
  sql(`DELETE FROM email_validation_rows WHERE job_id = ${lit(id)}; DELETE FROM email_validation_jobs WHERE id = ${lit(id)};`)
  sql(`INSERT INTO email_validation_jobs (id, kind, name, content_hash, list_ids, state, created_by, created_at, updated_at, finished_at, total,
         n_passed_safe, n_passed_risky, n_skipped, n_not_checked, n_rejected, rejects)
       VALUES (${lit(id)}, 'check', ${lit(SEED_PREFIX + 'check.csv')}, 'seed-providers', '{}', 'finished', 'adrian@example.test',
         now() - interval '3 hours', now() - interval '3 hours' + interval '7 minutes', now() - interval '3 hours' + interval '7 minutes', ${rows.length},
         6, 2, 2, 4, 3, '{"invalid": 3}'::jsonb);`)
  sql(`INSERT INTO email_validation_rows (job_id, row_number, email, state, result, reason_code, reason, stage, attempts, checked_at, provider_group) VALUES
       ${rows
         .map(
           (r, i) =>
             `(${lit(id)}, ${i + 1}, ${lit(r.email)}, ${lit(r.state)}, ${r.result ? lit(r.result) : 'NULL'}, ${r.code ? lit(r.code) : 'NULL'}, ${r.reason ? lit(r.reason) : 'NULL'}, 'probe', 0, now() - interval '3 hours' + ${i} * interval '1 second', ${r.email.endsWith('yahoo.com') ? "'yahoo'" : "'other'"})`
         )
         .join(',\n')};`)
  return { id, rows }
}

// ---------------------------------------------------------------------------------------------
// The console, in a browser.
// ---------------------------------------------------------------------------------------------
/**
 * On a narrow screen (a phone) nothing may scroll sideways: the document is no wider than the window, and no element of
 * the content reaches past the window unless a box that scrolls on its own holds it and stays inside the window itself.
 */
async function noSidewaysScroll(page, name, width) {
  const found = await page.evaluate(() => {
    const view = document.documentElement.clientWidth
    const doc = document.documentElement.scrollWidth
    const scrolls = (el) => ['auto', 'scroll', 'hidden', 'clip'].includes(getComputedStyle(el).overflowX)
    const held = (el) => {
      for (let p = el.parentElement; p && p !== document.body && p !== document.documentElement; p = p.parentElement) {
        if (scrolls(p) && p.getBoundingClientRect().right <= view + 1) return true
      }
      return false
    }
    const loose = (el) => {
      for (let p = el; p && p !== document.body; p = p.parentElement) {
        const style = getComputedStyle(p)
        if (style.visibility === 'hidden' || style.display === 'none') return true
        if (p.className && typeof p.className === 'string' && /\bsr-only\b/.test(p.className)) return true
      }
      return false
    }
    const out = []
    // The drawer and the question are fixed layers: what is inside them is judged against the window as well.
    for (const el of document.body.querySelectorAll('*')) {
      const r = el.getBoundingClientRect()
      if (r.width === 0 || r.height === 0 || r.right <= view + 1) continue
      if (loose(el) || held(el)) continue
      if (el.closest('.ant-drawer-mask, .ant-modal-mask')) continue
      out.push(`${el.tagName.toLowerCase()}${el.getAttribute('data-testid') ? `[${el.getAttribute('data-testid')}]` : ''} right=${Math.round(r.right)}`)
      if (out.length >= 4) break
    }
    // Inside the layers themselves: a box that scrolls on its own sideways is the fault, not the cure.
    const inside = [...document.querySelectorAll('.ant-drawer-body, .ant-modal-body, .ant-modal-content')]
      .filter((el) => el.scrollWidth > el.clientWidth + 1)
      .map((el) => `${el.className.split(' ')[0]} scrollWidth=${el.scrollWidth} clientWidth=${el.clientWidth}`)
    return { view, doc, out, inside }
  })
  check(`[${width}] ${name}: nothing scrolls sideways`, found.doc <= found.view && found.out.length === 0 && found.inside.length === 0, JSON.stringify(found))
}

async function shot(page, name, width, options = {}) {
  await sleep(options.settle ?? 500)
  if (width <= 480) await noSidewaysScroll(page, name, width)
  const file = `${name}-${width}.png`
  const full = path.join(OUT, file)
  // A tall window shows the whole drawer in one picture (the form is longer than the usual 900).
  if (options.tall) await page.setViewportSize({ width, height: 1500 })
  if (options.element) await page.locator(options.element).first().screenshot({ path: full })
  else await page.screenshot({ path: full, fullPage: false })
  if (options.tall) await page.setViewportSize({ width, height: HEIGHT })
  if (EMIT) console.log(`@@FILE ${file} ${fs.readFileSync(full).toString('base64')}@@`)
}

async function newPage(browser, width, as = token) {
  // The browser is in another zone than the workspace (Brisbane) on purpose: a time that follows the browser would show.
  const context = await browser.newContext({ viewport: { width, height: HEIGHT }, timezoneId: 'Europe/Malta', locale: 'en-US', acceptDownloads: true })
  await context.addInitScript((t) => localStorage.setItem('auth_token', t), as)
  if (INTER) {
    await context.addInitScript((css) => {
      document.addEventListener('DOMContentLoaded', () => {
        const style = document.createElement('style')
        style.textContent = css
        document.head.appendChild(style)
      })
    }, INTER)
  }
  const page = await context.newPage()
  const seen = { saves: [], statusCalls: 0, errors: [] }
  page.on('request', (r) => {
    if (r.method() === 'POST' && r.url().includes('/api/workspaces.updateIntegration')) seen.saves.push(JSON.parse(r.postData() || '{}'))
    if (r.url().includes('/api/emailValidation.status')) seen.statusCalls++
  })
  page.on('pageerror', (e) => seen.errors.push(String(e).slice(0, 200)))
  return { context, page, seen }
}

const settingsUrl = `${BASE}/console/workspace/${WS}/settings/integrations`
const areaUrl = (sub = '') => `${BASE}/console/workspace/${WS}/contacts/import${sub}`
const DRAWER = '.ant-drawer-content-wrapper'
const CARD = '[data-testid=providers-card]'
const QUESTION = '.ant-modal'
const textOf = async (locator) => ((await locator.innerText()) || '').replace(/\s+/g, ' ').trim()

/** Opens the drawer of the email validation integration and waits until the card is there. */
async function openForm(page, { member = false } = {}) {
  await page.goto(settingsUrl, { waitUntil: 'domcontentloaded' })
  // Language-free: the tab by its key, the button of the table row by its icon or the last button of the card.
  await page.locator('[data-node-key=validation]').click({ timeout: 30000 })
  const edit = page
    .locator(`button:has(.anticon-${member ? 'info-circle' : 'edit'})`)
    .or(page.locator('[data-testid=email-validation-card] .ant-btn').last())
    .first()
  await edit.click({ timeout: 30000 })
  await page.waitForSelector('[data-testid=providers-card]', { timeout: 30000 })
}
/** The numbers are in: the card no longer says it is counting (a read that failed on purpose is also an end). */
const settled = (page) =>
  page.waitForFunction(() => !document.querySelector('[data-testid=providers-card]')?.innerText.includes('Counting'), null, { timeout: 30000 })

const card = (page) => page.getByTestId('providers-card')
const group = (page, provider) => card(page).getByRole('radiogroup', { name: provider })
const radio = (page, provider, choice) => group(page, provider).getByRole('radio', { name: choice })
/** The visible option of a group is its label: the input itself is hidden by the design. */
const choose = (page, provider, choice) => group(page, provider).locator('label', { hasText: new RegExp(`^${choice}$`) }).click()
const chooseNth = (page, provider, index) => group(page, provider).locator('label').nth(index).click()
const checkedOf = async (page, provider) => {
  const out = []
  for (const choice of ['Check', 'Pause', 'Off']) if (await radio(page, provider, choice).isChecked()) out.push(choice)
  return out
}
const saveButton = (page) => page.locator('.ant-drawer-footer .ant-btn-primary')
/** The question Save asks (the drawer is a dialog as well). */
const dialog = (page) => page.locator('.ant-modal[role=dialog]')
const comma = (n) => n.toLocaleString('en-US')
const PACE = 'Minutes between two checks at Microsoft'
const paceField = (page) => page.getByLabel(PACE)
/** Types a pace into the field and leaves it, as a person does. */
const typePace = async (page, minutes) => {
  await paceField(page).fill(minutes)
  await paceField(page).blur()
}

/** The groups a save sent, or undefined; the other fields of the request are not the card's business. */
const sentGroups = (seen) => seen.saves.map((s) => s.email_validation_settings?.groups)

// ---------------------------------------------------------------------------------------------
// One transition, done in the form with a real save and read back through the API.
// ---------------------------------------------------------------------------------------------
/**
 * start: the choices the integration is put in before; act(page) does the clicks up to and including the one that saves;
 * body: the groups the save must have sent (undefined: no groups at all); stored: the choices the API must read back;
 * paths: the only paths of the stored settings that may differ from before.
 */
async function transition(browser, name, { start, act, body, stored, paths }) {
  seedWaiting()
  await reset(start)
  const before = normalise(await settingsOf())
  const { context, page, seen } = await newPage(browser, 1440)
  await openForm(page)
  await settled(page)
  await act(page, seen)
  await page.waitForFunction(() => !document.querySelector('.ant-drawer-open'), null, { timeout: 15000 }).catch(() => undefined)
  await sleep(600)
  const after = normalise(await settingsOf())
  const sent = sentGroups(seen)
  check(`${name}: one save, which sent ${body === undefined ? 'no groups' : JSON.stringify(body)}`, seen.saves.length === 1 && JSON.stringify(sent[0] ?? null) === JSON.stringify(body ?? null), JSON.stringify(sent))
  check(`${name}: the API reads back Microsoft ${stored.ms}, Yahoo ${stored.yahoo}`, JSON.stringify(choicesOf(after)) === JSON.stringify(stored), JSON.stringify(choicesOf(after)))
  const changed = diff(before, after)
  const strays = changed.filter((p) => !paths.includes(p))
  check(`${name}: everything else stored is kept (only ${paths.join(', ') || 'nothing'} may differ)`, strays.length === 0, `changed ${JSON.stringify(changed)}`)
  await context.close()
}

async function main() {
  console.log(`font: ${INTER ? 'Inter forced on every page (QA_FORCE_INTER=1)' : "the console's own"}`)
  token = await signInAs(ROOT)
  check('signed in through the real server and its mailbox', Boolean(token))
  await ensureWorkspace()
  const memberEmail = 'qa+member@example.test'
  seedMember(memberEmail, 'member', { workspace: { read: true, write: false }, contacts: { read: true, write: false }, lists: { read: true, write: false } })
  const memberToken = await signInAs(memberEmail)

  const browser = await chromium.launch()
  const allErrors = []
  try {
    // ===========================================================================================
    // Phase 1: the server, through its API.
    // ===========================================================================================
    seedWaiting()
    await reset({ ms: 'check', yahoo: 'off' })
    const first = await settingsOf()
    check('the integration is stored with the non-default values of everything the form does not show',
      first?.pace_per_minute === 6 && first?.daily_cap === 1234 && first?.unknown_retry_minutes === 45 && first?.typo_suggestions === false &&
        first?.web_stop_max === 9 && first?.groups?.gmail?.pace_per_minute === 7 && first?.groups?.microsoft?.seconds_between_checks === 180 &&
        first?.groups?.microsoft?.unknown_policy === 'not_checked', JSON.stringify(first).slice(0, 300))

    let status = await api('GET', `/api/emailValidation.status?workspace_id=${WS}`)
    check('the server counts the waiting people of the running AND the paused upload, staged, waiting and retry together: 5,400 at Microsoft, 120 at Yahoo',
      status.waiting_by_group?.microsoft === WAITING.microsoft && status.waiting_by_group?.yahoo === WAITING.yahoo, JSON.stringify(status.waiting_by_group))

    for (const method of ['smtp', 'browser']) {
      const refused = await raw('POST', '/api/workspaces.updateIntegration', {
        workspace_id: WS,
        integration_id: (await integration()).id,
        name: 'Email validation',
        email_validation_settings: { ...settingsFor(), groups: { yahoo: { method } } }
      })
      check(`the server refuses the method ${method} for Yahoo with a 400 and the reason`, refused.status === 400 && /Yahoo says yes/.test(JSON.stringify(refused.json)), `${refused.status} ${JSON.stringify(refused.json).slice(0, 160)}`)
    }
    check('a refused save changed nothing', diff(normalise(await settingsOf()), normalise(first)).length === 0)

    // An old stored Yahoo method (v55 wrote one): the workspace can still save, and the form reads Yahoo as Off.
    sysSql(`UPDATE workspaces SET integrations = (
      SELECT jsonb_agg(CASE WHEN i->>'type' = 'email_validation'
        THEN jsonb_set(i, '{email_validation_settings,groups,yahoo}', '{"method":"smtp","pace_per_minute":2}'::jsonb, true) ELSE i END)
      FROM jsonb_array_elements(integrations) i) WHERE id = ${lit(WS)};`)
    const oldYahoo = await settingsOf()
    check('an old Yahoo method is stored by hand (smtp), as the first version wrote it', oldYahoo?.groups?.yahoo?.method === 'smtp', JSON.stringify(oldYahoo?.groups?.yahoo))
    {
      const { context, page, seen } = await newPage(browser, 1440)
      await openForm(page)
      await settled(page)
      check('the form reads the old Yahoo method as Off, with Check unavailable', JSON.stringify(await checkedOf(page, 'Yahoo')) === '["Off"]' && (await radio(page, 'Yahoo', 'Check').isDisabled()))
      await page.getByRole('switch', { name: 'Typo suggestions' }).click()
      await saveButton(page).click()
      await page.waitForFunction(() => !document.querySelector('.ant-drawer-open'), null, { timeout: 15000 }).catch(() => undefined)
      await sleep(500)
      const saved = await settingsOf()
      check('a workspace with an old stored Yahoo method can still save: the save went through, sent no group, and changed what was asked',
        seen.saves.length === 1 && sentGroups(seen)[0] === undefined && saved?.typo_suggestions === true, `saves=${seen.saves.length} typo=${saved?.typo_suggestions} yahoo=${JSON.stringify(saved?.groups?.yahoo)}`)
      allErrors.push(...seen.errors)
      await context.close()
    }

    // aol.com is in the Yahoo group: a check of aol.com and yahoo.com addresses, with Yahoo paused, waits at Yahoo.
    check('the container has a Reacher to answer as the validator', Boolean(REACHER), 'REACHER_TEST_URL is empty: run with pgmailreacher')
    check('the validator answers (the container\'s own Reacher)', await setReachable(true, { ms: 'pause', yahoo: 'pause' }))
    const aol = await api('POST', '/api/emailValidation.check', { workspace_id: WS, name: `${SEED_PREFIX}aol`, emails: ['qa+aol1@aol.com', 'qa+aol2@aol.com', 'qa+ymail1@ymail.com', 'qa+yahoo1@yahoo.com'] })
    let aolJob
    for (let i = 0; i < 40; i++) {
      aolJob = (await api('GET', `/api/emailValidation.job?workspace_id=${WS}&job_id=${aol.job_id}`)).job
      if (aolJob.waiting_reason === 'provider_paused') break
      await sleep(1000)
    }
    check('aol.com is in the Yahoo group: with Yahoo paused, a check of 2 aol.com, 1 ymail.com and 1 yahoo.com address has 4 people waiting at Yahoo',
      aolJob?.eta?.paused_by_group?.yahoo === 4 && aolJob?.waiting_reason === 'provider_paused', JSON.stringify({ reason: aolJob?.waiting_reason, paused: aolJob?.eta?.paused_by_group, pending: aolJob?.eta?.pending_by_group }))
    await api('POST', '/api/emailValidation.cancelJob', { workspace_id: WS, job_id: aol.job_id })
    await setReachable(false, { ms: 'check', yahoo: 'off' })

    // A member: the server says 403 to a save with groups, and nothing changes.
    await reset({ ms: 'check', yahoo: 'off' })
    const beforeMember = normalise(await settingsOf())
    const forbidden = await raw('POST', '/api/workspaces.updateIntegration', {
      workspace_id: WS,
      integration_id: (await integration()).id,
      name: 'Email validation',
      email_validation_settings: { ...settingsFor(), groups: { microsoft: { paused: true } } }
    }, BASE, memberToken)
    check('a member who saves a group is refused with a 403', forbidden.status === 403, `${forbidden.status} ${JSON.stringify(forbidden.json).slice(0, 120)}`)
    check('the refused member changed nothing', diff(beforeMember, normalise(await settingsOf())).length === 0)

    // ===========================================================================================
    // Phase 2: every state of the design, at every width.
    // ===========================================================================================
    for (const width of WIDTHS) {
      // --- G1: Microsoft Check, Yahoo Off, with the people who wait for their check ---------------------------------
      seedWaiting()
      clearLane()
      await reset({ ms: 'check', yahoo: 'off' })
      {
        const { context, page, seen } = await newPage(browser, width)
        await openForm(page)
        await settled(page)
        await page.getByTestId('microsoft-pace-takes').waitFor({ timeout: 15000 })
        await shot(page, 'G1-form', width, { element: DRAWER, tall: true })
        const text = await textOf(card(page))
        check(`[${width}] G1: the card holds the head, both providers and the number of people who wait, as the server counts them`,
          text.includes('Providers') && text.includes('What happens to Microsoft and Yahoo addresses in an upload. The other providers are always checked.') &&
            text.includes(`${comma(WAITING.microsoft)} waiting people take about 11 d 6 h at this pace.`) && text.includes('Yahoo says yes to every address, so a check tells us nothing.'), text.slice(0, 240))
        check(`[${width}] G1: the number stands once: with a pace of its own the line of the waiting people is left out`, !text.includes('people are waiting for their check.'), text.slice(0, 300))
        check(`[${width}] G1: Microsoft's pace is the stored 180 seconds, as 3 minutes, and says what the 5,400 waiting people take at it`,
          (await paceField(page).inputValue()) === '3' && (await textOf(page.getByTestId('microsoft-pace-takes'))).includes(`${comma(WAITING.microsoft)} waiting people take about 11 d 6 h at this pace.`), await textOf(page.getByTestId('provider-microsoft')))
        check(`[${width}] G1: the pace is under Microsoft's first line, and Yahoo has none`, (await page.getByLabel(PACE).count()) === 1 && (await page.getByTestId('provider-yahoo').getByLabel(PACE).count()) === 0)
        check(`[${width}] G1: Yahoo's Check cannot be chosen and is announced as unavailable with its reason`,
          (await radio(page, 'Yahoo', 'Check').isDisabled()) && (await radio(page, 'Yahoo', 'Check').getAttribute('aria-describedby')) !== null)
        const described = await radio(page, 'Yahoo', 'Check').evaluate((el) => document.getElementById(el.getAttribute('aria-describedby'))?.textContent)
        check(`[${width}] G1: the reason Yahoo's Check is unavailable is what the description of that radio says`, described === 'Yahoo says yes to every address, so a check tells us nothing.', String(described))
        check(`[${width}] G1: the card sits under Enabled and before the pace`, await page.evaluate(() => {
          const c = document.querySelector('[data-testid=providers-card]')
          const sw = document.querySelector('.ant-drawer-body [role=switch]')
          const pace = document.querySelector('.ant-drawer-body #pace_per_minute')
          return Boolean(sw && pace && sw.compareDocumentPosition(c) & Node.DOCUMENT_POSITION_FOLLOWING && c.compareDocumentPosition(pace) & Node.DOCUMENT_POSITION_FOLLOWING)
        }))
        allErrors.push(...seen.errors)
        await context.close()
      }

      // --- G3 Pause with its number, G2 the warning, G5 loading, G7 unreadable ----------------------------------------
      {
        const { context, page, seen } = await newPage(browser, width)
        await openForm(page)
        await settled(page)
        await choose(page, 'Microsoft', 'Pause')
        await page.getByText(`${comma(WAITING.microsoft)} people are waiting. Choose Check and they are checked in the order of the file.`).waitFor({ timeout: 10000 })
        await shot(page, 'G3-pause', width, { element: CARD })

        await choose(page, 'Microsoft', 'Off')
        const warning = page.getByTestId('providers-warning')
        await warning.waitFor({ timeout: 10000 })
        await page.getByText(`Switching Microsoft off adds ${comma(WAITING.microsoft)} waiting people without a check`).waitFor({ timeout: 10000 })
        await shot(page, 'G2-warning', width, { element: CARD })
        if (width <= 480) await shot(page, 'G10-phone-form-warning', width, { element: DRAWER, tall: true })
        const server = (await api('GET', `/api/emailValidation.status?workspace_id=${WS}`)).waiting_by_group.microsoft
        check(`[${width}] G2: the warning names the server's own number of people who wait at Microsoft (${comma(server)})`, (await textOf(warning)).includes(`adds ${comma(server)} waiting people without a check`) && server === WAITING.microsoft, await textOf(warning))
        check(`[${width}] G2: the warning says when they are added, that they are not checked later, and offers Pause instead`,
          (await textOf(warning)).includes('They are added about five minutes after you save, and are not checked later. People in a paused upload are added once you resume it.') &&
            (await textOf(warning)).includes('Choose Pause if you only want to stop asking Microsoft. Then everybody waits.') && (await warning.getByRole('button', { name: 'Pause instead' }).count()) === 1)
        check(`[${width}] G2: choosing Off read the number again`, seen.statusCalls >= 2, `status reads: ${seen.statusCalls}`)
        allErrors.push(...seen.errors)
        await context.close()
      }
      for (const [state, id, hold] of [['loading', 'G5-loading', true], ['unreadable', 'G6-unreadable', false]]) {
        const { context, page, seen } = await newPage(browser, width)
        let reads = 0
        await page.route('**/api/emailValidation.status*', async (route) => {
          reads++
          if (reads === 1) return route.continue()
          if (hold) {
            await sleep(6000)
            return route.continue()
          }
          return route.abort('failed')
        })
        await openForm(page)
        await settled(page)
        await choose(page, 'Microsoft', 'Off')
        if (hold) await page.getByText('Counting the waiting people…').first().waitFor({ timeout: 8000 })
        else await page.getByText("We couldn't read how many people are waiting, so we can't show the number.").waitFor({ timeout: 10000 })
        await shot(page, id, width, { element: CARD })
        const warning = await textOf(page.getByTestId('providers-warning'))
        check(`[${width}] ${state}: the warning says ${state === 'loading' ? 'it is counting' : "it could not read the number"} and shows no number`,
          !/\d[\d,]* waiting people/.test(warning) && warning.includes('Switching Microsoft off adds the waiting people without a check') &&
            (hold ? warning.includes('Counting the waiting people…') : warning.includes("We couldn't read how many people are waiting, so we can't show the number.") && warning.includes('Try again')), warning)
        allErrors.push(...seen.errors)
        await context.close()
      }

      // --- G8/G10: the question, G9/G11: the question with no number ------------------------------------------------
      {
        const { context, page, seen } = await newPage(browser, width)
        await openForm(page)
        await settled(page)
        await choose(page, 'Microsoft', 'Off')
        await page.getByText(`adds ${comma(WAITING.microsoft)} waiting people`).waitFor({ timeout: 10000 })
        await saveButton(page).click()
        const question = dialog(page)
        await question.waitFor({ timeout: 10000 })
        await page.getByText(`${comma(WAITING.microsoft)} waiting people are added without a check`).waitFor({ timeout: 10000 })
        await shot(page, width > 480 ? 'G8-question' : 'G11-phone-question', width, { element: QUESTION })
        const q = await textOf(question)
        check(`[${width}] G8: the question names Microsoft, the number, the five minutes, the Pause way out and the way back, and has the three buttons`,
          q.includes('Switch Microsoft off?') && q.includes(`${comma(WAITING.microsoft)} waiting people are added without a check, starting about five minutes after you switch it off. People in a paused upload are added once you resume it. Nobody is checked later, so emails to some of them can bounce.`) &&
            q.includes('If you only want to stop asking Microsoft, pause it. Then everybody waits and nobody is added.') && q.includes('Set back to Check within five minutes, and the people still waiting are checked after all.') &&
            (await question.getByRole('button').allInnerTexts()).filter((t) => ['Cancel', 'Switch Microsoft off', 'Pause instead'].includes(t.trim())).length === 3, q.slice(0, 200))
        check(`[${width}] G8: nothing was saved yet`, seen.saves.length === 0)
        if (width <= 480) {
          const order = await question.getByRole('button').evaluateAll((els) => els.filter((e) => ['Cancel', 'Switch Microsoft off', 'Pause instead'].includes(e.textContent.trim())).sort((a, b) => a.getBoundingClientRect().top - b.getBoundingClientRect().top).map((e) => e.textContent.trim()))
          check(`[${width}] G11: on a phone the buttons are full width, Pause instead on top and Cancel last`, JSON.stringify(order) === '["Pause instead","Switch Microsoft off","Cancel"]', JSON.stringify(order))
        }
        allErrors.push(...seen.errors)
        await context.close()
      }
      {
        const { context, page, seen } = await newPage(browser, width)
        let reads = 0
        await page.route('**/api/emailValidation.status*', async (route) => {
          reads++
          return reads >= 3 ? route.abort('failed') : route.continue()
        })
        await openForm(page)
        await settled(page)
        await choose(page, 'Microsoft', 'Off')
        await page.getByText(`adds ${comma(WAITING.microsoft)} waiting people`).waitFor({ timeout: 10000 })
        await saveButton(page).click()
        await page.getByText("We couldn't read how many people are waiting. All of them are added without a check").waitFor({ timeout: 10000 })
        await shot(page, width > 480 ? 'G9-question-no-number' : 'G9-phone-question-no-number', width, { element: QUESTION })
        check(`[${width}] G9: with no readable number the question says so and shows none, and Switch off stays possible`,
          !/\d[\d,]* waiting people are added/.test(await textOf(dialog(page))) && (await dialog(page).getByRole('button', { name: 'Switch Microsoft off' }).isEnabled()))
        allErrors.push(...seen.errors)
        await context.close()
      }

      // --- G4: the stop of the Microsoft checks is shown ---------------------------------------------------------------
      stopLane()
      {
        const { context, page, seen } = await newPage(browser, width)
        await openForm(page)
        await settled(page)
        await page.getByTestId('providers-stopped').waitFor({ timeout: 10000 })
        await shot(page, 'G4-stopped', width, { element: CARD })
        const stopped = await textOf(page.getByTestId('providers-stopped'))
        check(`[${width}] G4: the stop says when on the workspace clock, how many wait and that an owner restarts it on the page of the import`,
          stopped.includes('The Microsoft checks stopped') && stopped.includes('They stopped themselves on Sat 12 Dec, 19:52 (Australia/Brisbane), because too many checks got no answer.') &&
            stopped.includes(`${comma(WAITING.microsoft)} people are waiting.`) && stopped.includes('A workspace owner can start them again on the page of the import.'), stopped)
        check(`[${width}] G4: the choice stays on Check and the stop has no button`, JSON.stringify(await checkedOf(page, 'Microsoft')) === '["Check"]' && (await page.getByTestId('providers-stopped').getByRole('button').count()) === 0)
        allErrors.push(...seen.errors)
        await context.close()
      }
      clearLane()

      // --- G6: a member reads it, and cannot change it -----------------------------------------------------------------
      {
        const { context, page, seen } = await newPage(browser, width, memberToken)
        await openForm(page, { member: true })
        await settled(page)
        await shot(page, 'G7-member', width, { element: CARD })
        const text = await textOf(card(page))
        check(`[${width}] G7: a member reads the pace as a sentence, with no field`, (await page.getByLabel(PACE).count()) === 0 && (await textOf(page.getByTestId('microsoft-pace'))).includes('1 check every 3 minutes'))
        check(`[${width}] G7: a member is told that only owners can change this, and every choice is disabled`,
          text.includes('Only workspace owners can change this.') &&
            (await card(page).getByRole('radio').evaluateAll((els) => els.every((e) => e.disabled))), text.slice(0, 160))
        allErrors.push(...seen.errors)
        await context.close()
      }

      // --- Yahoo: Pause, and Off from Pause with its own question and number ---------------------------------------------
      await reset({ ms: 'check', yahoo: 'pause' })
      {
        const { context, page, seen } = await newPage(browser, width)
        await openForm(page)
        await settled(page)
        await shot(page, 'Y1-yahoo-pause', width, { element: CARD })
        check(`[${width}] Yahoo under Pause says nobody is checked or added and that they wait until Off is chosen`,
          (await textOf(page.getByTestId('provider-yahoo'))).includes('Nobody is checked and nobody is added. They wait until you choose Off.'))
        await choose(page, 'Yahoo', 'Off')
        await page.getByText(`Switching Yahoo off adds ${comma(WAITING.yahoo)} waiting people without a check`).waitFor({ timeout: 10000 })
        await saveButton(page).click()
        const q = dialog(page)
        await q.waitFor({ timeout: 10000 })
        await page.getByText(`${comma(WAITING.yahoo)} waiting people are added without a check`).waitFor({ timeout: 10000 })
        await shot(page, 'Y2-yahoo-question', width, { element: QUESTION })
        check(`[${width}] Yahoo's warning and question say the way out without "asking"`,
          (await textOf(page.getByTestId('providers-warning'))).includes('Choose Pause if they should wait instead. Then nobody is added.') &&
            (await textOf(q)).includes('If they should wait instead, pause Yahoo. Then everybody waits and nobody is added.') && !(await textOf(q)).includes('asking'))
        check(`[${width}] Yahoo's question says the way back is Pause, not Check`, (await textOf(q)).includes('Set back to Pause within five minutes, and the people still waiting are not added.') && !(await textOf(q)).includes('checked after all'))
        allErrors.push(...seen.errors)
        await context.close()
      }
      await reset({ ms: 'check', yahoo: 'off' })
    }

    // ===========================================================================================
    // Phase 2b: the other seven languages, on a phone: the card, its warning and the question never scroll sideways.
    // ===========================================================================================
    const HEADINGS = { de: 'Anbieter', fr: 'Fournisseurs', ca: 'Proveïdors', es: 'Proveedores', it: 'Provider', ja: 'プロバイダー', 'pt-BR': 'Provedores' }
    for (const [lang, heading] of Object.entries(HEADINGS)) {
      await api('POST', '/api/user.updateLanguage', { language: lang })
      seedWaiting()
      await reset({ ms: 'check', yahoo: 'pause' })
      for (const width of [390, 360]) {
        const { context, page, seen } = await newPage(browser, width)
        await openForm(page)
        await settled(page)
        const head = await textOf(card(page))
        check(`[${width}] ${lang}: the card is in the language (its heading is ${heading})`, head.includes(heading), head.slice(0, 60))
        await chooseNth(page, 'Microsoft', 2)
        await chooseNth(page, 'Yahoo', 2)
        await page.getByTestId('providers-warning').first().waitFor({ timeout: 10000 })
        await settled(page)
        await shot(page, `L-${lang}-card`, width, { element: CARD })
        await shot(page, `L-${lang}-drawer`, width, { element: DRAWER, tall: true })
        await saveButton(page).click()
        await dialog(page).waitFor({ timeout: 10000 })
        await settled(page)
        await shot(page, `L-${lang}-question`, width, { element: QUESTION })
        check(`[${width}] ${lang}: the question for both providers has its three buttons`, (await dialog(page).locator('.ant-btn').count()) === 3)
        allErrors.push(...seen.errors)
        await context.close()
      }
    }
    await api('POST', '/api/user.updateLanguage', { language: 'en' })

    // ===========================================================================================
    // Phase 3: real saves from the form, one transition each, read back through the API.
    // ===========================================================================================
    const answer = (name) => async (page) => dialog(page).getByRole('button', { name }).click()
    // Microsoft
    await transition(browser, 'Microsoft Check to Pause', {
      start: { ms: 'check' }, act: async (page) => { await choose(page, 'Microsoft', 'Pause'); await saveButton(page).click() },
      body: { microsoft: { paused: true } }, stored: { ms: 'pause', yahoo: 'off' }, paths: ['groups.microsoft.paused']
    })
    await transition(browser, 'Microsoft Pause to Check', {
      start: { ms: 'pause' }, act: async (page) => { await choose(page, 'Microsoft', 'Check'); await saveButton(page).click() },
      body: { microsoft: { paused: false } }, stored: { ms: 'check', yahoo: 'off' }, paths: ['groups.microsoft.paused']
    })
    await transition(browser, 'Microsoft Check to Off, asked and switched off', {
      start: { ms: 'check' }, act: async (page) => { await choose(page, 'Microsoft', 'Off'); await saveButton(page).click(); await dialog(page).waitFor(); await page.getByText('waiting people are added').waitFor(); await answer('Switch Microsoft off')(page) },
      body: { microsoft: { method: 'off', paused: false } }, stored: { ms: 'off', yahoo: 'off' }, paths: ['groups.microsoft.method']
    })
    await transition(browser, 'Microsoft Off to Check', {
      start: { ms: 'off' }, act: async (page) => { await choose(page, 'Microsoft', 'Check'); await saveButton(page).click() },
      body: { microsoft: { method: 'browser', paused: false } }, stored: { ms: 'check', yahoo: 'off' }, paths: ['groups.microsoft.method']
    })
    await transition(browser, 'Microsoft Check to Off, asked and paused instead', {
      start: { ms: 'check' }, act: async (page) => { await choose(page, 'Microsoft', 'Off'); await saveButton(page).click(); await dialog(page).waitFor(); await page.getByText('waiting people are added').waitFor(); await answer('Pause instead')(page) },
      body: { microsoft: { paused: true } }, stored: { ms: 'pause', yahoo: 'off' }, paths: ['groups.microsoft.paused']
    })
    await transition(browser, 'Microsoft Pause to Off, asked and switched off', {
      start: { ms: 'pause' }, act: async (page) => { await choose(page, 'Microsoft', 'Off'); await saveButton(page).click(); await dialog(page).waitFor(); await page.getByText('waiting people are added').waitFor(); await answer('Switch Microsoft off')(page) },
      body: { microsoft: { method: 'off', paused: false } }, stored: { ms: 'off', yahoo: 'off' }, paths: ['groups.microsoft.method', 'groups.microsoft.paused']
    })
    await transition(browser, 'Microsoft Off to Pause, no question', {
      start: { ms: 'off' }, act: async (page) => { await choose(page, 'Microsoft', 'Pause'); await saveButton(page).click() },
      body: { microsoft: { paused: true } }, stored: { ms: 'pause', yahoo: 'off' }, paths: ['groups.microsoft.paused']
    })
    // The pace between Microsoft's checks
    await transition(browser, 'Pace 3 to 2 minutes', {
      start: { ms: 'check' }, act: async (page) => { await typePace(page, '2'); await saveButton(page).click() },
      body: { microsoft: { seconds_between_checks: 120 } }, stored: { ms: 'check', yahoo: 'off' }, paths: ['groups.microsoft.seconds_between_checks']
    })
    await transition(browser, 'Pace 1.5 minutes is 90 seconds', {
      start: { ms: 'check' }, act: async (page) => { await typePace(page, '1.5'); await saveButton(page).click() },
      body: { microsoft: { seconds_between_checks: 90 } }, stored: { ms: 'check', yahoo: 'off' }, paths: ['groups.microsoft.seconds_between_checks']
    })
    await transition(browser, 'Pace 1.3 is rounded to the half minute, 90 seconds', {
      start: { ms: 'check' }, act: async (page) => { await typePace(page, '1.3'); await saveButton(page).click() },
      body: { microsoft: { seconds_between_checks: 90 } }, stored: { ms: 'check', yahoo: 'off' }, paths: ['groups.microsoft.seconds_between_checks']
    })
    await transition(browser, 'Pace 0.2 and 100 stay inside 1 to 60 minutes (60 seconds)', {
      start: { ms: 'check' }, act: async (page) => { await typePace(page, '0.2'); await saveButton(page).click() },
      body: { microsoft: { seconds_between_checks: 60 } }, stored: { ms: 'check', yahoo: 'off' }, paths: ['groups.microsoft.seconds_between_checks']
    })
    await transition(browser, 'Pace 100 minutes is 60 minutes, 3600 seconds', {
      start: { ms: 'check' }, act: async (page) => { await typePace(page, '100'); await saveButton(page).click() },
      body: { microsoft: { seconds_between_checks: 3600 } }, stored: { ms: 'check', yahoo: 'off' }, paths: ['groups.microsoft.seconds_between_checks']
    })
    await transition(browser, 'Pace emptied: 0, and the group pace per minute applies again', {
      start: { ms: 'check' },
      act: async (page) => {
        await paceField(page).fill('')
        await paceField(page).blur()
        check('an empty pace says no time, and the design\'s line of the waiting people is back', (await page.getByTestId('microsoft-pace-takes').count()) === 0 && (await textOf(page.getByTestId('provider-microsoft'))).includes(`${comma(WAITING.microsoft)} people are waiting for their check.`))
        check('an empty pace says what applies now: up to 3 checks a minute (the group\'s own pace per minute)', (await textOf(page.getByTestId('microsoft-no-pace'))).includes('No own pace: up to 3 checks a minute.'), await textOf(page.getByTestId('microsoft-no-pace')))
        await saveButton(page).click()
      },
      body: { microsoft: { seconds_between_checks: 0 } }, stored: { ms: 'check', yahoo: 'off' }, paths: ['groups.microsoft.seconds_between_checks']
    })
    await transition(browser, 'Pace typed, then Pause: the pace is not sent and the stored one is kept', {
      start: { ms: 'check' }, act: async (page) => { await typePace(page, '5'); await choose(page, 'Microsoft', 'Pause'); check('the pace is not shown under Pause', (await paceField(page).count()) === 0); await saveButton(page).click() },
      body: { microsoft: { paused: true } }, stored: { ms: 'pause', yahoo: 'off' }, paths: ['groups.microsoft.paused']
    })
    await transition(browser, 'Pace typed with Off to Check: one group of method, paused and seconds', {
      start: { ms: 'off' }, act: async (page) => { await choose(page, 'Microsoft', 'Check'); await typePace(page, '4'); await saveButton(page).click() },
      body: { microsoft: { method: 'browser', paused: false, seconds_between_checks: 240 } }, stored: { ms: 'check', yahoo: 'off' }, paths: ['groups.microsoft.method', 'groups.microsoft.seconds_between_checks']
    })
    // Yahoo
    await transition(browser, 'Yahoo Off to Pause', {
      start: { yahoo: 'off' }, act: async (page) => { await choose(page, 'Yahoo', 'Pause'); await saveButton(page).click() },
      body: { yahoo: { paused: true } }, stored: { ms: 'check', yahoo: 'pause' }, paths: ['groups.yahoo.paused']
    })
    await transition(browser, 'Yahoo Pause to Off, asked and switched off', {
      start: { yahoo: 'pause' }, act: async (page) => { await choose(page, 'Yahoo', 'Off'); await saveButton(page).click(); await dialog(page).waitFor(); await page.getByText('waiting people are added').waitFor(); await answer('Switch Yahoo off')(page) },
      body: { yahoo: { method: 'off', paused: false } }, stored: { ms: 'check', yahoo: 'off' }, paths: ['groups.yahoo.paused']
    })
    await transition(browser, 'Yahoo Pause to Off, asked and paused instead: Yahoo stays as it is, nothing about it is sent', {
      start: { yahoo: 'pause' }, act: async (page) => { await choose(page, 'Yahoo', 'Off'); await saveButton(page).click(); await dialog(page).waitFor(); await page.getByText('waiting people are added').waitFor(); await answer('Pause instead')(page) },
      body: undefined, stored: { ms: 'check', yahoo: 'pause' }, paths: []
    })
    // Both
    await transition(browser, 'Both Off at once: one question names both, and Switch off saves both', {
      start: { ms: 'check', yahoo: 'pause' },
      act: async (page, seen) => {
        await choose(page, 'Microsoft', 'Off'); await choose(page, 'Yahoo', 'Off'); await saveButton(page).click()
        await dialog(page).waitFor(); await page.getByText('waiting people are added').first().waitFor()
        const q = await textOf(dialog(page))
        check('both Off: one way out for both, said once', (q0 => q0.includes('If they should wait instead, pause Microsoft and Yahoo. Then everybody waits and nobody is added.') && q0.match(/If they should wait instead/g).length === 1 && !q0.includes('asking'))(await textOf(dialog(page))))
        check('both Off: one question that names both, each with its own number', q.includes('Switch Microsoft and Yahoo off?') && q.includes(`${comma(WAITING.microsoft)} waiting people are added`) && q.includes(`${comma(WAITING.yahoo)} waiting people are added`), q.slice(0, 160))
        await answer('Switch Microsoft and Yahoo off')(page)
      },
      body: { microsoft: { method: 'off', paused: false }, yahoo: { method: 'off', paused: false } }, stored: { ms: 'off', yahoo: 'off' }, paths: ['groups.microsoft.method', 'groups.yahoo.paused']
    })
    await transition(browser, 'Both Off at once, then Pause instead: both are paused', {
      start: { ms: 'check', yahoo: 'off' },
      act: async (page) => { await choose(page, 'Microsoft', 'Off'); await choose(page, 'Yahoo', 'Pause'); await choose(page, 'Yahoo', 'Off'); await saveButton(page).click(); await dialog(page).waitFor(); await page.getByText('waiting people are added').first().waitFor(); await answer('Pause instead')(page) },
      body: { microsoft: { paused: true } }, stored: { ms: 'pause', yahoo: 'off' }, paths: ['groups.microsoft.paused']
    })
    await transition(browser, 'Nothing changed: Save sends no groups', {
      start: { ms: 'pause', yahoo: 'pause' }, act: async (page) => { await saveButton(page).click() },
      body: undefined, stored: { ms: 'pause', yahoo: 'pause' }, paths: []
    })
    await transition(browser, 'Off with nobody waiting: no question, saved at once', {
      start: { ms: 'check' },
      act: async (page) => {
        sql(`DELETE FROM email_validation_rows WHERE job_id IN (SELECT id FROM email_validation_jobs WHERE name LIKE '${SEED_PREFIX}%'); DELETE FROM email_validation_jobs WHERE name LIKE '${SEED_PREFIX}%';`)
        await choose(page, 'Microsoft', 'Off')
        await page.waitForFunction(() => !document.querySelector('[data-testid=providers-card]').innerText.includes('Counting'))
        await sleep(300)
        const noWarning = (await page.getByTestId('providers-warning').count()) === 0
        check('Off with nobody waiting: no warning in the card', noWarning)
        await saveButton(page).click()
        await sleep(500)
        check('Off with nobody waiting: no question', (await dialog(page).count()) === 0)
      },
      body: { microsoft: { method: 'off', paused: false } }, stored: { ms: 'off', yahoo: 'off' }, paths: ['groups.microsoft.method']
    })

    // --- the question's other ways out, the keyboard, a double click -------------------------------------------------------
    {
      seedWaiting()
      await reset({ ms: 'check', yahoo: 'off' })
      const before = normalise(await settingsOf())
      const { context, page, seen } = await newPage(browser, 1440)
      await openForm(page)
      await settled(page)
      // Arrow keys move a choice, Yahoo's unavailable Check is skipped.
      await radio(page, 'Microsoft', 'Check').focus()
      await page.keyboard.press('ArrowRight')
      check('the arrow keys move Microsoft from Check to Pause', JSON.stringify(await checkedOf(page, 'Microsoft')) === '["Pause"]')
      await page.keyboard.press('ArrowRight')
      check('and on to Off', JSON.stringify(await checkedOf(page, 'Microsoft')) === '["Off"]')
      await radio(page, 'Yahoo', 'Off').focus()
      await page.keyboard.press('ArrowLeft')
      await page.keyboard.press('ArrowLeft')
      check('Yahoo\'s arrow keys never land on its unavailable Check', !(await checkedOf(page, 'Yahoo')).includes('Check'), JSON.stringify(await checkedOf(page, 'Yahoo')))
      await choose(page, 'Yahoo', 'Off')
      // Cancel: nothing saved, the choice kept, the focus back on Save.
      await saveButton(page).click()
      await dialog(page).waitFor()
      await page.getByText('waiting people are added').waitFor()
      // The focus stays inside while the question is open, both ways.
      const focused = await page.waitForFunction(() => Boolean(document.activeElement?.closest('.ant-modal-wrap')), null, { timeout: 4000 }).then(() => true, () => false)
      check('the focus moves into the question when it opens', focused)
      const leaks = []
      for (const key of ['Tab', 'Tab', 'Tab', 'Tab', 'Tab', 'Tab', 'Shift+Tab', 'Shift+Tab', 'Shift+Tab', 'Shift+Tab', 'Shift+Tab', 'Shift+Tab', 'Shift+Tab']) {
        await page.keyboard.press(key)
        const where = await page.evaluate(() => {
          const el = document.activeElement
          return { inside: Boolean(el?.closest('.ant-modal-wrap')), tag: `${el?.tagName} ${String(el?.className).slice(0, 40)} ${(el?.textContent || '').trim().slice(0, 30)}` }
        })
        if (!where.inside) leaks.push(`${key} -> ${where.tag}`)
      }
      check('the question traps the focus: 13 presses of Tab and Shift+Tab never leave it', leaks.length === 0, leaks.join(' | '))
      check('the question has a title, as the name of the dialog', (await dialog(page).getAttribute('aria-labelledby')) !== null && (await dialog(page).getAttribute('aria-modal')) === 'true')
      await dialog(page).getByRole('button', { name: 'Cancel' }).click()
      await page.waitForFunction(() => !document.querySelector('.ant-modal[role=dialog]'))
      check('Cancel: nothing was saved', seen.saves.length === 0 && diff(before, normalise(await settingsOf())).length === 0)
      check('Cancel: back in the form, the choice kept, and the focus on Save', JSON.stringify(await checkedOf(page, 'Microsoft')) === '["Off"]' && (await page.evaluate(() => document.activeElement?.textContent?.trim())) === 'Save')
      // Escape is Cancel too.
      await saveButton(page).click()
      await dialog(page).waitFor()
      await page.keyboard.press('Escape')
      await page.waitForFunction(() => !document.querySelector('.ant-modal[role=dialog]'))
      check('Escape cancels as well, and the focus is back on Save', seen.saves.length === 0 && (await page.evaluate(() => document.activeElement?.textContent?.trim())) === 'Save')
      // A double click on the answer saves once.
      await saveButton(page).click()
      await dialog(page).waitFor()
      await page.getByText('waiting people are added').waitFor()
      await dialog(page).getByRole('button', { name: 'Switch Microsoft off' }).dblclick()
      await page.waitForFunction(() => !document.querySelector('.ant-drawer-open'), null, { timeout: 15000 }).catch(() => undefined)
      await sleep(500)
      check('a double click on Switch off saves once', seen.saves.length === 1, `saves ${seen.saves.length}`)
      allErrors.push(...seen.errors)
      await context.close()
    }
    {
      await reset({ ms: 'check', yahoo: 'off' })
      const { context, page, seen } = await newPage(browser, 1440)
      await openForm(page)
      await settled(page)
      await choose(page, 'Microsoft', 'Pause')
      await saveButton(page).dblclick()
      await page.waitForFunction(() => !document.querySelector('.ant-drawer-open'), null, { timeout: 15000 }).catch(() => undefined)
      await sleep(500)
      check('a double click on Save saves once', seen.saves.length === 1, `saves ${seen.saves.length}`)
      await context.close()
    }

    // ===========================================================================================
    // Phase 4: the pages that tell about a paused or slow provider, the start page, the split of the results.
    // ===========================================================================================
    {
      const { running, paused } = seedWaiting()
      endRules(running)
      // Microsoft paused, nothing else left: the page of the import says so, and no time is promised.
      check('the validator answers again for this part', await setReachable(true, { ms: 'pause', yahoo: 'off' }))
      let job
      for (let i = 0; i < 30; i++) {
        job = (await api('GET', `/api/emailValidation.job?workspace_id=${WS}&job_id=${running}`)).job
        if (job.waiting_reason === 'provider_paused') break
        await sleep(1000)
      }
      check('the real server says the whole import waits at the paused provider: reason provider_paused, 3,150 people paused at Microsoft, no finish time',
        job.waiting_reason === 'provider_paused' && job.eta?.paused_by_group?.microsoft === 3150 && !job.eta?.finish_at, JSON.stringify({ reason: job.waiting_reason, paused: job.eta?.paused_by_group, finish: job.eta?.finish_at }))
      for (const width of WIDTHS) {
        const { context, page, seen } = await newPage(browser, width)
        await page.goto(areaUrl(`/jobs/${running}`), { waitUntil: 'domcontentloaded' })
        await page.getByTestId('notice-paused-microsoft').waitFor({ timeout: 30000 })
        await shot(page, 'P1-import-provider-paused', width)
        const notice = await textOf(page.getByTestId('notice-paused-microsoft'))
        check(`[${width}] the page of the import says Microsoft is paused, how many wait, what an owner does, and links the settings`,
          notice.includes(`Microsoft is paused: ${comma(3150)} people wait.`) && notice.includes('A workspace owner can set it back to Check in the Email validation settings.') &&
            (await page.getByTestId('notice-paused-microsoft').getByRole('link').count()) === 1, notice)
        check(`[${width}] the page of the import says its state is Waiting: provider paused, and promises no finish`, (await textOf(page.getByTestId('job-state'))).includes('Waiting: provider paused') && !(await page.locator('body').innerText()).includes('Expected to finish'))
        allErrors.push(...seen.errors)
        await context.close()
      }
      {
        const { context, page, seen } = await newPage(browser, WIDTHS[0])
        await page.goto(areaUrl(), { waitUntil: 'domcontentloaded' })
        await page.getByTestId('imports-table').waitFor({ timeout: 30000 })
        await shot(page, 'P2-history', WIDTHS[0])
        check('the history words the state Waiting: provider paused', (await page.getByTestId('imports-table').innerText()).includes('Waiting: provider paused'))
        allErrors.push(...seen.errors)
        await context.close()
      }
      await setReachable(false, { ms: 'pause', yahoo: 'off' })
      // Others still go on: a quiet line, no finish promised. Gmail people are added to the same import.
      sql(`INSERT INTO email_validation_rows (job_id, row_number, email, state, attempts, provider_group)
           SELECT ${lit(running)}, 100000 + g, 'qa+gm-' || lpad(g::text, 4, '0') || '@gmail.com', 'waiting', 0, 'gmail' FROM generate_series(1, 40) g;
           UPDATE email_validation_jobs SET total = total + 40, n_waiting = n_waiting + 40, pending_groups = pending_groups || '{"gmail": 40}'::jsonb WHERE id = ${lit(running)};`)
      for (const width of WIDTHS) {
        const { context, page, seen } = await newPage(browser, width)
        await page.goto(areaUrl(`/jobs/${running}`), { waitUntil: 'domcontentloaded' })
        await page.getByTestId('paused-microsoft').waitFor({ timeout: 30000 })
        await shot(page, 'P3-import-others-go-on', width)
        check(`[${width}] with other providers still going on, the page says it in one quiet line`, (await textOf(page.getByTestId('paused-microsoft'))).includes(`Microsoft is paused: ${comma(3150)} people wait. A workspace owner can set it back to Check in the Email validation settings.`) && (await page.getByTestId('notice-paused-microsoft').count()) === 0)
        allErrors.push(...seen.errors)
        await context.close()
      }
      // Microsoft asked slowly (180 s between checks): the one line of the slow pace.
      await reset({ ms: 'check', yahoo: 'off' })
      for (const width of WIDTHS) {
        const { context, page, seen } = await newPage(browser, width)
        await page.goto(areaUrl(`/jobs/${running}`), { waitUntil: 'domcontentloaded' })
        await page.getByTestId('slow-microsoft').waitFor({ timeout: 30000 })
        await shot(page, 'S1-import-slow-provider', width)
        check(`[${width}] the page says Microsoft is asked slowly, 1 check every 3 minutes, and how many wait for it`,
          (await textOf(page.getByTestId('slow-microsoft'))).includes(`Microsoft is asked slowly: 1 check every 3 minutes. ${comma(3150)} people are waiting for it.`), await textOf(page.getByTestId('slow-microsoft')))
        allErrors.push(...seen.errors)
        await context.close()
      }
      // The start page: no promise of an order across providers.
      for (const width of WIDTHS) {
        const { context, page, seen } = await newPage(browser, width)
        await page.goto(areaUrl('/new'), { waitUntil: 'domcontentloaded' })
        await page.waitForSelector('[data-testid=new-import-page]', { timeout: 30000 })
        await page.setInputFiles('input[type=file]', { name: 'qa-start.csv', mimeType: 'text/csv', buffer: Buffer.from(['email', 'qa+start1@example.test', 'qa+start2@example.test', 'qa+start3@example.test'].join('\n')) })
        await page.waitForSelector('[data-testid=this-import]', { timeout: 20000 })
        await shot(page, 'B1-start-page', width, { settle: 1000 })
        const panel = await textOf(page.getByTestId('this-import'))
        check(`[${width}] the start page says the people of earlier imports still wait, and promises an order only among people at the same provider`,
          /people of earlier imports are still waiting\. People at the same provider are checked in that order\./.test(panel) && !panel.includes('are checked first'), panel.slice(0, 300))
        allErrors.push(...seen.errors)
        await context.close()
      }
      // The check's results: Passed and Not checked are apart.
      const seeded = seedFinishedCheck()
      const rowsOf = async (query) => (await api('GET', `/api/emailValidation.jobRows?workspace_id=${WS}&job_id=${seeded.id}&${query}`)).rows || []
      const passed = await rowsOf('state=passed&result=safe,risky,delivered')
      const notChecked = await rowsOf('result=not_checked')
      check('the real server filters the rows of a check by result: 10 passed (6 safe, 2 risky, 2 delivered) and 4 not checked', passed.length === 10 && notChecked.length === 4, `${passed.length} / ${notChecked.length}`)
      for (const width of WIDTHS) {
        const { context, page, seen } = await newPage(browser, width)
        await page.goto(`${areaUrl('/check')}?job=${seeded.id}`, { waitUntil: 'domcontentloaded' })
        await page.waitForSelector('[data-testid=check-view]', { timeout: 30000 })
        await page.waitForSelector('[data-testid=rows-table], [data-testid=rows-cards], [data-testid=results-on-request]', { timeout: 30000 })
        const labels = await page.locator('.ant-segmented-item-label').allInnerTexts()
        check(`[${width}] the results offer Passed and Not checked as two groups`, JSON.stringify(labels.map((l) => l.trim())) === JSON.stringify(['All', 'Passed', 'Not checked', 'Rejected']), JSON.stringify(labels))
        await page.getByText('Not checked', { exact: true }).locator('xpath=ancestor-or-self::label[contains(@class,"ant-segmented-item")]').first().click()
        await sleep(1200)
        await shot(page, 'R1-check-not-checked', width, { settle: 800 })
        const body = await page.locator('body').innerText()
        check(`[${width}] Not checked shows the 4 not-checked people and no other row`, (body.match(/qa\+yahoo\d@yahoo\.com/g) || []).length === 4 && !/qa\+ok\d@example\.test/.test(body))
        await page.getByText('Passed', { exact: true }).locator('xpath=ancestor-or-self::label[contains(@class,"ant-segmented-item")]').first().click()
        await sleep(1200)
        const passedBody = await page.locator('body').innerText()
        check(`[${width}] Passed shows safe, risky and delivered rows and no not-checked one`, /qa\+ok1@example\.test/.test(passedBody) && !/yahoo\.com/.test(passedBody))
        allErrors.push(...seen.errors)
        await context.close()
      }
    }

    // ===========================================================================================
    // Phase 5 (QA_SLOW=1, about 8 minutes): the five minutes of Off, with the real worker.
    // Microsoft and Yahoo are both switched off at once from the form. A minute later Yahoo is set back to Pause. The
    // people of the running upload at Microsoft are added about five minutes after the save; those of Yahoo, set
    // back in time, are not; those of the paused upload wait for its resume whatever the choice is.
    // ===========================================================================================
    if (process.env.QA_SLOW === '1') {
      try {
        await api('POST', '/api/lists.create', { workspace_id: WS, id: 'qacold', name: 'QA cold', is_double_optin: false, is_public: false })
      } catch {
        // the list is there already
      }
      clearSeeds()
      const running = seedUpload({ name: 'five-running', people: [{ group: 'microsoft', state: 'waiting', n: 40 }, { group: 'yahoo', state: 'staged', n: 20 }, { group: 'yahoo', state: 'waiting', n: 30 }] })
      const paused = seedUpload({ name: 'five-paused', state: 'paused', people: [{ group: 'microsoft', state: 'waiting', n: 25 }, { group: 'yahoo', state: 'waiting', n: 15 }] })
      endRules(running)
      await reset({ ms: 'check', yahoo: 'pause' })
      const waitingNow = async () => (await api('GET', `/api/emailValidation.status?workspace_id=${WS}`)).waiting_by_group
      const before5 = await waitingNow()
      check('five minutes: the waiting people are 65 at Microsoft and 65 at Yahoo to begin with', before5.microsoft === 65 && before5.yahoo === 65, JSON.stringify(before5))
      const { context, page } = await newPage(browser, 1440)
      await openForm(page)
      await settled(page)
      await choose(page, 'Microsoft', 'Off')
      await choose(page, 'Yahoo', 'Off')
      await saveButton(page).click()
      await dialog(page).waitFor()
      await page.getByText('waiting people are added').first().waitFor()
      const savedAt = Date.now()
      await dialog(page).locator('.ant-btn-dangerous, .ant-btn-default.ant-btn-dangerous').first().click()
      await page.waitForFunction(() => !document.querySelector('.ant-drawer-open'), null, { timeout: 15000 }).catch(() => undefined)
      check('five minutes: both are Off now', JSON.stringify(choicesOf(await settingsOf())) === JSON.stringify({ ms: 'off', yahoo: 'off' }))
      // A minute later: Yahoo back to Pause, through the form.
      await sleep(60000)
      await openForm(page)
      await settled(page)
      await choose(page, 'Yahoo', 'Pause')
      await saveButton(page).click()
      await page.waitForFunction(() => !document.querySelector('.ant-drawer-open'), null, { timeout: 15000 }).catch(() => undefined)
      check('five minutes: Yahoo is set back to Pause', JSON.stringify(choicesOf(await settingsOf())) === JSON.stringify({ ms: 'off', yahoo: 'pause' }))
      let added = null
      let last = null
      while (Date.now() - savedAt < 8 * 60 * 1000) {
        last = await waitingNow()
        if (last.microsoft <= 25) {
          added = Math.round((Date.now() - savedAt) / 1000)
          break
        }
        await sleep(10000)
      }
      check(`five minutes: the 40 Microsoft people of the running upload were added without a check about five minutes after the save (${added ?? 'never'} s)`, added !== null && added >= 150 && added <= 480, JSON.stringify(last))
      await sleep(20000)
      const after = await waitingNow()
      check('five minutes: the Microsoft people of the paused upload still wait (25) until it is resumed', after.microsoft === 25, JSON.stringify(after))
      check('five minutes: Yahoo, set back to Pause in time, kept every person waiting: the 50 of the running upload and the 15 of the paused one', after.yahoo === 65, JSON.stringify(after))
      await api('POST', '/api/emailValidation.resumeJob', { workspace_id: WS, job_id: paused })
      let resumed = null
      const resumedAt = Date.now()
      while (Date.now() - resumedAt < 4 * 60 * 1000) {
        const now = await waitingNow()
        if (now.microsoft === 0) {
          resumed = Math.round((Date.now() - resumedAt) / 1000)
          break
        }
        await sleep(10000)
      }
      check(`five minutes: once the paused upload is resumed its Microsoft people are added (${resumed ?? 'never'} s)`, resumed !== null)
      await context.close()
    }

    // A quiet end: the seeds go.
    clearSeeds()
    await reset({ ms: 'check', yahoo: 'off' })
    check('no page error in any page the run opened', allErrors.length === 0, allErrors.slice(0, 3).join(' / '))
  } finally {
    await browser.close()
  }

  const failed = results.filter((r) => !r.ok)
  fs.writeFileSync(path.join(OUT, 'results.json'), JSON.stringify(results, null, 2))
  console.log(`\n${results.length - failed.length} passed, ${failed.length} failed`)
  if (failed.length) process.exitCode = 1
}

main().catch((error) => {
  console.error(error)
  process.exit(2)
})
