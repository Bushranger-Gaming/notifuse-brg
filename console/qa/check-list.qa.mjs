// QA of Contacts > Import and validation > Check a list and Validation status against a REAL
// Notifuse server, never a mock.
//
//   QA_BASE=http://host:port QA_MAIL=http://host:8025 QA_OUT=/tmp/qa-out node qa/check-list.qa.mjs
//
// What it needs: a server of this branch's tree (the console is served by it at /console/) and its
// mailbox (Mailpit) for the sign-in code. It signs in as QA_ROOT (default qa+root@example.test),
// creates the workspace QA_WORKSPACE (default qademo, zone Australia/Brisbane) when the server has
// none, puts the workspace's email validation integration in each state the server can really be in
// without a mailbox validator (none, switched off, enabled but unreachable), and drives the console in
// Chromium at 1440, 1728 and 390 wide. Every screenshot is written to QA_OUT; a line
// "@@FILE <name> <base64>@@" is printed for each when QA_EMIT=1, so a run in a throwaway container can
// bring them back. Test data: only made-up addresses at example.test. Never a player.
//
// Real or seeded. No mailbox validator is connected, on purpose: a check that needs a probe stays
// waiting. So this script starts real checks through the page (they decide what the free rules decide,
// and then wait for the validator), and it puts FINISHED checks with real numbers into the throwaway
// database directly (job rows and counters, the daily totals, today's count), when it can reach
// Postgres with psql (PGHOST, PGPORT, PGUSER, PGPASSWORD in the environment). Everything the page
// shows about them is read from the real server's API all the same. Without psql those scenarios are
// skipped and the run says so. A validator that is ON and ANSWERING cannot be shown for real here; the
// component tests cover that state with typed fixtures.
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
const HEIGHT = 900
const ZONE = 'Australia/Brisbane'
if (!BASE || !MAIL) throw new Error('QA_BASE and QA_MAIL are required')
fs.mkdirSync(OUT, { recursive: true })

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
async function raw(method, pathname, body, base = BASE) {
  const response = await fetch(base + pathname, {
    method,
    headers: {
      'Content-Type': 'application/json',
      ...(token && base === BASE ? { Authorization: `Bearer ${token}` } : {})
    },
    body: body === undefined ? undefined : JSON.stringify(body)
  })
  const text = await response.text()
  let json = {}
  try {
    json = text ? JSON.parse(text) : {}
  } catch {
    json = { raw: text.slice(0, 200) }
  }
  return { status: response.status, json }
}
async function api(method, pathname, body) {
  const { status, json } = await raw(method, pathname, body)
  if (status >= 400) throw new Error(`${method} ${pathname}: HTTP ${status} ${JSON.stringify(json).slice(0, 300)}`)
  return json
}

async function signIn() {
  const seen = new Set(((await raw('GET', '/api/v1/messages', undefined, MAIL)).json.messages || []).map((m) => m.ID))
  const signin = await raw('POST', '/api/user.signin', { email: ROOT })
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
  const verified = await raw('POST', '/api/user.verify', { email: ROOT, code })
  if (!verified.json.token) throw new Error(`sign-in failed: ${verified.status}`)
  token = verified.json.token
}

/** The workspace the page runs in: created when the server has none yet. */
async function ensureWorkspace() {
  const found = await raw('GET', `/api/workspaces.get?id=${WS}`)
  if (found.status === 200) return
  await api('POST', '/api/workspaces.create', {
    id: WS,
    name: 'Kanga Pokies',
    settings: { timezone: ZONE, default_language: 'en', languages: ['en'], website_url: 'https://example.test' }
  })
}

/** The workspace's email validation integration, in a state the real server can be in without a validator. */
async function setValidator(mode) {
  const workspace = (await api('GET', `/api/workspaces.get?id=${WS}`)).workspace
  const existing = (workspace.integrations || []).find((i) => i.type === 'email_validation')
  if (mode === 'none') {
    if (existing) {
      await api('POST', '/api/workspaces.deleteIntegration', { workspace_id: WS, integration_id: existing.id })
    }
    return
  }
  const settings = {
    endpoint_url: 'https://validator.invalid',
    access_client_id: 'qa-client-id.access',
    access_client_secret: 'qa-placeholder-secret',
    enabled: mode === 'unreachable',
    pace_per_minute: 4,
    daily_cap: 2000,
    unknown_retry_minutes: 30
  }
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

const checks = async () => (await api('GET', `/api/emailValidation.jobs?workspace_id=${WS}&kind=check&limit=50`)).jobs || []
const jobOf = async (id) => (await api('GET', `/api/emailValidation.job?workspace_id=${WS}&job_id=${id}`)).job
const act = (name, id) => api('POST', `/api/emailValidation.${name}Job`, { workspace_id: WS, job_id: id })
const live = (n, prefix = 'live') => Array.from({ length: n }, (_, i) => `qa+${prefix}${String(i + 1).padStart(4, '0')}@example.test`)

// ---------------------------------------------------------------------------------------------
// Finished checks with real numbers, put straight into the throwaway database.
// ---------------------------------------------------------------------------------------------
const HAS_PSQL = Boolean(process.env.PGHOST) && (() => {
  try {
    execFileSync('psql', ['--version'], { stdio: 'ignore' })
    return true
  } catch {
    return false
  }
})()
const sq = (value) => (value === null || value === undefined ? 'NULL' : `'${String(value).replace(/'/g, "''")}'`)
function psql(db, sql) {
  return execFileSync(
    'psql',
    ['-h', process.env.PGHOST, '-p', process.env.PGPORT || '5432', '-U', process.env.PGUSER || 'postgres', '-d', db, '-v', 'ON_ERROR_STOP=1', '-q', '-At', '-f', '-'],
    { input: sql, env: process.env, encoding: 'utf8' }
  ).trim()
}

const SEED_A = '4f6a2a10-1111-4111-8111-000000000001'
const SEED_B = '4f6a2a10-1111-4111-8111-000000000002'
const SEED = {
  A: { id: SEED_A, name: 'judge-leads-dec.csv', total: 40, safe: 22, risky: 4, skipped: 3, rejected: 11 },
  B: { id: SEED_B, name: 'cold-list-check.csv', total: 250, safe: 200, risky: 20, skipped: 10, rejected: 20 }
}

/** The rows of a seeded check: what the free rules and the probe would have decided, in the server's own words. */
function seedRows(jobKey) {
  const rows = []
  const add = (row) => rows.push({ stage: 'probe', ...row })
  const prefix = jobKey === 'A' ? 'judge' : 'cold'
  let n = 0
  const mail = (kind) => `qa+${prefix}-${kind}${String(++n).padStart(4, '0')}@example.test`
  const spec = jobKey === 'A'
    ? { safe: 22, riskyCatch: 2, riskyFull: 2, skipped: 3, invalid: 3, syntax: 3, disposable: 2, role: 2, typo: 1 }
    : { safe: 200, riskyCatch: 12, riskyFull: 8, skipped: 10, invalid: 12, syntax: 8, disposable: 0, role: 0, typo: 0 }
  for (let i = 0; i < spec.safe; i++) add({ email: mail('ok'), state: 'passed', result: 'safe' })
  for (let i = 0; i < spec.riskyCatch; i++) add({ email: mail('catchall'), state: 'passed', result: 'risky', detail: 'catch_all' })
  for (let i = 0; i < spec.riskyFull; i++) add({ email: mail('full'), state: 'passed', result: 'risky', detail: 'full_inbox' })
  for (let i = 0; i < spec.skipped; i++) add({ email: mail('delivered'), state: 'passed', result: 'delivered', stage: 'rules' })
  for (let i = 0; i < spec.invalid; i++)
    add({ email: mail('gone'), state: 'rejected', code: 'invalid', reason: 'The mail server says this mailbox does not exist' })
  for (let i = 0; i < spec.syntax; i++)
    add({
      email: `not-an-address-${++n}`,
      state: 'rejected',
      code: 'syntax',
      stage: 'rules',
      reason: 'The email address is not valid: it needs one @, a name before it and a real domain after it'
    })
  for (let i = 0; i < spec.disposable; i++)
    add({ email: mail('burner'), state: 'rejected', code: 'disposable', stage: 'rules', reason: 'The domain mailinator.example.test is a disposable email service' })
  for (let i = 0; i < spec.role; i++)
    add({ email: `info${++n}@example.test`, state: 'rejected', code: 'role', reason: `info${n}@ is a shared role address, not a person` })
  for (let i = 0; i < spec.typo; i++) {
    const local = `qa+${prefix}-typo${String(++n).padStart(4, '0')}`
    add({
      email: `${local}@gmial.example.test`,
      state: 'rejected',
      code: 'typo_domain',
      stage: 'rules',
      reason: 'The domain gmial.example.test looks like a typo of gmail.example.test',
      suggestion: `${local}@gmail.example.test`
    })
  }
  return rows
}

function seedFinishedChecks() {
  const db = psql('postgres', `select datname from pg_database where datname like '%ws_${WS.replace(/-/g, '_')}' limit 1`)
  if (!db) throw new Error(`no database for workspace ${WS}`)
  const statements = ['BEGIN;']
  const rejectsOf = (rows) => {
    const counts = {}
    for (const r of rows) if (r.state === 'rejected') counts[r.code] = (counts[r.code] || 0) + 1
    return counts
  }
  for (const [key, job] of Object.entries(SEED)) {
    const rows = seedRows(key)
    const created = key === 'A' ? "now() - interval '3 hours'" : "now() - interval '1 day 2 hours'"
    statements.push(`DELETE FROM email_validation_jobs WHERE id = ${sq(job.id)};`)
    statements.push(
      `INSERT INTO email_validation_jobs (id, kind, name, content_hash, list_ids, state, created_by, created_at, updated_at, finished_at, total, n_passed_safe, n_passed_risky, n_skipped, n_rejected, rejects)
       VALUES (${sq(job.id)}, 'check', ${sq(job.name)}, ${sq(`seed-${key}`)}, '{}', 'finished', 'adrian@example.test', ${created}, ${created} + interval '7 minutes', ${created} + interval '7 minutes',
               ${rows.length}, ${job.safe}, ${job.risky}, ${job.skipped}, ${job.rejected}, ${sq(JSON.stringify(rejectsOf(rows)))}::jsonb);`
    )
    const values = rows.map(
      (r, i) =>
        `(${sq(job.id)}, ${i + 1}, ${sq(r.email)}, ${sq(r.state)}, ${sq(r.result)}, ${sq(r.code)}, ${sq(r.reason)}, ${sq(r.detail)}, ${sq(r.suggestion)}, ${sq(r.stage)}, 0, ${created} + interval '1 minute' + ${i} * interval '1 second')`
    )
    statements.push(
      `INSERT INTO email_validation_rows (job_id, row_number, email, state, result, reason_code, reason, detail, suggestion, stage, attempts, checked_at) VALUES\n${values.join(',\n')};`
    )
  }
  // The last 30 days of the workspace, over a week: 2,800 safe, 330 risky, 200 already delivered, 750 rejected.
  const days = [
    [0, 300, 30, 20],
    [1, 420, 50, 30],
    [2, 380, 40, 25],
    [3, 290, 35, 25],
    [4, 410, 45, 30],
    [5, 350, 40, 25],
    [6, 330, 45, 25],
    [7, 320, 45, 20]
  ]
  const rejectsOnDay = { 1: [['invalid', 301]], 2: [['syntax', 138], ['disposable', 112]], 3: [['no_mail_domain', 76], ['role', 47]], 4: [['typo_domain', 44]], 5: [['unknown', 32]] }
  for (const [ago, safe, risky, skipped] of days) {
    const day = `((now() AT TIME ZONE '${ZONE}')::date - ${ago})`
    for (const [outcome, n] of [['safe', safe], ['risky', risky], ['skipped', skipped]]) {
      statements.push(
        `INSERT INTO email_validation_daily (day, kind, outcome, code, n) VALUES (${day}, 'upload', '${outcome}', '', ${n}) ON CONFLICT (day, kind, outcome, code) DO UPDATE SET n = email_validation_daily.n + EXCLUDED.n;`
      )
    }
    for (const [code, n] of rejectsOnDay[ago] || []) {
      statements.push(
        `INSERT INTO email_validation_daily (day, kind, outcome, code, n) VALUES (${day}, 'upload', 'rejected', ${sq(code)}, ${n}) ON CONFLICT (day, kind, outcome, code) DO UPDATE SET n = email_validation_daily.n + EXCLUDED.n;`
      )
    }
  }
  // Today's count of checks started, so the page has something to measure against the capacity.
  statements.push(`UPDATE email_validation_state SET day = (now() AT TIME ZONE '${ZONE}')::date, probes_today = 384 WHERE id = 1;`)
  statements.push('COMMIT;')
  psql(db, statements.join('\n'))
  return db
}

// ---------------------------------------------------------------------------------------------
// The console, in a browser.
// ---------------------------------------------------------------------------------------------
/**
 * On a narrow screen (a phone) the page must not scroll sideways: the document is no wider than the window, and no
 * element of the content reaches past the window unless a box that scrolls on its own (a table, a group of options)
 * holds it and stays inside the window itself. Said for every screenshot of a narrow width, so a filter or a table that
 * widens the page is caught where it happens. Elements that are not part of the content (fixed layers, the hidden
 * text for screen readers) are left out.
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
        if (style.position === 'fixed' || style.visibility === 'hidden' || style.display === 'none') return true
        if (p.className && typeof p.className === 'string' && /\bsr-only\b/.test(p.className)) return true
      }
      return false
    }
    const out = []
    for (const el of document.body.querySelectorAll('*')) {
      const r = el.getBoundingClientRect()
      if (r.width === 0 || r.height === 0 || r.right <= view + 1) continue
      if (loose(el) || held(el)) continue
      out.push(`${el.tagName.toLowerCase()}${el.getAttribute('data-testid') ? `[${el.getAttribute('data-testid')}]` : ''} right=${Math.round(r.right)}`)
      if (out.length >= 4) break
    }
    return { view, doc, out }
  })
  check(`[${width}] ${name}: the page does not scroll sideways`, found.doc <= found.view && found.out.length === 0, JSON.stringify(found))
}

async function shot(page, name, width, options = {}) {
  await sleep(options.settle ?? 500)
  if (width <= 480) await noSidewaysScroll(page, name, width)
  const file = `${name}-${width}.png`
  const full = path.join(OUT, file)
  await page.screenshot({ path: full, fullPage: true })
  if (EMIT) console.log(`@@FILE ${file} ${fs.readFileSync(full).toString('base64')}@@`)
  return full
}

const areaUrl = (sub = '') => `${BASE}/console/workspace/${WS}/contacts/import${sub}`
const checkUrl = (jobId) => `${areaUrl('/check')}${jobId ? `?job=${jobId}` : ''}`

async function open(page, url, ready) {
  await page.goto(url, { waitUntil: 'domcontentloaded' })
  await page.waitForSelector(ready, { timeout: 30000 })
}

async function newPage(browser, width) {
  // The browser is in another zone than the workspace (Brisbane) on purpose: a time that follows the
  // browser would show.
  const context = await browser.newContext({
    viewport: { width, height: HEIGHT },
    timezoneId: 'Europe/Malta',
    locale: 'en-US',
    acceptDownloads: true
  })
  await context.addInitScript((t) => localStorage.setItem('auth_token', t), token)
  const page = await context.newPage()
  const seen = { requests: [], errors: [], consoleLines: [] }
  page.on('request', (r) => seen.requests.push({ url: r.url(), method: r.method(), at: Date.now() }))
  page.on('pageerror', (e) => seen.errors.push(String(e).slice(0, 200)))
  page.on('console', (m) => seen.consoleLines.push(`${m.type()}: ${m.text()}`.slice(0, 300)))
  return { context, page, seen }
}

const brisbaneClock = (iso) =>
  new Intl.DateTimeFormat('en-US', { timeZone: ZONE, hour: '2-digit', minute: '2-digit', hour12: false }).format(new Date(iso)).replace(/^24:/, '00:')

/** The visible text of one block of the page, with the whitespace folded. */
const textOf = async (page, testId) => (await page.getByTestId(testId).innerText()).replace(/\s+/g, ' ').trim()

const PASTED = [...live(7), 'not-an-address-1', 'not-an-address-2', 'qa+live0001@example.test']

async function main() {
  await signIn()
  check('signed in through the real server and its mailbox', Boolean(token))
  await ensureWorkspace()
  check('the workspace exists on the server', (await raw('GET', `/api/workspaces.get?id=${WS}`)).status === 200)
  await setValidator('none')

  const browser = await chromium.launch()
  const allErrors = []
  const allAddressLeaks = []
  try {
    // ===========================================================================================
    // Phase 1: nothing set up and nothing checked yet.
    // ===========================================================================================
    for (const width of WIDTHS) {
      const { context, page, seen } = await newPage(browser, width)
      await open(page, checkUrl(), '[data-testid=check-list-tab]')
      await page.waitForSelector('[data-testid=new-check]')
      await page.waitForSelector('[data-testid=checks-empty]', { timeout: 20000 })
      await page.waitForFunction(() => document.querySelector('[data-testid=validator-chip]')?.textContent?.includes('Validator'))
      await shot(page, '01-check-empty', width)
      check(`[${width}] Check a list is the active tab, with the chip and the Import contacts button in the shared header`, (await page.getByTestId('tab-check').getAttribute('aria-current')) === 'page' && (await page.getByTestId('validator-chip').count()) === 1 && (await page.getByTestId('import-contacts-button').count()) === 1)
      check(`[${width}] the page says nothing is added to any contact list`, (await textOf(page, 'new-check')).includes('Nothing is added to any contact list'))
      check(`[${width}] Start is disabled and says what to do`, (await page.getByTestId('start-check').isDisabled()) && (await textOf(page, 'start-check-hint')).includes('Paste addresses or choose a file'))
      check(`[${width}] the validator that is not set up is said, and the check is not blocked by a mock`, (await textOf(page, 'check-validator')).includes('Not set up') && (await page.getByTestId('notice-check-validator').count()) === 1)
      check(`[${width}] the empty list of earlier checks says so`, (await textOf(page, 'checks-empty')).includes('No checks yet'))
      const label = await page.getByRole('textbox', { name: 'Addresses' }).count()
      check(`[${width}] the paste box has a label`, label === 1)

      await page.getByTestId('tab-status').click()
      await page.waitForSelector('[data-testid=validation-status-tab]')
      await page.waitForSelector('[data-testid=status-validator]', { timeout: 20000 })
      await page.waitForSelector('[data-testid=totals-empty], [data-testid=status-totals]')
      await shot(page, '02-status-not-set-up', width, { settle: 800 })
      const status = await api('GET', `/api/emailValidation.status?workspace_id=${WS}`)
      check(`[${width}] the status page says the validator is not set up, as the server's own status does`, (await textOf(page, 'validator-state')).includes('Not set up') && status.configured === false, JSON.stringify({ configured: status.configured, on: status.on }))
      check(`[${width}] with nothing checked the last 30 days say so`, (await page.getByTestId('totals-empty').count()) === 1 || (await textOf(page, 'status-totals')).includes('Nothing was checked'))
      check(`[${width}] today's capacity has nothing to measure against while there is no validator`, (await page.getByTestId('today-no-capacity').count()) === 1)
      await context.close()
      allErrors.push(...seen.errors)
    }

    // ===========================================================================================
    // Phase 2: a real check, started through the page, against a validator that cannot be reached.
    // ===========================================================================================
    await setValidator('unreachable')
    const integration = ((await api('GET', `/api/workspaces.get?id=${WS}`)).workspace.integrations || []).find((i) => i.type === 'email_validation')
    const test = await raw('POST', '/api/emailValidation.testConnection', { workspace_id: WS, integration_id: integration?.id })
    check('the real connection test answers, and says the validator cannot be reached', test.status === 200 && test.json.reachable === false, JSON.stringify({ code: test.json.error_code, error: test.json.error }))

    for (const width of WIDTHS) {
      const { context, page, seen } = await newPage(browser, width)
      await open(page, checkUrl(), '[data-testid=new-check]')
      await page.waitForFunction(() => document.querySelector('[data-testid=validator-chip]')?.textContent?.includes('not answering'), null, { timeout: 30000 })

      // --- paste, the dry run is the server's own answer ------------------------------------------
      await page.getByRole('textbox', { name: 'Addresses' }).fill(PASTED.join('\n'))
      await page.waitForSelector('[data-testid=check-new-count]', { timeout: 20000 })
      const dry = await api('POST', '/api/emailValidation.check', { workspace_id: WS, csv: PASTED.join('\n'), dry_run: true })
      const split = await textOf(page, 'check-split')
      check(`[${width}] the dry run on the page is the server's answer: ${dry.new_rows} to check, ${dry.duplicates_in_file} repeated`, split.includes(`${dry.new_rows} addresses go into this check`) && split.includes(`${dry.duplicates_in_file} address is repeated`), split.slice(0, 160))
      check(`[${width}] the page says before Start that Yahoo and Microsoft start with their checks off and that people at a provider with its checks off end as Not checked`, (await textOf(page, 'check-not-checked-note')).includes('Yahoo and Microsoft start with their checks off') && (await textOf(page, 'check-not-checked-note')).includes('end as "Not checked", neither passed nor rejected'))
      check(`[${width}] the button says how many addresses are in the check, without saying all of them will be checked`, (await textOf(page, 'start-check')).includes(`Start check (${dry.new_rows} addresses)`), await textOf(page, 'start-check'))
      check(`[${width}] the dry run staged nothing`, !(await checks()).some((j) => j.counts.total === dry.new_rows && j.state === 'running'))
      const panelText = await page.getByTestId('check-validator').innerText()
      const panelDetails = (await page.getByTestId('check-validator-details').count()) === 1 ? await page.getByTestId('check-validator-details').locator('code').textContent() : ''
      check(`[${width}] the unreachable validator is said in a plain sentence, and the server's words are behind Details only`, panelText.includes("The validator's address can't be reached") && !/dial tcp|no such host/.test(panelText) && /dial tcp|no such host/.test(panelDetails || ''), panelText.replace(/\s+/g, ' ').slice(0, 140))
      check(`[${width}] the unreachable validator is said, and does not block the check`, (await textOf(page, 'notice-check-validator')).includes('The free rules still decide') && (await page.getByTestId('start-check').isEnabled()))
      await shot(page, '03-check-pasted-dry-run', width, { settle: 800 })

      // --- a CSV with a header -------------------------------------------------------------------
      await page.getByText('Upload CSV').click()
      const csvText = ['email,first_name', ...live(5, 'file').map((e, i) => `${e},Ava${i}`)].join('\n')
      await page.setInputFiles('input[type=file]', { name: 'judge-leads-dec-new.csv', mimeType: 'text/csv', buffer: Buffer.from(csvText) })
      await page.waitForSelector('[data-testid=check-file-chosen]')
      await page.waitForFunction(() => document.querySelector('[data-testid=check-new-count]')?.textContent?.includes('5 addresses'), null, { timeout: 20000 })
      check(`[${width}] a CSV with a header and other columns is read from its first column`, (await textOf(page, 'check-split')).includes('5 addresses go into this check'))
      await shot(page, '04-check-file-dry-run', width, { settle: 800 })
      // The problems a file can have, said in the page.
      await page.getByRole('button', { name: 'Replace file' }).waitFor()
      await page.setInputFiles('input[type=file]', { name: 'cold.xlsx', mimeType: 'application/vnd.ms-excel', buffer: Buffer.from('PK') })
      await page.waitForSelector('[data-testid=check-problem-excel]')
      check(`[${width}] an Excel file says what to do, and Start is disabled`, (await page.getByTestId('start-check').isDisabled()) && (await textOf(page, 'check-problem-excel')).includes('Save it as CSV'))
      await shot(page, '05-check-file-excel', width)
      await page.setInputFiles('input[type=file]', { name: 'empty.csv', mimeType: 'text/csv', buffer: Buffer.from('\n') })
      await page.waitForSelector('[data-testid=check-problem-empty]')

      await page.getByText('Paste addresses').click()
      await context.close()
      allErrors.push(...seen.errors)
    }

    // --- start a real check through the page at every width, with the keyboard at the first, and follow it
    for (const width of WIDTHS) {
      const first = width === WIDTHS[0]
      const { context, page, seen } = await newPage(browser, width)
      await open(page, checkUrl(), '[data-testid=new-check]')
      await page.getByRole('textbox', { name: 'Addresses' }).fill(PASTED.join('\n'))
      await page.waitForFunction(() => document.querySelector('[data-testid=check-new-count]')?.textContent?.includes('9 addresses'), null, { timeout: 20000 })
      await page.getByLabel('Name (optional)').fill(`qa-live-check-${width}.csv`)
      if (first) {
        await page.getByTestId('start-check').focus()
        check(`[${width}] Start can be reached with the keyboard`, (await page.evaluate(() => document.activeElement?.getAttribute('data-testid'))) === 'start-check')
        await page.keyboard.press('Enter')
      } else {
        // Two clicks in the same moment: one check must start.
        await page.getByTestId('start-check').dblclick()
      }
      await page.waitForSelector('[data-testid=check-view]', { timeout: 30000 })
      check(`[${width}] the address after Start holds a job id and no address of a person`, /\/contacts\/import\/check\?job=[0-9a-f-]{36}$/.test(page.url()) && !/@|example\.test/.test(decodeURIComponent(page.url())), page.url().replace(BASE, ''))
      await page.waitForFunction(() => document.activeElement?.getAttribute('data-testid') === 'check-name-heading', null, { timeout: 5000 }).catch(() => undefined)
      check(`[${width}] focus lands on the name of the check`, (await page.evaluate(() => document.activeElement?.getAttribute('data-testid'))) === 'check-name-heading')
      const jobId = new URL(page.url()).searchParams.get('job')
      if (!first) {
        await sleep(1500)
        const same = (await checks()).filter((j) => j.name === `qa-live-check-${width}.csv`)
        check(`[${width}] a double click on Start started one check, not two`, same.length === 1, `${same.length} checks named qa-live-check-${width}.csv`)
      }
      // The free rules decide what they can; the rest waits for a validator that is not there. The real worker
      // takes its time over the rules stage (it ticks every so often), so wait for it and say how long it took.
      await page.waitForFunction(() => /Waiting: validator not answering/.test(document.querySelector('[data-testid=check-state]')?.textContent || ''), null, { timeout: 60000 })
      const startedAt = Date.now()
      let polled = await jobOf(jobId)
      for (let i = 0; i < 90 && polled.counts.rejected < 2; i++) {
        await sleep(2000)
        polled = await jobOf(jobId)
      }
      console.log(`the free rules of the real server decided the 2 rejects ${Math.round((Date.now() - startedAt) / 1000)} s after the page showed the check waiting`)
      check(`[${width}] the real server decided the free rules: 2 rejected, the rest waiting`, polled.counts.rejected === 2 && polled.counts.total === 9 && polled.counts.staged === 7, JSON.stringify(polled.counts))
      check(`[${width}] the page says why it waits, from the server's waiting reason`, polled.waiting_reason === 'validator_unreachable' && (await textOf(page, 'notice-validator-unreachable')).includes('Waiting: the validator is not answering'))
      check(`[${width}] a validator that is not answering has no finish to estimate`, (await page.getByTestId('check-estimate').count()) === 0 && (await page.getByTestId('check-next').count()) === 0)
      await page.waitForFunction(() => /\b2\b/.test(document.querySelector('[data-testid=figure-rejected]')?.innerText || ''), null, { timeout: 20000 })
      await shot(page, '06-check-started-waiting', width, { settle: 800 })
      const counts = await textOf(page, 'check-counts')
      check(`[${width}] the counts are the server's: 9 addresses, 2 rejected, 7 still to check`, (await textOf(page, 'figure-total')).includes('9') && (await textOf(page, 'figure-rejected')).includes('2') && (await textOf(page, 'figure-waiting')).includes('7'), counts.slice(0, 160))
      check(`[${width}] while it runs the addresses are not read until asked`, (await page.getByTestId('results-on-request').count()) === 1 && seen.requests.filter((r) => r.url.includes('/emailValidation.jobRows')).length === 0)

      // Polling: one small call about every 5 s while it runs; none when the tab is hidden (timed at the first width).
      const jobReads = () => seen.requests.filter((r) => r.url.includes('/api/emailValidation.job?')).length
      if (first) {
        const before = jobReads()
        const before12 = Date.now()
        await sleep(12500)
        const during = jobReads() - before
        check(`[${width}] a running check is read again every ~5 s, in one request`, during >= 2 && during <= 4, `${during} reads in 12.5 s`)
        check(`[${width}] nothing else is polled in that time: no history, no rows, no feed`, seen.requests.filter((r) => /emailValidation\.(jobs|jobRows|feed)\?/.test(r.url) && r.at > before12).length === 0)
        await page.evaluate(() => {
          Object.defineProperty(document, 'hidden', { configurable: true, get: () => true })
          document.dispatchEvent(new Event('visibilitychange'))
        })
        await sleep(1000)
        const hiddenFrom = jobReads()
        await sleep(11000)
        check(`[${width}] a hidden tab is not read`, jobReads() === hiddenFrom, `${jobReads() - hiddenFrom} reads while hidden`)
        await page.evaluate(() => {
          Object.defineProperty(document, 'hidden', { configurable: true, get: () => false })
          document.dispatchEvent(new Event('visibilitychange'))
        })
      }

      // The results so far, asked for.
      await page.getByTestId('show-results').click()
      await page.waitForSelector('[data-testid=rows-table], [data-testid=rows-cards]', { timeout: 20000 })
      const rowsText = await page.locator('[data-testid=rows-table], [data-testid=rows-cards]').innerText()
      check(`[${width}] the results so far show the 2 rejects in the console's plain words for the server's reason code and the 7 waiting`, /not a valid email address/i.test(rowsText) && (rowsText.match(/Waiting/g) || []).length >= 7, rowsText.replace(/\s+/g, ' ').slice(0, 200))
      await shot(page, '07-check-results-so-far', width, { settle: 800 })

      // Cancel asks first and says what stays.
      await page.getByTestId('cancel-check').click()
      await page.waitForSelector('.ant-popconfirm')
      check(`[${width}] Cancel asks first and says what stays`, (await page.locator('.ant-popconfirm').innerText()).includes('The results so far and the report stay'))
      await shot(page, '08-check-cancel-confirm', width)
      await page.locator('.ant-popconfirm').getByRole('button', { name: 'Cancel check' }).click()
      await page.waitForFunction(() => /Cancelled/.test(document.querySelector('[data-testid=check-state]')?.textContent || ''), null, { timeout: 30000 })
      const cancelled = await jobOf(jobId)
      check(`[${width}] the real server cancelled it: the undecided 7 are never checked, the 2 rejects stay`, cancelled.state === 'cancelled' && cancelled.counts.cancelled === 7 && cancelled.counts.rejected === 2, JSON.stringify(cancelled.counts))
      await shot(page, '09-check-cancelled', width, { settle: 800 })
      if (first) {
        const afterCancel = jobReads()
        await sleep(11000)
        check(`[${width}] a cancelled check is not read on a timer`, jobReads() === afterCancel, `${jobReads() - afterCancel} reads`)
      }
      check(`[${width}] the cancelled check offers its report and no Pause or Cancel`, (await page.getByTestId('check-report').count()) === 1 && (await page.getByTestId('cancel-check').count()) === 0)
      await context.close()
      allErrors.push(...seen.errors)
      allAddressLeaks.push(...seen.requests.filter((r) => /@|example\.test/.test(decodeURIComponent(r.url))).map((r) => r.method + ' ' + r.url.replace(BASE, '')))
    }

    // --- pause and resume, from the page ------------------------------------------------------------
    for (const width of WIDTHS) {
      const first = width === WIDTHS[0]
      const started = await api('POST', '/api/emailValidation.check', { workspace_id: WS, name: `qa-pause-check-${width}.csv`, csv: live(6, 'pause').join('\n') })
      await act('pause', started.job_id)
      const { context, page, seen } = await newPage(browser, width)
      await open(page, checkUrl(started.job_id), '[data-testid=check-view]')
      await page.waitForFunction(() => /Paused/.test(document.querySelector('[data-testid=check-state]')?.textContent || ''), null, { timeout: 20000 })
      check(`[${width}] a paused check says it is paused and offers Resume`, (await textOf(page, 'check-waiting')).includes('This check is paused'))
      await shot(page, '10-check-paused', width, { settle: 800 })
      if (first) {
        const reads = seen.requests.filter((r) => r.url.includes('/api/emailValidation.job?')).length
        await sleep(7000)
        check(`[${width}] a paused check is not read on a timer`, seen.requests.filter((r) => r.url.includes('/api/emailValidation.job?')).length === reads)
      }
      await page.getByTestId('check-waiting').getByRole('button', { name: 'Resume' }).click()
      await page.waitForFunction(() => !/Paused/.test(document.querySelector('[data-testid=check-state]')?.textContent || ''), null, { timeout: 20000 })
      check(`[${width}] Resume resumes it on the real server`, (await jobOf(started.job_id)).state === 'running')
      await act('cancel', started.job_id)
      await context.close()
      allErrors.push(...seen.errors)
    }

    // --- a check that waits because the validator is off ---------------------------------------------
    await setValidator('off')
    for (const width of WIDTHS) {
      const started = await api('POST', '/api/emailValidation.check', { workspace_id: WS, name: `qa-off-check-${width}.csv`, csv: live(4, 'off').join('\n') })
      await sleep(4000)
      const { context, page, seen } = await newPage(browser, width)
      await open(page, checkUrl(started.job_id), '[data-testid=check-view]')
      await page.waitForSelector('[data-testid=notice-validator-off]', { timeout: 30000 })
      const polled = await jobOf(started.job_id)
      check(`[${width}] with the validator off the check waits and the page says so`, polled.waiting_reason === 'validator_off' && (await textOf(page, 'notice-validator-off')).includes('Waiting: the validator is switched off') && !(await textOf(page, 'notice-validator-off')).includes('free rules'), String(polled.waiting_reason))
      check(`[${width}] a validator that is off has no next check to name`, (await page.getByTestId('check-next').count()) === 0)
      await shot(page, '11-check-waiting-validator-off', width, { settle: 800 })
      await act('cancel', started.job_id)
      await context.close()
      allErrors.push(...seen.errors)
    }
    await setValidator('unreachable')

    // ===========================================================================================
    // Phase 3: finished checks with real numbers (seeded in the database), read through the real API.
    // ===========================================================================================
    let seeded = false
    if (HAS_PSQL) {
      try {
        const db = seedFinishedChecks()
        seeded = true
        console.log(`seeded two finished checks, the daily totals and today's count in ${db}`)
      } catch (failure) {
        console.log(`SEED FAILED: ${String(failure.message).slice(0, 400)}`)
      }
    } else {
      console.log('SKIPPED: no psql, so no finished checks with real numbers were seeded')
    }
    check('finished checks with real numbers were seeded into the throwaway database', seeded || !HAS_PSQL, HAS_PSQL ? 'seeded' : 'no psql in this run')

    // An import's job is not a check: the page must not call it one.
    const lists = (await api('GET', `/api/lists.list?workspace_id=${WS}`)).lists || []
    if (!lists.some((l) => l.id === 'qacold')) await api('POST', '/api/lists.create', { workspace_id: WS, id: 'qacold', name: 'Kanga cold – Dec', is_double_optin: false, is_public: false })
    const upload = (await api('POST', '/api/contacts.import', { workspace_id: WS, email_check: 'verified', verified_name: 'qa-upload.csv', subscribe_to_lists: ['qacold'], import_all_anyway: true, contacts: live(3, 'upl').map((email) => ({ email })) })).verified
    {
      const { context, page } = await newPage(browser, WIDTHS[0])
      await open(page, checkUrl(upload.job_id), '[data-testid=check-wrong-kind], [data-testid=check-view]')
      check(`[${WIDTHS[0]}] the job of an import is not shown as a check`, (await page.getByTestId('check-wrong-kind').count()) === 1 && (await textOf(page, 'check-wrong-kind')).includes('This is an import, not a check'), await textOf(page, 'check-list-tab'))
      const importHref = await page.getByTestId('open-that-import').getAttribute('href').catch(() => '')
      check(`[${WIDTHS[0]}] the import's link goes to the import's own page`, (importHref || '').endsWith(`/contacts/import/jobs/${upload.job_id}`), String(importHref))
      await shot(page, '19-check-wrong-kind', WIDTHS[0])
      await context.close()
      await act('cancel', upload.job_id)
    }

    // A check the free rules finish by themselves, on the real server: one refused address, two on the suppression list
    // (one bounced, one complained) and two providers the validator does not judge (Yahoo and Microsoft are off by default).
    if (HAS_PSQL) {
      const db = psql('postgres', `select datname from pg_database where datname like '%ws_${WS.replace(/-/g, '_')}' limit 1`)
      psql(db, `INSERT INTO email_suppressions (email, cause, source) VALUES ('qa+bounced0001@example.test','bounced','qa'),('qa+complained0001@example.test','complained','qa') ON CONFLICT DO NOTHING`)
      const list = ['not-an-address-77', 'qa+bounced0001@example.test', 'qa+complained0001@example.test', 'qa+yahoo0001@yahoo.com', 'qa+outlook0001@outlook.com']
      // The dry run of a check counts the suppressed people, and the page says so before Start.
      const dry = await api('POST', '/api/emailValidation.check', { workspace_id: WS, emails: list, dry_run: true })
      check('the real server counts the two suppressed people in the dry run of a check', dry.dry_run === true && dry.suppressed === 2, JSON.stringify(dry))
      {
        const { context, page } = await newPage(browser, WIDTHS[0])
        await open(page, checkUrl(), '[data-testid=new-check]')
        await page.getByRole('textbox', { name: 'Addresses' }).fill(list.join('\n'))
        await page.waitForSelector('[data-testid=check-suppressed]', { timeout: 20000 })
        const split = await textOf(page, 'check-split')
        check(`[${WIDTHS[0]}] the page says before Start that two people are suppressed and left alone, and the check can start`, split.includes('2 people are suppressed and are refused before any check.') && (await page.getByTestId('start-check').isEnabled()), split.slice(0, 200))
        await shot(page, '22-check-dry-run-suppressed', WIDTHS[0], { settle: 500 })
        await context.close()
      }
      const started = await api('POST', '/api/emailValidation.check', { workspace_id: WS, name: 'qa-left-alone.csv', emails: list })
      let left = await jobOf(started.job_id)
      for (let i = 0; i < 40 && left.state !== 'finished'; i++) {
        await sleep(1000)
        left = await jobOf(started.job_id)
      }
      const c = left.counts
      check('the real server finishes a check of a refused, two suppressed and two unjudged addresses by the free rules alone', left.state === 'finished' && c.total === 5 && c.rejected === 1 && c.suppressed === 2 && c.not_checked === 2 && c.checked === 3 && (c.passed ?? 0) === 0, JSON.stringify(c))
      check('the real server keeps the sum: total = inserted + rejected + already_in_crm + suppressed + cancelled + staged + unknown_retrying + approved', c.total === (c.inserted ?? 0) + c.rejected + (c.already_in_crm ?? 0) + (c.suppressed ?? 0) + (c.cancelled ?? 0) + c.staged + c.unknown_retrying + (c.approved ?? 0), JSON.stringify(c))
      const apiRows = (await api('GET', `/api/emailValidation.jobRows?workspace_id=${WS}&job_id=${started.job_id}&limit=50`)).rows
      check('the real server sends the suppressed rows as skipped with the outcome word suppressed and no time, and the unjudged ones, in a check, as not checked', apiRows.filter((r) => r.state === 'skipped' && r.outcome === 'suppressed' && r.reason_code === 'suppressed' && !r.checked_at).length === 2 && apiRows.filter((r) => r.state === 'passed' && r.result === 'not_checked' && r.outcome === 'not checked').length === 2, apiRows.map((r) => `${r.state}/${r.outcome}`).join(' '))
      for (const width of WIDTHS) {
        const { context, page } = await newPage(browser, width)
        await open(page, checkUrl(started.job_id), '[data-testid=check-view]')
        await page.waitForSelector(width >= 768 ? '[data-testid=rows-table]' : '[data-testid=rows-cards]', { timeout: 20000 })
        await shot(page, '21-check-left-alone', width, { settle: 800 })
        const counts = await textOf(page, 'check-counts')
        check(`[${width}] a finished check with people left alone counts all of them as done: 5 of 5, the bar full, and never says checked of the people who were not`, counts.includes('5 of 5 done') && counts.includes('100%') && !/ of 5 checked/.test(counts), counts.slice(0, 120))
        check(`[${width}] the figures are the server's: 1 rejected, 2 suppressed, 2 not checked, none passed`, (await textOf(page, 'figure-rejected')).includes('1') && (await textOf(page, 'figure-suppressed')).includes('2') && (await textOf(page, 'figure-not-checked')).includes('2') && (await textOf(page, 'figure-passed')).includes('0'))
        const texts = await page.locator('[data-testid=check-result-row], [data-testid=check-row-card]').allInnerTexts()
        const flat = texts.map((t) => t.replace(/\s+/g, ' '))
        check(`[${width}] a suppressed address reads Left alone, in the console's words, and an unjudged one Not checked`, flat.filter((t) => /Left alone/.test(t) && /Not to be mailed/.test(t)).length === 2 && flat.filter((t) => /Not checked/.test(t)).length === 2, flat.join(' | ').slice(0, 300))
        await page.locator('.ant-segmented-item-label', { hasText: 'Left alone' }).click()
        await page.waitForFunction(() => document.querySelectorAll('[data-testid=check-result-row], [data-testid=check-row-card]').length === 2, null, { timeout: 15000 })
        check(`[${width}] the Left alone group asks the server for the skipped rows: 2 of them`, (await page.locator('[data-testid=check-result-row], [data-testid=check-row-card]').allInnerTexts()).every((t) => /Left alone/.test(t)))
        await context.close()
      }
      // The smallest phone: the results and their filter fit the card, and the last option is still reached by scrolling the group.
      {
        const { context, page } = await newPage(browser, 360)
        await open(page, checkUrl(started.job_id), '[data-testid=check-view]')
        await page.waitForSelector('[data-testid=rows-cards]', { timeout: 20000 })
        await shot(page, '21-check-left-alone', 360, { settle: 800 })
        const box = await page.getByTestId('results-filter-box').evaluate((el) => ({ scrolls: el.scrollWidth > el.clientWidth, inside: el.getBoundingClientRect().right <= document.documentElement.clientWidth + 1 }))
        check('[360] the filter is wider than the card and scrolls in its own box, which stays inside the page', box.scrolls && box.inside, JSON.stringify(box))
        await page.locator('.ant-segmented-item-label', { hasText: 'Left alone' }).click()
        await page.waitForFunction(() => document.querySelectorAll('[data-testid=check-row-card]').length === 2, null, { timeout: 15000 })
        check('[360] the last option is reached and works: the Left alone group shows its 2', (await page.locator('[data-testid=check-row-card]').count()) === 2)
        await context.close()
      }
    }

    if (seeded) {
      const apiA = await jobOf(SEED_A)
      check('the real server serves the seeded check with its counters', apiA.kind === 'check' && apiA.state === 'finished' && apiA.counts.total === 40 && apiA.counts.passed_safe === 22 && apiA.counts.rejected === 11, JSON.stringify(apiA.counts))

      // A check opened on the page of an import says so, and its link leads to the check view.
      {
        const { context, page } = await newPage(browser, WIDTHS[0])
        await open(page, areaUrl(`/jobs/${SEED_A}`), '[data-testid=job-page], [data-testid^=job-problem]')
        const href = await page.getByTestId('open-that-check').getAttribute('href').catch(() => '')
        check(`[${WIDTHS[0]}] a check opened on the page of an import says it is a check and links to the check view`, (await page.getByTestId('notice-is-a-check').count()) === 1 && (href || '').endsWith(`/contacts/import/check?job=${SEED_A}`), String(href))
        await shot(page, '20-import-page-of-a-check', WIDTHS[0], { settle: 800 })
        await page.getByTestId('open-that-check').click()
        await page.waitForSelector('[data-testid=check-view]', { timeout: 20000 })
        check(`[${WIDTHS[0]}] the link opens the check on its own page`, new URL(page.url()).searchParams.get('job') === SEED_A, page.url().replace(/^https?:\/\/[^/]+/, ''))
        await context.close()
      }

      for (const width of WIDTHS) {
        const { context, page, seen } = await newPage(browser, width)

        // --- the check tab with earlier checks -------------------------------------------------------
        await open(page, checkUrl(), '[data-testid=new-check]')
        await page.waitForSelector(width >= 768 ? '[data-testid=checks-table]' : '[data-testid=checks-cards]', { timeout: 20000 })
        await shot(page, '12-check-earlier-checks', width, { settle: 800 })
        const list = await checks()
        const listText = await textOf(page, 'earlier-checks')
        check(`[${width}] every check of the server is in the list, and no address is`, list.every((j) => listText.includes(j.name)) && !listText.includes('@'), `${list.length} checks`)
        check(`[${width}] a start time is on the workspace clock (Brisbane), not the browser's (Malta)`, listText.includes(brisbaneClock(list.find((j) => j.id === SEED_A).created_at)))
        const summary = await textOf(page, 'checks-summary')
        check(`[${width}] the summary counts the checks`, summary.includes(`${list.length} checks`), summary)

        // --- the results of a finished check ------------------------------------------------------------
        await page.getByTestId(`open-check-${SEED_A}`).click()
        await page.waitForSelector('[data-testid=check-view]')
        await page.waitForSelector(width >= 768 ? '[data-testid=rows-table]' : '[data-testid=rows-cards]', { timeout: 20000 })
        check(`[${width}] opening a check puts only its job id in the address`, new URL(page.url()).searchParams.get('job') === SEED_A && !/@/.test(page.url()))
        await shot(page, '13-check-results-finished', width, { settle: 800 })
        const counts = await textOf(page, 'check-counts')
        check(`[${width}] the finished check's figures are the server's: 40 checked, 26 passed (22 safe, 4 risky), 3 already delivered, 11 rejected`, counts.includes('40 of 40 done') && (await textOf(page, 'figure-passed')).includes('26') && (await textOf(page, 'figure-passed')).includes('22 safe · 4 risky') && (await textOf(page, 'figure-delivered')).includes('3') && (await textOf(page, 'figure-rejected')).includes('11'), counts.slice(0, 200))
        check(`[${width}] no Not checked figure when nobody was not checked`, (await page.getByTestId('figure-not-checked').count()) === 0)
        const rejects = await page.locator('[data-testid=check-rejects] li').allInnerTexts()
        check(`[${width}] the rejects by reason are in words with their count`, rejects.length === 5 && /mailbox does not exist/i.test(rejects[0]) && rejects.some((r) => r.includes('The domain looks like a typo') && r.includes('fixable')), rejects.map((r) => r.replace(/\s+/g, ' ')).join(' | '))
        const outside = ['check-counts', 'check-rejects', 'check-meta'].map((id) => id)
        let leak = false
        for (const id of outside) if ((await textOf(page, id)).includes('@')) leak = true
        check(`[${width}] no address outside the results table`, !leak)
        const meta = await textOf(page, 'check-meta')
        check(`[${width}] the start and finish are on the workspace clock`, meta.includes(brisbaneClock(apiA.created_at)) && meta.includes('by adrian'), meta)
        const firstApiRow = (await api('GET', `/api/emailValidation.jobRows?workspace_id=${WS}&job_id=${SEED_A}&limit=1`)).rows[0]
        const zoneDay = (iso) => new Intl.DateTimeFormat('en-CA', { timeZone: ZONE }).format(new Date(iso))
        const zoneClock = new Intl.DateTimeFormat('en-GB', { timeZone: ZONE, hour: '2-digit', minute: '2-digit', second: '2-digit', hour12: false }).format(new Date(firstApiRow.checked_at))
        const firstRowText = await page.locator('[data-testid=check-result-row], [data-testid=check-row-card]').first().innerText()
        check(`[${width}] the time of a row is on the workspace clock, not the browser's`, firstRowText.includes(zoneDay(firstApiRow.checked_at) === zoneDay(new Date().toISOString()) ? zoneClock : zoneClock.slice(0, 5)), `${firstApiRow.checked_at} -> ${zoneClock}; row: ${firstRowText.replace(/\s+/g, ' ').slice(0, 80)}`)
        if (width >= 768) {
          const tableText = await page.getByTestId('rows-table').innerText()
          check(`[${width}] the results table has Time, Address, Stage, Result and Reason`, ['Time', 'Address', 'Stage', 'Result', 'Reason'].every((h) => tableText.includes(h)) && tableText.includes('Mailbox check') && tableText.includes('Free rules') && tableText.includes('Delivery history'))
        }
        const tags = await page.locator('[data-testid=check-result-row], [data-testid=check-row-card]').allInnerTexts()
        const typo = tags.find((t) => /did you mean/i.test(t)) || ''
        check(`[${width}] a typo shows the corrected address, in the words of the import page's live feed`, /\(did you mean [^)]*gmail\.example\.test\?\)/i.test(typo.replace(/\s+/g, ' ')), typo.replace(/\s+/g, ' ').slice(0, 160))
        check(`[${width}] every result says what became of the address, a colour is never the only sign`, tags.length === 40 && tags.every((t) => /Passed|Skipped|Rejected/.test(t)), `${tags.length} rows`)

        // --- filter by state ------------------------------------------------------------------------------
        await page.locator('.ant-segmented-item-label', { hasText: 'Rejected' }).click()
        await page.waitForFunction(() => document.querySelectorAll('[data-testid=check-result-row], [data-testid=check-row-card]').length === 11, null, { timeout: 15000 })
        await shot(page, '14-check-results-rejected', width, { settle: 800 })
        const rejectedTexts = await page.locator('[data-testid=check-result-row], [data-testid=check-row-card]').allInnerTexts()
        check(`[${width}] the Rejected filter asks the server for the rejected rows: 11 of them`, rejectedTexts.length === 11 && rejectedTexts.every((t) => /Rejected/.test(t)))
        await page.locator('.ant-segmented-item-label', { hasText: 'All' }).click()

        // --- the report ----------------------------------------------------------------------------------
        if (width === WIDTHS[0]) {
          const [download] = await Promise.all([page.waitForEvent('download', { timeout: 20000 }), page.getByTestId('check-report').click()])
          const saved = path.join(OUT, `report-${download.suggestedFilename()}`)
          await download.saveAs(saved)
          const lines = fs.readFileSync(saved, 'utf8').trim().split('\n')
          check(`[${width}] the report downloads from the server: a header and one line per address`, lines[0].toLowerCase().startsWith('email,outcome') && lines.length === 41, `${lines.length} lines, ${lines[0]}`)
        }

        // --- a long check pages ---------------------------------------------------------------------------
        if (width !== 390) {
          await open(page, checkUrl(SEED_B), '[data-testid=check-view]')
          await page.waitForSelector('[data-testid=rows-table]', { timeout: 20000 })
          const first = await page.locator('[data-testid=check-result-row]').count()
          await page.getByTestId('rows-more').click()
          await page.waitForFunction((n) => document.querySelectorAll('[data-testid=check-result-row]').length > n, first, { timeout: 15000 })
          const second = await page.locator('[data-testid=check-result-row]').count()
          await page.getByTestId('rows-more').click()
          await page.waitForFunction((n) => document.querySelectorAll('[data-testid=check-result-row]').length > n, second, { timeout: 15000 })
          const third = await page.locator('[data-testid=check-result-row]').count()
          check(`[${width}] a 250-address check is paged 100 at a time from the server, then the last 50`, first === 100 && second === 200 && third === 250 && (await page.getByTestId('rows-more').count()) === 0, `${first}, ${second}, ${third}`)
        }

        // --- a check that does not exist --------------------------------------------------------------------
        await open(page, checkUrl('00000000-0000-4000-8000-000000000000'), '[data-testid=check-not-found], [data-testid=check-failed]')
        const missing = await page.getByTestId('check-not-found').count()
        check(`[${width}] a check that does not exist says so (the real server answers 404)`, missing === 1, missing ? await textOf(page, 'check-not-found') : await textOf(page, 'check-failed'))
        await shot(page, '15-check-not-found', width)
        await context.close()
        allErrors.push(...seen.errors)
        allAddressLeaks.push(...seen.requests.filter((r) => r.method === 'GET' && /@|example\.test/.test(decodeURIComponent(r.url))).map((r) => r.url.replace(BASE, '')))
      }

      // ===========================================================================================
      // Validation status with seeded totals and today's count, and the real status of the server.
      // ===========================================================================================
      for (const mode of ['unreachable', 'off', 'none']) {
        await setValidator(mode)
        for (const width of WIDTHS) {
          const { context, page, seen } = await newPage(browser, width)
          await open(page, areaUrl('/status'), '[data-testid=validation-status-tab]')
          await page.waitForSelector('[data-testid=status-validator]', { timeout: 20000 })
          await page.waitForSelector('[data-testid=totals-passed]', { timeout: 20000 })
          const status = await api('GET', `/api/emailValidation.status?workspace_id=${WS}`)
          const totals = await api('GET', `/api/emailValidation.totals?workspace_id=${WS}&days=30`)
          const words = { unreachable: 'Not answering', off: 'Switched off', none: 'Not set up' }[mode]
          if (mode === 'unreachable') await shot(page, '16-status-not-answering', width, { settle: 800 })
          if (mode === 'off' && width === WIDTHS[0]) await shot(page, '17-status-switched-off', width, { settle: 800 })
          check(`[${width}] ${mode}: the validator line is the server's (${words})`, (await textOf(page, 'validator-state')).includes(words) && (mode !== 'unreachable' || status.reachable === false), JSON.stringify({ configured: status.configured, on: status.on, reachable: status.reachable }))
          if (mode === 'unreachable') {
            const dnsbl = status.dnsbl || []
            const verdicts = await page.getByTestId('blocklist-verdict').allInnerTexts()
            check(`[${width}] the block lists show what the server answered: ${dnsbl.map((d) => `${d.zone}=${d.cant_tell ? "can't tell" : d.listed ? 'listed' : 'not listed'}`).join(', ')}`, dnsbl.length === verdicts.length && dnsbl.every((d, i) => (d.cant_tell ? verdicts[i].includes("Can't tell") : d.listed === true ? verdicts[i].trim() === 'Listed' : d.listed === false ? verdicts[i].includes('Not listed') : verdicts[i].includes("Can't tell"))), verdicts.join(' | '))
            check(`[${width}] today's count is the server's: ${status.probes_today} of ${status.daily_capacity}`, (await textOf(page, 'today-figure')).includes(String(status.probes_today)) && (await textOf(page, 'today-figure')).includes(status.daily_capacity.toLocaleString('en-US')), await textOf(page, 'today-figure'))
            check(`[${width}] the reset of the daily count is on the workspace clock`, status.cap_resets_at ? (await textOf(page, 'cap-resets')).includes(brisbaneClock(status.cap_resets_at)) && (await textOf(page, 'cap-resets')).includes(ZONE) : true, await textOf(page, 'cap-resets').catch(() => ''))
            // The server's words are behind Details; the page says the problem plainly.
            const lastErrorText = await page.getByTestId('last-error').innerText()
            const lastErrorRaw = (await page.getByTestId('last-error-details').count()) === 1 ? await page.getByTestId('last-error-details').locator('code').textContent() : ''
            check(`[${width}] the last error is the real one the worker recorded: plain on the page, its words behind Details`, status.last_error ? !lastErrorText.includes(status.last_error.slice(0, 20)) && lastErrorText.includes("The validator's address can't be reached") && (lastErrorRaw || '').trim() === status.last_error.trim() : lastErrorText.includes('No error recorded'), String(status.last_error || '').slice(0, 80))
            const problemRaw = (await page.getByTestId('validator-problem-details').count()) === 1 ? await page.getByTestId('validator-problem-details').locator('code').textContent() : ''
            const problemText = (await page.getByTestId('validator-problem').count()) === 1 ? await page.getByTestId('validator-problem').innerText() : ''
            check(`[${width}] why the validator does not answer is plain, with the server's words behind Details`, status.reachable_error ? problemText.includes("The validator's address can't be reached") && !/dial tcp|no such host/.test(problemText) && (problemRaw || '').trim() === status.reachable_error.trim() : true, problemText.replace(/\s+/g, ' ').slice(0, 120))
            check(`[${width}] the last connection test is the real one the server recorded`, status.last_test ? (await textOf(page, 'last-test')).includes(status.last_test.ok ? 'Passed' : 'Failed') && (status.last_test.ok || !/dial tcp|no such host/.test(await page.getByTestId('last-test').innerText())) : (await textOf(page, 'last-test')).includes('Never run'), JSON.stringify(status.last_test))
            const passedText = await textOf(page, 'totals-passed')
            check(`[${width}] the last 30 days are the server's: ${totals.passed} passed (${totals.passed_safe} safe, ${totals.passed_risky} risky, ${totals.skipped_delivered} already delivered), ${totals.rejected} rejected`, passedText.includes(totals.passed.toLocaleString('en-US')) && passedText.includes(`${totals.passed_safe.toLocaleString('en-US')} safe`) && (await textOf(page, 'totals-rejected')).includes(totals.rejected.toLocaleString('en-US')), passedText)
            const lines = await page.getByTestId('totals-reject-line').allInnerTexts()
            check(`[${width}] the rejects by reason are in words, most first`, lines.length === Object.keys(totals.rejects_by_reason).length && /mailbox does not exist/i.test(lines[0]), lines.map((l) => l.replace(/\s+/g, ' ')).join(' | '))
            check(`[${width}] the page holds no address and no pace of its own`, !(await page.getByTestId('validation-status-tab').innerText()).includes('@') && !/per minute/i.test(await page.getByTestId('status-today').innerText()))
            check(`[${width}] the connection test is a link to the integration's settings, not a second test`, (await page.getByRole('link', { name: /Test the connection in Email validation settings/ }).count()) === 1 && (await page.getByRole('button', { name: /test connection/i }).count()) === 0)
            if (width === WIDTHS[0]) {
              const reads = seen.requests.filter((r) => r.url.includes('/api/emailValidation.status')).length
              await sleep(7000)
              check(`[${width}] the status is read when the tab opens and never on a timer`, seen.requests.filter((r) => r.url.includes('/api/emailValidation.status')).length === reads && reads <= 2, `${reads} reads`)
            }
          }
          if (mode === 'none') await shot(page, '18-status-not-set-up-with-totals', width, { settle: 800 })
          await context.close()
          allErrors.push(...seen.errors)
        }
      }
      await setValidator('unreachable')
    }

    // What holds a check, read from the real server: the Microsoft checks stopped and a provider not trusted for now. Their
    // state is put in the workspace's own row (no mailbox checker is connected, so the worker never writes it), and everything
    // else is real: the status and job answers, a check whose people wait for Microsoft, and the pages that read them.
    if (HAS_PSQL) {
      const db = psql('postgres', `select datname from pg_database where datname like '%ws_${WS.replace(/-/g, '_')}' limit 1`)
      const workspace = (await api('GET', `/api/workspaces.get?id=${WS}`)).workspace
      const integration = (workspace.integrations || []).find((i) => i.type === 'email_validation')
      await api('POST', '/api/workspaces.updateIntegration', {
        workspace_id: WS,
        integration_id: integration.id,
        name: 'Email validation',
        email_validation_settings: { endpoint_url: 'https://validator.invalid', access_client_id: 'qa-client-id.access', access_client_secret: 'qa-placeholder-secret', enabled: true, pace_per_minute: 4, daily_cap: 0, unknown_retry_minutes: 30, groups: { microsoft: { method: 'smtp' } } }
      })
      psql(db, `UPDATE email_validation_state SET web_stopped = TRUE, web_stopped_at = '2026-12-11T18:30:00Z', web_stopped_silent = 6, web_stopped_of = 30, web_stopped_window = 'a', web_a_silent = 6, web_a_of = 30, web_b_silent = 2, web_b_of = 30, brakes = '{"gmail": {"invalid": 21, "of": 50, "since": "2026-12-12T01:00:00Z"}}'::jsonb WHERE id = 1`)
      const status = await api('GET', `/api/emailValidation.status?workspace_id=${WS}`)
      check('the real status carries the stopped Microsoft lane with its window and the provider brake', status.microsoft_lane?.stopped === true && status.microsoft_lane.stopped_by === 'window_a' && status.microsoft_lane.window_a?.silent === 6 && Array.isArray(status.brakes) && status.brakes[0]?.provider_group === 'gmail' && status.brakes[0].invalid === 21, JSON.stringify({ lane: status.microsoft_lane, brakes: status.brakes }))
      const held = await api('POST', '/api/emailValidation.check', { workspace_id: WS, name: 'qa-microsoft-held.csv', emails: ['qa+ms0001@outlook.com', 'qa+ms0002@outlook.com', 'qa+other0001@example.test', 'qa+bounced0001@example.test'] })
      let heldJob = await jobOf(held.job_id)
      for (let i = 0; i < 30 && (heldJob.counts.staged ?? 0) > 0; i++) {
        await sleep(1000)
        heldJob = await jobOf(held.job_id)
      }
      check('the real server says two people of the check wait for Microsoft', (heldJob.eta?.pending_by_group?.microsoft ?? 0) === 2, JSON.stringify(heldJob.eta))
      for (const width of WIDTHS) {
        const { context, page, seen } = await newPage(browser, width)
        await open(page, checkUrl(held.job_id), '[data-testid=check-view]')
        await page.waitForSelector('[data-testid=notice-microsoft-stopped]', { timeout: 20000 })
        await shot(page, '23-check-microsoft-stopped', width, { settle: 800 })
        // 4 people: one suppressed (done, left alone) and three waiting: the heading, the percent and the bar say 1 of 4.
        check(`[${width}] a running check counts the suppressed person as done: 1 of 4, 25%`, (await textOf(page, 'check-counts')).includes('1 of 4 done') && (await textOf(page, 'check-counts')).includes('25%'), (await textOf(page, 'check-counts')).slice(0, 100))
        const stop = await textOf(page, 'notice-microsoft-stopped')
        check(`[${width}] the check page tells the Microsoft checks stopped, which window, how many wait, as a check, and does not say the other providers go on while the check itself waits for the validator`, stop.includes('6 of the last 30 checks at the other Microsoft domains got no answer (the limit is 5).') && stop.includes('2 people of this check are waiting for Microsoft.') && !stop.includes('The other providers go on.') && !/import/i.test(stop), stop.slice(0, 260))
        check(`[${width}] the check page names the provider that is not trusted for now`, (await textOf(page, 'notice-brakes')).includes('21 of the last 50 Gmail answers said invalid.'))
        await context.close()
        allErrors.push(...seen.errors)
      }
      {
        const { context, page, seen } = await newPage(browser, WIDTHS[0])
        await open(page, areaUrl('/status'), '[data-testid=validation-status-tab]')
        await page.waitForSelector('[data-testid=status-microsoft-stopped]', { timeout: 20000 })
        await shot(page, '24-status-microsoft-stopped', WIDTHS[0], { settle: 800 })
        const stop = await textOf(page, 'status-microsoft-stopped')
        check(`[${WIDTHS[0]}] Validation status tells the stop in the import page's words, with the window and the day on the workspace clock`, stop.includes('6 of the last 30 checks at the other Microsoft domains got no answer (the limit is 5).') && stop.includes('stopped themselves on Fri 11 Dec') === false && stop.includes('Sat 12 Dec, 04:30 (Australia/Brisbane)'), stop.slice(0, 260))
        check(`[${WIDTHS[0]}] Validation status names the provider that is not trusted for now`, (await textOf(page, 'notice-brakes')).includes('21 of the last 50 Gmail answers said invalid.'))
        check(`[${WIDTHS[0]}] Validation status has no button to start the checks again: it is on the page of a check that waits`, (await page.getByRole('button', { name: /Start the Microsoft checks again/ }).count()) === 0)
        await context.close()
        allErrors.push(...seen.errors)
      }
      await act('cancel', held.job_id)
      psql(db, `UPDATE email_validation_state SET web_stopped = FALSE, brakes = '{}'::jsonb WHERE id = 1`)
    }

    // The tab keeps the area's shell: the three tabs still route.
    {
      const width = WIDTHS[0]
      const { context, page } = await newPage(browser, width)
      await open(page, checkUrl(), '[data-testid=new-check]')
      await page.getByTestId('tab-check').focus()
      await page.keyboard.press('Tab')
      check(`[${width}] Tab moves from the Check a list tab to the next tab`, (await page.evaluate(() => document.activeElement?.getAttribute('data-testid'))) === 'tab-status')
      await page.keyboard.press('Enter')
      await page.waitForSelector('[data-testid=validation-status-tab]')
      check(`[${width}] Enter on the Validation status tab opens it`, page.url().endsWith('/contacts/import/status'))
      await context.close()
    }

    check('no address was in the address bar or in a GET of any page the run opened', allAddressLeaks.length === 0, allAddressLeaks.slice(0, 3).join(' '))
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
