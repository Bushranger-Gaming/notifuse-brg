// QA of the page of one import (Contacts > Import and validation > an import), against a REAL
// Notifuse server, never a mock of its API.
//
//   QA_BASE=http://host:port QA_MAIL=http://host:mailport QA_OUT=/tmp/qa-out node qa/import-job.qa.mjs
//
// What it needs: a server of this branch's tree (it serves the console at /console/), the Postgres
// that server runs on (PGHOST, PGUSER, PGPASSWORD in the environment, as in the throwaway container
// of the build) and its mailbox (Mailpit) for the sign-in code. It signs in as QA_ROOT, makes the
// workspace (QA_WORKSPACE, default qademo, zone Australia/Brisbane) and two lists, puts the email
// validation integration in each state the server can really be in without a mailbox checker, and
// drives the console in Chromium at 1440, 1728 and 390 wide. Screenshots go to QA_OUT; with
// QA_EMIT=1 a line "@@FILE <name> <base64>@@" is printed for each, so a run in a throwaway
// container can bring them back.
//
// What is seeded, and why: no mailbox checker is connected on purpose, so a real job would stay
// waiting at 0. The jobs the page shows (running, queued, paused, finished, cancelled) are
// therefore INSERTED straight into the workspace's own database (email_validation_jobs and
// email_validation_rows, with the counters the worker would have written), and everything else is
// real: the server, its API, its worker, its validator status, the pause, resume and cancel
// endpoints, the report download and the console reading them. The daily cap, the checker that is
// off and the checker that does not answer are put in place the same way (the pace gate's row, the
// integration). The one fault that is injected on the wire is a failed read (Playwright aborts the
// request), because a real server cannot be made to fail on cue.
// Test data: only made-up addresses at example.test, in test lists. Never a player. The checker's
// endpoint is a name that cannot resolve (validator.invalid): the live checker is never contacted.
import { chromium } from '@playwright/test'
import { execSync } from 'node:child_process'
import fs from 'node:fs'
import path from 'node:path'

const BASE = (process.env.QA_BASE || '').replace(/\/$/, '')
const MAIL = (process.env.QA_MAIL || '').replace(/\/$/, '')
const WS = process.env.QA_WORKSPACE || 'qademo'
const ROOT = process.env.QA_ROOT || 'qa+root@example.test'
const OUT = process.env.QA_OUT || 'qa-out'
const EMIT = process.env.QA_EMIT === '1'
const FONT_DIR = process.env.QA_FONT_DIR || ''
const WIDTHS = (process.env.QA_WIDTHS || '1440,1728,390').split(',').map(Number)
const ZONE = 'Australia/Brisbane'
const HEIGHT = 900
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
  return { status: response.status, json, text }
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

async function ensureWorkspace(id = WS) {
  const have = await raw('GET', `/api/workspaces.get?id=${id}`)
  if (have.status === 200) return
  await api('POST', '/api/workspaces.create', {
    id,
    name: 'QA demo',
    settings: { timezone: ZONE, website_url: 'https://example.test', default_language: 'en', languages: ['en'] }
  })
}

async function ensureList(id, name) {
  const lists = (await api('GET', `/api/lists.list?workspace_id=${WS}`)).lists || []
  if (!lists.some((l) => l.id === id)) {
    await api('POST', '/api/lists.create', { workspace_id: WS, id, name, is_double_optin: false, is_public: false })
  }
}

/** The workspace's email validation integration: on (it never gets a probe: nothing waits for one) or switched off. */
async function setValidator(enabled, cap = 2000) {
  const workspace = (await api('GET', `/api/workspaces.get?id=${WS}`)).workspace
  const existing = (workspace.integrations || []).find((i) => i.type === 'email_validation')
  const settings = {
    endpoint_url: 'https://validator.invalid',
    access_client_id: 'qa-client-id.access',
    access_client_secret: 'qa-placeholder-secret',
    enabled,
    pace_per_minute: 4,
    daily_cap: cap,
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

// ---------------------------------------------------------------------------------------------
// Seeding: jobs and rows written to the workspace's own database, as the worker would have.
// ---------------------------------------------------------------------------------------------
const DB = `notifuse_ws_${WS.replace(/-/g, '_')}`
function sql(text) {
  return execSync(`psql -X -q -t -A -v ON_ERROR_STOP=1 -d ${DB}`, {
    input: text,
    encoding: 'utf8',
    env: process.env,
    stdio: ['pipe', 'pipe', 'inherit']
  }).trim()
}
const lit = (value) => `'${String(value).replace(/'/g, "''")}'`

/**
 * One import as the worker leaves it. `counts` are the job's counters (staged, waiting, retry, approved, safe,
 * risky, skipped, notChecked, alreadyInCrm, suppressed, rejected, cancelled); `total` the rows staged. The
 * server's own identity must hold: total = inserted + rejected + alreadyInCrm + suppressed + cancelled + staged
 * + waiting + retry + approved, where inserted = safe + risky + skipped + notChecked - approved.
 */
function seedJob({ name, state = 'running', startedMinutesAgo = 60, endedMinutesAgo, total, counts = {}, rejects = {}, lists = ['qacold'], by = 'adrian@example.test', pending }) {
  const c = { staged: 0, waiting: 0, retry: 0, approved: 0, safe: 0, risky: 0, skipped: 0, notChecked: 0, alreadyInCrm: 0, suppressed: 0, rejected: 0, cancelled: 0, ...counts }
  const ended = endedMinutesAgo === undefined ? 'NULL' : `now() - interval '${endedMinutesAgo} minutes'`
  // What is still to decide, per provider group (the ETA reads it): all of it "other" unless the caller says.
  const undecided = c.staged + c.waiting + c.retry
  const groups = pending ?? (undecided > 0 ? { other: undecided } : {})
  return sql(`
    INSERT INTO email_validation_jobs (kind, name, list_ids, state, created_by, created_at, updated_at, finished_at, total,
      n_staged, n_waiting, n_retry, n_approved, n_passed_safe, n_passed_risky, n_skipped, n_not_checked, n_already_in_crm, n_suppressed,
      n_rejected, n_cancelled, rejects, pending_groups)
    VALUES ('upload', ${lit(name)}, ARRAY[${lists.map(lit).join(',')}]::text[], ${lit(state)}, ${lit(by)},
      now() - interval '${startedMinutesAgo} minutes', now(), ${ended}, ${total},
      ${c.staged}, ${c.waiting}, ${c.retry}, ${c.approved}, ${c.safe}, ${c.risky}, ${c.skipped}, ${c.notChecked}, ${c.alreadyInCrm}, ${c.suppressed},
      ${c.rejected}, ${c.cancelled}, ${lit(JSON.stringify(rejects))}::jsonb, ${lit(JSON.stringify(groups))}::jsonb)
    RETURNING id;`)
    .split('\n')[0]
    .trim()
}

/** Rows of a job that were decided (or wait), newest first by `secondsAgo`. */
function seedRows(jobId, rows) {
  const values = rows
    .map(
      (r, index) =>
        `(${lit(jobId)}, ${index + 1}, ${lit(r.email)}, ${lit(r.state)}, ${r.result ? lit(r.result) : 'NULL'}, ${r.code ? lit(r.code) : 'NULL'}, ${
          r.reason ? lit(r.reason) : 'NULL'
        }, ${r.suggestion ? lit(r.suggestion) : 'NULL'}, ${r.stage ? lit(r.stage) : 'NULL'}, ${
          r.secondsAgo === undefined ? 'NULL' : `now() - interval '${r.secondsAgo} seconds'`
        }, ${r.attempts ?? 0})`
    )
    .join(',\n')
  sql(`INSERT INTO email_validation_rows (job_id, row_number, email, state, result, reason_code, reason, suggestion, stage, checked_at, attempts) VALUES ${values};`)
}

/** The pace gate of the workspace: what the worker keeps in its one row. */
function gate({ probesToday = 0, error = false }) {
  sql(`
    UPDATE email_validation_state SET
      day = (now() AT TIME ZONE ${lit(ZONE)})::date,
      probes_today = ${probesToday},
      last_error = ${error ? lit('Connection timed out after 10 s') : 'NULL'},
      last_error_at = ${error ? 'now()' : 'NULL'},
      last_success_at = NULL,
      in_flight_until = NULL, in_flight_token = NULL, last_started_at = NULL
    WHERE id = 1;`)
}

const addr = (prefix, n) => `qa+${prefix}${String(n).padStart(4, '0')}@example.test`

/** The live feed of the design: a safe pass, rules rejects, a typo, a risky pass, a skip, a probe reject; 14 in all. */
function feedOf(prefix) {
  const rows = [
    { email: addr(prefix, 1847), state: 'passed', result: 'safe', stage: 'probe', secondsAgo: 4 },
    { email: addr(prefix, 1846), state: 'rejected', code: 'disposable', reason: 'The domain is a disposable email service', stage: 'rules', secondsAgo: 5 },
    { email: addr(prefix, 1845), state: 'rejected', code: 'typo_domain', reason: 'The domain looks like a typo', suggestion: `qa+${prefix}1845@gmail.com`, stage: 'rules', secondsAgo: 6 },
    { email: addr(prefix, 1844), state: 'passed', result: 'risky', code: 'catch_all', reason: 'Passed with a caveat: catch all', stage: 'probe', secondsAgo: 20 },
    { email: addr(prefix, 1842), state: 'passed', result: 'delivered', stage: 'rules', secondsAgo: 35 },
    { email: addr(prefix, 1841), state: 'rejected', code: 'invalid', reason: 'The mail server says this mailbox does not exist', stage: 'probe', secondsAgo: 50 },
    { email: addr(prefix, 1840), state: 'rejected', code: 'role', reason: 'Shared role address', stage: 'rules', secondsAgo: 50 },
    { email: addr(prefix, 1839), state: 'rejected', code: 'no_mail_domain', reason: 'The domain cannot receive email', stage: 'rules', secondsAgo: 50 },
    { email: addr(prefix, 1838), state: 'rejected', code: 'syntax', reason: 'Not a valid email address', stage: 'rules', secondsAgo: 50 },
    { email: addr(prefix, 1837), state: 'passed', result: 'safe', stage: 'probe', secondsAgo: 65 },
    { email: addr(prefix, 1836), state: 'rejected', code: 'invalid', reason: 'The mail server says this mailbox does not exist', stage: 'probe', secondsAgo: 80 },
    { email: addr(prefix, 1835), state: 'passed', result: 'safe', stage: 'probe', secondsAgo: 95 },
    { email: addr(prefix, 1834), state: 'rejected', code: 'disposable', reason: 'The domain is a disposable email service', stage: 'rules', secondsAgo: 95 },
    { email: addr(prefix, 1833), state: 'passed', result: 'safe', stage: 'probe', secondsAgo: 110 }
  ]
  return rows
}

// ---------------------------------------------------------------------------------------------
// The console, in a browser.
// ---------------------------------------------------------------------------------------------
let interCss = ''
if (FONT_DIR && fs.existsSync(FONT_DIR)) {
  const face = (weight, file) => {
    const full = path.join(FONT_DIR, file)
    if (!fs.existsSync(full)) return ''
    return `@font-face{font-family:Inter;font-weight:${weight};font-style:normal;src:url(data:font/woff2;base64,${fs.readFileSync(full).toString('base64')}) format('woff2')}`
  }
  interCss = [face(400, 'inter-latin-400-normal.woff2'), face(500, 'inter-latin-500-normal.woff2'), face(600, 'inter-latin-600-normal.woff2')].join('')
}

async function shot(page, name, width, options = {}) {
  await sleep(options.settle ?? 600)
  if (interCss) {
    await page.addStyleTag({ content: interCss })
    await page.evaluate(() => document.fonts.ready)
  }
  const file = `${name}-${width}.png`
  const full = path.join(OUT, file)
  await page.screenshot({ path: full, fullPage: true })
  if (EMIT) console.log(`@@FILE ${file} ${fs.readFileSync(full).toString('base64')}@@`)
  return full
}

const jobUrl = (id) => `${BASE}/console/workspace/${WS}/contacts/import/jobs/${id}`

async function open(page, url, ready) {
  await page.goto(url, { waitUntil: 'domcontentloaded' })
  await page.waitForSelector(ready, { timeout: 30000 })
}

async function newPage(browser, width) {
  // The browser is in another zone than the workspace (Brisbane) on purpose: a time that follows
  // the browser would show.
  const context = await browser.newContext({
    viewport: { width, height: HEIGHT },
    timezoneId: 'Europe/Malta',
    locale: 'en-US',
    acceptDownloads: true
  })
  await context.addInitScript((t) => localStorage.setItem('auth_token', t), token)
  const page = await context.newPage()
  const requests = []
  page.on('request', (r) => requests.push({ url: r.url(), method: r.method() }))
  const pageErrors = []
  page.on('pageerror', (e) => pageErrors.push(String(e).slice(0, 200)))
  return { context, page, requests, pageErrors }
}

const count = (requests, fragment) => requests.filter((r) => r.url.includes(fragment)).length
const apiJob = async (id) => (await api('GET', `/api/emailValidation.job?workspace_id=${WS}&job_id=${id}`)).job
const text = (page, testId) => page.getByTestId(testId).innerText().then((value) => value.replace(/\s+/g, ' ').trim())
const fmtBrisbane = (iso, options) => new Intl.DateTimeFormat('en-US', { timeZone: ZONE, hour12: false, ...options }).format(new Date(iso))
const dayAndClock = (iso) => {
  const parts = Object.fromEntries(
    new Intl.DateTimeFormat('en-US', { timeZone: ZONE, weekday: 'short', day: 'numeric', month: 'short', hour: '2-digit', minute: '2-digit', hour12: false })
      .formatToParts(new Date(iso))
      .map((p) => [p.type, p.value])
  )
  return `${parts.weekday} ${parts.day} ${parts.month}, ${parts.hour === '24' ? '00' : parts.hour}:${parts.minute}`
}

async function main() {
  await signIn()
  check('signed in through the real server and its mailbox', Boolean(token))
  const inter = execSync('fc-list 2>/dev/null | grep -ci inter || true').toString().trim()
  console.log(`fonts: ${inter} Inter faces installed in this container, ${interCss ? 'Inter loaded into the pages from QA_FONT_DIR' : 'no Inter from QA_FONT_DIR'}`)

  await ensureWorkspace()
  // The workspace the start page's own QA expects (it runs after this one, with its own jobs).
  if (process.env.QA_ALSO_WORKSPACE) await ensureWorkspace(process.env.QA_ALSO_WORKSPACE)
  await ensureList('qacold', 'Kanga cold – Dec')
  await ensureList('qaplayers', 'Kanga players')
  await setValidator(true)
  gate({ probesToday: 1384 })

  // ===========================================================================================
  // The jobs of the design, written as the worker would have left them (see the header).
  // ===========================================================================================
  const reject = (a, b, c, d, e, f, g = 0) => ({ invalid: a, syntax: b, disposable: c, no_mail_domain: d, role: e, typo_domain: f, ...(g ? { unknown: g } : {}) })
  const finishedId = seedJob({
    name: 'cold-batch-3.csv',
    state: 'finished',
    startedMinutesAgo: 60 * 24 * 3,
    endedMinutesAgo: 60 * 24 * 2,
    total: 3000,
    counts: { safe: 1830, risky: 290, skipped: 130, rejected: 750 },
    rejects: reject(301, 138, 112, 76, 47, 44, 32)
  })
  const cancelledId = seedJob({
    name: 'cold-batch-1.csv',
    state: 'cancelled',
    startedMinutesAgo: 60 * 24 * 10,
    endedMinutesAgo: 60 * 24 * 10 - 150,
    total: 800,
    counts: { safe: 390, risky: 10, rejected: 90, cancelled: 310 },
    rejects: { invalid: 60, syntax: 30 },
    by: 'tony@example.test'
  })
  const pausedId = seedJob({
    name: 'cold-batch-2.csv',
    state: 'paused',
    startedMinutesAgo: 60 * 5,
    total: 1200,
    counts: { waiting: 700, safe: 400, risky: 20, skipped: 30, rejected: 50 },
    // The contract: the rejects never hold the two reasons of the people left alone (rows in state skipped).
    rejects: { invalid: 30, syntax: 20 },
    lists: ['qacold', 'qaplayers']
  })
  seedRows(pausedId, [
    { email: addr('pau', 1901), state: 'skipped', code: 'already_contact', reason: 'raw words of the server', stage: 'rules', secondsAgo: 1 },
    { email: addr('pau', 1902), state: 'skipped', code: 'suppressed', reason: 'other raw words', stage: 'rules', secondsAgo: 2 },
    ...feedOf('pau').slice(0, 5)
  ])
  const runningId = seedJob({
    name: 'cold-batch-dec.csv',
    state: 'running',
    startedMinutesAgo: 60 * 10,
    total: 5000,
    // Waiting for a probe, not staged for the rules: a job whose free rules are still running reads checking_rules.
    counts: { waiting: 3123, retry: 31, safe: 1302, risky: 100, skipped: 52, rejected: 392 },
    rejects: reject(168, 74, 61, 39, 27, 23)
  })
  seedRows(runningId, feedOf('cold'))
  const queuedId = seedJob({
    name: 'cold-batch-4.csv',
    state: 'running',
    startedMinutesAgo: 5,
    total: 800,
    counts: { waiting: 800 }
  })
  // One import with every counter the server now keeps, for the page's numbers and their sum (950 people).
  const sumId = seedJob({
    name: 'cold-batch-6.csv',
    state: 'running',
    startedMinutesAgo: 2,
    total: 950,
    counts: { staged: 100, waiting: 200, retry: 10, approved: 10, safe: 210, risky: 40, skipped: 20, notChecked: 40, rejected: 120, alreadyInCrm: 150, suppressed: 60 },
    rejects: { invalid: 70, syntax: 50 }
  })
  seedRows(sumId, [
    { email: addr('sum', 1), state: 'skipped', code: 'already_contact', reason: 'raw words of the server', stage: 'rules', secondsAgo: 2 },
    { email: addr('sum', 2), state: 'skipped', code: 'suppressed', reason: 'other raw words', stage: 'rules', secondsAgo: 3 },
    { email: addr('sum', 3), state: 'retry', reason: 'The mail server gave no answer; asking again later', stage: 'probe', attempts: 1, secondsAgo: 30 },
    { email: addr('sum', 4), state: 'retry', reason: 'The mail server gave no answer; asking again later', stage: 'probe', attempts: 1, secondsAgo: 31 },
    { email: addr('sum', 5), state: 'passed', result: 'not_checked', code: 'not_checked', reason: "we can't check Yahoo mailboxes", stage: 'probe', secondsAgo: 40 },
    { email: addr('sum', 6), state: 'passed', result: 'risky', code: 'accepts_all', reason: "This mail server accepts every address, so we can't confirm the mailbox", stage: 'probe', secondsAgo: 50 },
    { email: addr('sum', 7), state: 'passed', result: 'safe', stage: 'probe', secondsAgo: 60 },
    { email: addr('sum', 8), state: 'rejected', code: 'invalid', reason: 'The mail server says this mailbox does not exist', stage: 'probe', secondsAgo: 70 },
    { email: addr('sum', 9), state: 'passed', result: 'delivered', stage: 'rules', secondsAgo: 80 }
  ])
  // The same kind of import, finished (1,000 people: 310 added, 140 rejected, 400 already contacts, 150 suppressed).
  const sumDoneId = seedJob({
    name: 'cold-batch-7.csv',
    state: 'finished',
    startedMinutesAgo: 90,
    endedMinutesAgo: 30,
    total: 1000,
    counts: { safe: 220, risky: 40, skipped: 20, notChecked: 30, rejected: 140, alreadyInCrm: 400, suppressed: 150 },
    rejects: { invalid: 90, syntax: 40, typo_domain: 10 }
  })
  seedRows(sumDoneId, [
    { email: addr('don', 1), state: 'rejected', code: 'invalid', reason: 'The mail server says this mailbox does not exist', stage: 'probe', secondsAgo: 3000 },
    { email: addr('don', 2), state: 'rejected', code: 'syntax', reason: 'Not a valid email address', stage: 'rules', secondsAgo: 3100 },
    { email: addr('don', 3), state: 'rejected', code: 'typo_domain', reason: 'The domain looks like a typo', suggestion: 'qa+don0003@gmail.com', stage: 'rules', secondsAgo: 3200 },
    { email: addr('don', 4), state: 'skipped', code: 'already_contact', reason: 'raw words', stage: 'rules', secondsAgo: 3300 },
    { email: addr('don', 5), state: 'skipped', code: 'suppressed', reason: 'raw words', stage: 'rules', secondsAgo: 3400 },
    { email: addr('don', 6), state: 'passed', result: 'safe', stage: 'probe', secondsAgo: 3500 },
    { email: addr('don', 7), state: 'passed', result: 'risky', code: 'accepts_all', reason: 'raw words', stage: 'probe', secondsAgo: 3600 },
    { email: addr('don', 8), state: 'passed', result: 'not_checked', code: 'not_checked', reason: 'raw words', stage: 'probe', secondsAgo: 3700 },
    { email: addr('don', 9), state: 'passed', result: 'delivered', stage: 'rules', secondsAgo: 3800 }
  ])
  console.log(`seeded: finished=${finishedId} cancelled=${cancelledId} paused=${pausedId} running=${runningId} queued=${queuedId} sum=${sumId} sumDone=${sumDoneId}`)

  // QA_CHROMIUM: a Chromium that is already installed, when the one this Playwright wants is not.
  const browser = await chromium.launch({ executablePath: process.env.QA_CHROMIUM || undefined })
  try {
    // ===========================================================================================
    // Phase 1: the checker is on and answering as far as the server knows; 1,384 checks used today.
    // ===========================================================================================
    const live = await apiJob(runningId)
    console.log(`the server's own answer for the running job: state=${live.state} waiting_reason=${live.waiting_reason || ''} counts=${JSON.stringify(live.counts)} eta=${JSON.stringify(live.eta)}`)
    check('the real server says the seeded job is running with no waiting reason', live.state === 'running' && !live.waiting_reason, `${live.state} ${live.waiting_reason || ''}`)
    const queued = await apiJob(queuedId)
    check('the real server says the later job is queued behind the first', queued.waiting_reason === 'queued' && queued.eta?.rows_ahead === 3154, `${queued.waiting_reason} rows_ahead=${queued.eta?.rows_ahead}`)

    for (const width of WIDTHS) {
      const { context, page, requests, pageErrors } = await newPage(browser, width)
      await open(page, jobUrl(runningId), '[data-testid=job-page]')
      await page.waitForSelector('[data-testid=feed-table], [data-testid=feed-list]')

      // --- the running page ------------------------------------------------------------------
      await shot(page, '20-running', width, { settle: 900 })
      check(`[${width}] the running page names the file and its state`, (await text(page, 'job-title')) === 'cold-batch-dec.csv' && (await text(page, 'job-state')) === 'Running', await text(page, 'job-state'))
      const sub = await text(page, 'job-subtitle')
      const started = dayAndClock(live.created_at)
      check(`[${width}] the subtitle says the mode, the list, and the start on the workspace clock (Brisbane), by the name before the @`, sub === `Cold (verified) · into Kanga cold – Dec · started ${started} by adrian`, sub)
      const heading = await text(page, 'summary-heading')
      const expectHeading = `${live.counts.checked.toLocaleString('en-US')} of ${live.counts.total.toLocaleString('en-US')} checked`
      check(`[${width}] the heading is the server's own count: ${expectHeading}`, heading === expectHeading, heading)
      const pct = Math.min(99, Math.round((live.counts.checked / live.counts.total) * 100))
      check(`[${width}] the percentage and the progress bar agree with the server's counters`, (await text(page, 'summary-percent')) === `${pct}%` && (await page.getByRole('progressbar').first().getAttribute('aria-valuenow')) === String(pct), `${pct}%`)
      for (const [id, value] of [
        ['staged', live.counts.total],
        ['checked', live.counts.checked],
        ['passed', live.counts.passed_safe + live.counts.passed_risky],
        ['rejected', live.counts.rejected],
        ['retrying', live.counts.unknown_retrying],
        ['skipped', live.counts.skipped_delivered]
      ]) {
        const shown = await text(page, `stat-${id}`)
        check(`[${width}] the ${id} number is the server's: ${value.toLocaleString('en-US')}`, shown.includes(value.toLocaleString('en-US')), shown)
      }
      check(`[${width}] there is no Not checked number while the server counts none`, (await page.getByTestId('stat-not-checked').count()) === 0)
      const estimate = await text(page, 'job-estimate')
      const finishText = dayAndClock(live.eta.finish_at)
      check(`[${width}] the estimate is the server's finish time, on the workspace clock, and nothing of the page's own`, estimate.includes(`Expected to finish by ${finishText} (${ZONE}), at the latest.`) && estimate.includes('3,154 addresses are still waiting for their check.'), estimate)
      const whole = (await page.getByTestId('job-page').innerText()).replace(/\s+/g, ' ')
      check(`[${width}] no pace, no duration and no foreign zone anywhere on the page`, !/per minute|a minute|\/min|Sydney|left at|about \d+ ?h/i.test(whole))
      const outside = []
      for (const id of ['job-header', 'job-summary', 'rejects-by-reason', 'job-settings']) outside.push(await page.getByTestId(id).innerText())
      check(`[${width}] no address outside the live feed`, outside.every((chunk) => !chunk.includes('@')))
      check(`[${width}] no address in the page title or the page address`, !(await page.title()).includes('@') && !page.url().includes('@') && !page.url().includes('%40'))

      // rejects by reason: the real counters in plain words
      const rejects = (await text(page, 'rejects-by-reason'))
      check(`[${width}] rejects by reason says why in plain words, with shares of the 392`, rejects.includes('The mailbox does not exist 168 43%') && rejects.includes('Not a valid email address 74 19%') && rejects.includes('The domain looks like a typo fixable 23 6%'), rejects.slice(0, 160))
      const settings = await text(page, 'job-settings')
      check(`[${width}] settings: mode, list, the day's checks against the server's cap (1,384 of 2,000), start`, settings.includes('Cold (verified)') && settings.includes('Kanga cold – Dec') && settings.includes('1,384 of 2,000, all imports together') && !/Pace/.test(settings), settings)

      // the live feed: the server's own last decisions, on the workspace clock
      const feed = (await api('GET', `/api/emailValidation.feed?workspace_id=${WS}&job_id=${runningId}`)).feed
      check(`[${width}] the real feed holds the decided rows, newest first`, feed.length === 14 && feed[0].email === addr('cold', 1847), `${feed.length} rows, first ${feed[0]?.email}`)
      if (width >= 768) {
        const firstRow = (await page.locator('[data-testid=feed-table] tbody tr').first().innerText()).replace(/\s+/g, ' ')
        const clock = fmtBrisbane(feed[0].checked_at, { hour: '2-digit', minute: '2-digit', second: '2-digit' }).replace(/^24:/, '00:')
        check(`[${width}] the feed shows each decision's time on the workspace clock, with address, stage, result and reason`, firstRow.includes(clock) && firstRow.includes(addr('cold', 1847)) && firstRow.includes('Mailbox probe') && firstRow.includes('Passed · safe') && firstRow.includes('Mailbox exists'), `${firstRow} (clock ${clock})`)
        const rowsShown = await page.locator('[data-testid=feed-table] tbody tr').count()
        check(`[${width}] the feed shows ten of the fourteen and offers all`, rowsShown === 10 && (await text(page, 'feed-toggle')) === 'Show all 14 validations', `${rowsShown}`)
      } else {
        const rowsShown = await page.locator('[data-testid=feed-list] li').count()
        check(`[${width}] the feed is a list on a narrow screen: ten of the fourteen`, rowsShown === 10, `${rowsShown}`)
      }

      // keyboard: Cancel import opens the question, focus goes to the safe answer, Escape closes and focus returns
      await page.getByTestId('cancel-import').focus()
      await page.keyboard.press('Enter')
      await page.waitForSelector('[data-testid=cancel-confirm]')
      const focusedInside = await page.evaluate(() => document.activeElement?.getAttribute('data-testid'))
      check(`[${width}] Enter on Cancel import opens the question and focus goes to Keep running`, focusedInside === 'keep-running', String(focusedInside))
      const dialog = await text(page, 'cancel-confirm')
      const wantAdded = (live.counts.inserted ?? 0).toLocaleString('en-US')
      const wantUndecided = (live.counts.staged + live.counts.unknown_retrying).toLocaleString('en-US')
      check(`[${width}] the question says what stays (${wantAdded}) and what is never checked (${wantUndecided})`, dialog.includes(`Everyone already added to Kanga cold – Dec (${wantAdded}) stays there.`) && dialog.includes(`Addresses not checked yet (${wantUndecided}) are never checked.`) && dialog.includes('The report stays available.'), dialog)
      await shot(page, '21-running-cancel-question', width)
      await page.keyboard.press('Escape')
      await page.waitForSelector('[data-testid=cancel-confirm]', { state: 'detached' })
      check(`[${width}] Escape closes the question and puts focus back on Cancel import`, (await page.evaluate(() => document.activeElement?.getAttribute('data-testid'))) === 'cancel-import')
      check(`[${width}] asking did not cancel anything`, (await apiJob(runningId)).state === 'running')

      // the feed filter
      if (width >= 768) {
        await page.locator('.ant-segmented-item-label', { hasText: 'Rejected' }).first().click()
        const shownRejected = await page.locator('[data-testid=feed-table] tbody tr').count()
        const wantRejected = Math.min(10, feed.filter((row) => row.outcome === 'rejected').length)
        check(`[${width}] the Rejected filter shows the rejected decisions only`, shownRejected === wantRejected && (await page.locator('[data-testid=feed-table] tbody').innerText()).includes('Rejected'), `${shownRejected}`)
        await page.locator('.ant-segmented-item-label', { hasText: 'Retrying' }).first().click()
        check(`[${width}] the Retrying filter says plainly when the import has no retrying row`, (await text(page, 'feed-empty')).includes('No validation here matches this filter.'))
        await page.locator('.ant-segmented-item-label', { hasText: 'All' }).first().click()
        await page.getByTestId('feed-toggle').click()
        check(`[${width}] Show all shows the fourteen`, (await page.locator('[data-testid=feed-table] tbody tr').count()) === 14)
      }

      // --- polling, in the first width only: the cadence is the same at every width ------------
      if (width === WIDTHS[0]) {
        await open(page, jobUrl(runningId), '[data-testid=job-page]')
        await sleep(1500)
        const before = { job: count(requests, '/api/emailValidation.job?'), feed: count(requests, '/api/emailValidation.feed?') }
        const others = requests.filter((r) => r.url.includes('/api/') && !/emailValidation\.(job|feed)\?|lists\.list|user\.|workspaces\./.test(r.url)).map((r) => new URL(r.url).pathname)
        await sleep(12500)
        const during = { job: count(requests, '/api/emailValidation.job?') - before.job, feed: count(requests, '/api/emailValidation.feed?') - before.feed }
        check(`[${width}] while the job runs the page reads the job about every 5 s (one request)`, during.job >= 2 && during.job <= 3, `${during.job} reads in 12.5 s`)
        check(`[${width}] the feed is read with it, and nothing else is polled`, during.feed >= 2 && during.feed <= 3 && count(requests, '/api/emailValidation.jobs') === 0 && count(requests, '/api/emailValidation.status') === 0 && count(requests, '/api/emailValidation.jobRows') === 0, `${during.feed} feed reads; other endpoints: ${[...new Set(others)].join(',') || 'none'}`)
        await page.evaluate(() => {
          Object.defineProperty(document, 'hidden', { configurable: true, get: () => true })
          document.dispatchEvent(new Event('visibilitychange'))
        })
        await sleep(1000)
        const hiddenFrom = { job: count(requests, '/api/emailValidation.job?'), feed: count(requests, '/api/emailValidation.feed?') }
        await sleep(11000)
        check(`[${width}] a hidden tab is not read`, count(requests, '/api/emailValidation.job?') === hiddenFrom.job && count(requests, '/api/emailValidation.feed?') === hiddenFrom.feed, `${count(requests, '/api/emailValidation.job?') - hiddenFrom.job} job reads while hidden`)
        await page.evaluate(() => {
          Object.defineProperty(document, 'hidden', { configurable: true, get: () => false })
          document.dispatchEvent(new Event('visibilitychange'))
        })
      }

      // --- a failed read: the last numbers stay, it says so, and it can try again --------------
      if (width === WIDTHS[0] || width === 390) {
        await open(page, jobUrl(runningId), '[data-testid=job-page]')
        await page.route('**/api/emailValidation.job?*', (route) => route.abort('failed'))
        await page.waitForSelector('[data-testid=notice-read-failed]', { timeout: 20000 })
        await shot(page, '33-running-read-failed', width)
        const notice = await text(page, 'notice-read-failed')
        check(`[${width}] a failed read says so, with the time of the numbers it keeps`, notice.includes('The latest numbers could not be read') && /Showing the numbers from \d\d:\d\d:\d\d\./.test(notice), notice)
        check(`[${width}] the last numbers stay on the page`, (await text(page, 'summary-heading')) === expectHeading)
        await page.unroute('**/api/emailValidation.job?*')
        await page.getByRole('button', { name: 'Try again' }).first().click()
        await page.waitForSelector('[data-testid=notice-read-failed]', { state: 'detached', timeout: 20000 })
        check(`[${width}] Try again reads it again and the notice goes`, true)
      }
      await context.close()
      if (pageErrors.length) console.log(`page errors at ${width}: ${pageErrors.join(' / ')}`)
    }

    // --- queued, paused, finished, cancelled, not found -------------------------------------
    for (const width of WIDTHS) {
      const { context, page, requests } = await newPage(browser, width)

      await open(page, jobUrl(queuedId), '[data-testid=job-page]')
      await sleep(600)
      const queuedText = await text(page, 'notice-queued')
      check(`[${width}] queued: says it waits behind another import, with the addresses ahead`, queuedText.includes('Queued behind another import') && queuedText.includes('3,154 addresses of earlier imports are checked first.'), queuedText)
      check(`[${width}] queued: the chip says so`, (await text(page, 'job-state')) === 'Queued behind another import')
      await shot(page, '22-queued', width)

      await open(page, jobUrl(pausedId), '[data-testid=job-page]')
      await page.waitForSelector('[data-testid=feed-table], [data-testid=feed-list]')
      const pausedState = await text(page, 'job-state')
      check(`[${width}] paused: state, notice, Resume and Cancel, no estimate`, pausedState === 'Paused' && (await page.getByTestId('notice-paused').count()) === 1 && (await page.getByTestId('resume-import').count()) === 1 && (await page.getByTestId('pause-import').count()) === 0 && (await page.getByTestId('job-estimate').count()) === 1 && !(await text(page, 'job-estimate')).includes('Expected to finish'), pausedState)
      check(`[${width}] paused: every list of the job is named`, (await text(page, 'job-subtitle')).includes('into Kanga cold – Dec and Kanga players'), await text(page, 'job-subtitle'))
      const pausedPanel = await text(page, 'rejects-by-reason')
      const pausedFeed = await text(page, 'live-feed')
      check(`[${width}] paused: Rejects by reason holds the real rejects only (the people left alone are not in it)`, pausedPanel.includes('50 of 1,200 rejected so far') && !pausedPanel.includes('Already in the CRM') && !pausedPanel.includes('Not to be mailed'), pausedPanel.slice(0, 200))
      check(`[${width}] paused: the live feed reads the server's skipped rows as Left alone, in plain words, whatever words the server sent`, (pausedFeed.match(/Left alone/g) || []).length >= 2 && pausedFeed.includes('Already in the CRM, left alone') && pausedFeed.includes('Not to be mailed (unsubscribed, complained or bounced)') && !pausedFeed.includes('raw words'), pausedFeed.slice(0, 160))
      check(`[${width}] paused: no Already in CRM or Suppressed number while the server sends neither counter`, (await page.getByTestId('stat-already-in-crm').count()) === 0 && (await page.getByTestId('stat-suppressed').count()) === 0)
      await shot(page, '26-paused', width)
      if (width === WIDTHS[0]) {
        const jobReads = count(requests, '/api/emailValidation.job?')
        await sleep(12000)
        check(`[${width}] a paused job is read once and not on a timer`, count(requests, '/api/emailValidation.job?') === jobReads, `${count(requests, '/api/emailValidation.job?') - jobReads} reads in 12 s`)
      }

      const finishedRequests = []
      page.on('request', (r) => finishedRequests.push(r.url()))
      await open(page, jobUrl(finishedId), '[data-testid=job-page]')
      await sleep(900)
      const fin = await apiJob(finishedId)
      check(`[${width}] finished: the heading is the server's count of people added`, (await text(page, 'summary-heading')) === `${fin.counts.inserted.toLocaleString('en-US')} of ${fin.counts.total.toLocaleString('en-US')} added to Kanga cold – Dec`, await text(page, 'summary-heading'))
      check(`[${width}] finished: safe and risky are shown apart`, (await text(page, 'stat-passed')).includes('1,830 safe · 290 risky'), await text(page, 'stat-passed'))
      check(`[${width}] finished: skipped, rejected and unknown after one retry have their own numbers`, (await text(page, 'stat-skipped')).includes('130') && (await text(page, 'stat-rejected')).includes('750') && (await text(page, 'stat-unknown')).includes('32'))
      const finishedWhole = (await page.getByTestId('job-page').innerText()).replace(/\s+/g, ' ')
      check(`[${width}] finished: no live feed, no estimate, no controls, no address on the page`, (await page.getByTestId('live-feed').count()) === 0 && (await page.getByTestId('cancel-import').count()) === 0 && !finishedWhole.includes('@') && !/Expected to finish/.test(finishedWhole))
      check(`[${width}] finished: the subtitle says when it finished, on the workspace clock`, (await text(page, 'job-subtitle')).includes(`finished ${dayAndClock(fin.finished_at)}`), await text(page, 'job-subtitle'))
      await shot(page, '30-finished', width)
      if (width === WIDTHS[0]) {
        await sleep(12000)
        check(`[${width}] a finished job is read once, its feed never, and nothing on a timer`, count(finishedRequests.map((url) => ({ url })), '/api/emailValidation.job?') === 1 && count(finishedRequests.map((url) => ({ url })), '/api/emailValidation.feed') === 0, `job reads ${count(finishedRequests.map((url) => ({ url })), '/api/emailValidation.job?')}`)
        const [download] = await Promise.all([page.waitForEvent('download', { timeout: 20000 }), page.getByTestId('download-report').click()])
        const saved = path.join(OUT, `report-${download.suggestedFilename()}`)
        await download.saveAs(saved)
        const body = fs.readFileSync(saved, 'utf8')
        check(`[${width}] the report button downloads the server's CSV for this job`, body.split('\n')[0].toLowerCase().startsWith('email,outcome'), body.split('\n')[0])
        const openList = page.getByTestId('open-list')
        check(`[${width}] Open list leads to the contacts of the list`, (await openList.getAttribute('href'))?.endsWith(`/contacts?list_id=qacold`) === true, String(await openList.getAttribute('href')))
      }

      await open(page, jobUrl(cancelledId), '[data-testid=job-page]')
      await sleep(600)
      const canc = await apiJob(cancelledId)
      check(`[${width}] cancelled: says what it kept and never checked, with no controls`, (await text(page, 'job-state')) === 'Cancelled' && (await text(page, 'summary-heading')).includes(`${canc.counts.inserted.toLocaleString('en-US')} of ${canc.counts.total.toLocaleString('en-US')} added before it was cancelled`) && (await text(page, 'stat-cancelled')).includes('310') && (await page.getByTestId('cancel-import').count()) === 0, await text(page, 'summary-heading'))
      await shot(page, '31-cancelled', width)

      // the job does not exist: the real server answers 404
      const missing = '00000000-0000-4000-8000-000000000000'
      await open(page, jobUrl(missing), '[data-testid=job-problem-notFound]')
      check(`[${width}] a job that does not exist says so, with a way back`, (await text(page, 'job-problem-notFound')).includes('This import does not exist') && (await page.getByTestId('back-to-imports').count()) === 1)
      await shot(page, '32-not-found', width)
      await context.close()
    }

    // --- the server's own identity holds for every import, and the page shows its numbers and their sum ---
    {
      const all = (await api('GET', `/api/emailValidation.jobs?workspace_id=${WS}&kind=upload&limit=50`)).jobs || []
      const broken = all.filter((j) => {
        const c = j.counts
        return c.inserted + c.rejected + (c.already_in_crm || 0) + (c.suppressed || 0) + c.cancelled + c.staged + c.unknown_retrying + (c.approved || 0) !== c.total
      })
      check('the contract holds on every import of the real server: total = inserted + rejected + already_in_crm + suppressed + cancelled + staged + unknown_retrying + approved', all.length >= 7 && broken.length === 0, `${all.length} imports, broken: ${broken.map((j) => j.name).join(', ') || 'none'}`)
    }
    const sum = await apiJob(sumId)
    check('the real server says the import with every counter is running its free rules (checking_rules)', sum.state === 'running' && sum.waiting_reason === 'checking_rules', `${sum.state} ${sum.waiting_reason || ''}`)
    check('the real server keeps not_checked inside inserted and approved apart: inserted 300 = passed 270 + not checked 40 - approved 10', sum.counts.inserted === 300 && sum.counts.not_checked === 40 && sum.counts.approved === 10 && sum.counts.checked === 430 && sum.counts.already_in_crm === 150 && sum.counts.suppressed === 60, JSON.stringify(sum.counts))
    const sumFeed = (await api('GET', `/api/emailValidation.feed?workspace_id=${WS}&job_id=${sumId}`)).feed
    check('the real feed holds rows in state retry with the time of their first try, and the skipped rows left alone', sumFeed.filter((r) => r.state === 'retry' && r.checked_at && r.attempts === 1).length === 2 && sumFeed.filter((r) => r.state === 'skipped').length === 2, sumFeed.map((r) => `${r.state}/${r.outcome}/${r.reason_code || ''}`).join(' '))
    const numberOf = async (page, id) => Number(((await page.getByTestId(`stat-${id}`).innerText()).split('\n')[1] || '').replace(/,/g, ''))
    for (const width of WIDTHS) {
      const { context, page } = await newPage(browser, width)
      await open(page, jobUrl(sumId), '[data-testid=job-page]')
      await page.waitForSelector('[data-testid=feed-table], [data-testid=feed-list]')
      await shot(page, '20b-sum-running', width, { settle: 900 })
      check(`[${width}] checking the free rules: running, with an info notice that is not an alert`, (await text(page, 'job-state')) === 'Running' && (await text(page, 'notice-checking-rules')).includes('Checking the free rules first') && (await page.getByTestId('notice-checking-rules').getAttribute('role')) === 'status')
      const shown = {}
      for (const id of ['staged', 'checked', 'passed', 'rejected', 'retrying', 'skipped', 'not-checked', 'already-in-crm', 'suppressed']) shown[id] = await numberOf(page, id)
      check(`[${width}] every number on the page is the server's`, shown.staged === 950 && shown.checked === 430 && shown.passed === 250 && shown.rejected === 120 && shown.retrying === 10 && shown.skipped === 20 && shown['not-checked'] === 40 && shown['already-in-crm'] === 150 && shown.suppressed === 60, JSON.stringify(shown))
      const waiting = Number(/(\d[\d,]*) addresses are still waiting/.exec(await text(page, 'job-estimate'))?.[1]?.replace(/,/g, ''))
      check(`[${width}] the sum adds up on the page: staged 950 = checked ${shown.checked} + already in the CRM ${shown['already-in-crm']} + suppressed ${shown.suppressed} + still waiting ${waiting}`, shown.staged === shown.checked + shown['already-in-crm'] + shown.suppressed + waiting, `waiting ${waiting}`)
      const passedCard = await text(page, 'stat-passed')
      check(`[${width}] approved people are counted as checked and passed, not as added: the card says 10 are not added yet`, passedCard.includes('10 not added yet') && !passedCard.includes('inserted'), passedCard)
      const notes = (await page.getByTestId('job-summary').innerText()).replace(/\s+/g, ' ')
      check(`[${width}] one plain sentence each for not checked, already in the CRM and suppressed`, notes.includes('mail provider whose mailboxes cannot be checked') && notes.includes('These people were already contacts.') && notes.includes('These people must not be mailed again'), notes.slice(0, 120))
      check(`[${width}] the settings say how much of the daily cap is used (the cap comes from the server)`, (await text(page, 'job-settings')).includes('Checks today 1,384 of 2,000, all imports together'), await text(page, 'job-settings'))
      const feedText = await text(page, 'live-feed')
      const retryRow = sumFeed.find((r) => r.state === 'retry')
      const retryClock = fmtBrisbane(retryRow.checked_at, { hour: '2-digit', minute: '2-digit', second: '2-digit' }).replace(/^24:/, '00:')
      check(`[${width}] the feed reads the retry rows as Unknown, retrying, with the time of their first try (${retryClock})`, (feedText.match(/Unknown, retrying/g) || []).length === 2 && feedText.includes(retryClock), feedText.slice(0, 200))
      check(`[${width}] the feed says Left alone for both skipped rows, Added, not checked for the unchecked one, and the accepts-every-address caveat in words`, (feedText.match(/Left alone/g) || []).length === 2 && feedText.includes('Already in the CRM, left alone') && feedText.includes('Not to be mailed (unsubscribed, complained or bounced)') && feedText.includes('Added, not checked') && feedText.includes('Catch-all domain, mailbox cannot be confirmed') && !feedText.includes('raw words'), feedText.slice(0, 200))
      if (width >= 768) {
        await page.locator('.ant-segmented-item-label', { hasText: 'Retrying' }).first().click()
        const retrying = await page.locator('[data-testid=feed-table] tbody tr').count()
        check(`[${width}] the Retrying filter shows the two retry rows of the real feed`, retrying === 2, `${retrying}`)
      }
      await page.getByTestId('cancel-import').click()
      await page.waitForSelector('[data-testid=cancel-confirm]')
      const sumDialog = await text(page, 'cancel-confirm')
      check(`[${width}] the cancel question says the 10 approved are added too`, sumDialog.includes('Everyone already added to Kanga cold – Dec (300) stays there.') && sumDialog.includes('People approved but not added yet (10) are added too.') && sumDialog.includes('Addresses not checked yet (310) are never checked.'), sumDialog)
      await context.close()
    }
    const sumDone = await apiJob(sumDoneId)
    check('the real server counts the finished import: inserted 310, and the three apart numbers never in rejected', sumDone.counts.inserted === 310 && sumDone.counts.rejected === 140 && sumDone.counts.already_in_crm === 400 && sumDone.counts.suppressed === 150 && !sumDone.counts.approved, JSON.stringify(sumDone.counts))
    for (const width of WIDTHS) {
      const { context, page } = await newPage(browser, width)
      await open(page, jobUrl(sumDoneId), '[data-testid=job-page]')
      await sleep(700)
      await shot(page, '30b-sum-finished', width, { settle: 700 })
      const added = Number(/^([\d,]+) of ([\d,]+) added/.exec(await text(page, 'summary-heading'))?.[1]?.replace(/,/g, ''))
      const cards = {}
      for (const id of ['staged', 'passed', 'skipped', 'not-checked', 'already-in-crm', 'suppressed', 'rejected']) cards[id] = await numberOf(page, id)
      check(`[${width}] the finished page shows each number apart, with a sentence for the three that need one`, added === 310 && cards.passed === 260 && cards.skipped === 20 && cards['not-checked'] === 30 && cards['already-in-crm'] === 400 && cards.suppressed === 150 && cards.rejected === 140 && (await text(page, 'stat-already-in-crm')).includes('Left alone') && (await text(page, 'stat-suppressed')).includes('Not to be mailed'), `${added} ${JSON.stringify(cards)}`)
      check(`[${width}] the sum adds up on the page: staged ${cards.staged} = added ${added} + rejected ${cards.rejected} + already in the CRM + suppressed`, cards.staged === added + cards.rejected + cards['already-in-crm'] + cards.suppressed)
      check(`[${width}] the second download card is there, because something was rejected`, (await text(page, 'download-card-rejected')).includes('Rejected file to fix (CSV)') && (await text(page, 'download-card-rejected')).includes('The 140 rejected addresses'))
      if (width === WIDTHS[0]) {
        const [rejectedFile] = await Promise.all([page.waitForEvent('download', { timeout: 20000 }), page.getByTestId('download-rejected').click()])
        const savedRejected = path.join(OUT, `report-${rejectedFile.suggestedFilename()}`)
        await rejectedFile.saveAs(savedRejected)
        const lines = fs.readFileSync(savedRejected, 'utf8').trim().split('\n')
        check(`[${width}] the rejected file is the server's only=rejected: same columns, the 3 rejected rows alone, a name of its own`, lines[0].toLowerCase().startsWith('email,outcome') && lines.length === 4 && lines.slice(1).every((line) => line.includes(',rejected,')) && !lines.some((line) => line.includes('qa+don0004') || line.includes('qa+don0005') || line.includes('qa+don0006')) && rejectedFile.suggestedFilename().endsWith('-rejected.csv'), `${rejectedFile.suggestedFilename()} ${lines.length} lines`)
        const [fullFile] = await Promise.all([page.waitForEvent('download', { timeout: 20000 }), page.getByTestId('download-report').click()])
        const savedFull = path.join(OUT, `report-${fullFile.suggestedFilename()}`)
        await fullFile.saveAs(savedFull)
        const full = fs.readFileSync(savedFull, 'utf8')
        check(`[${width}] the full report has every row, with the server's words for what became of each (already in CRM, suppressed, added, not checked)`, full.trim().split('\n').length === 10 && full.includes('already in CRM') && full.includes(',suppressed,') && full.includes('added, not checked'), `${full.trim().split('\n').length} lines`)
      }
      await context.close()
    }

    // ===========================================================================================
    // Phase 2: the daily cap is reached (the pace gate's row says 2,000 checks used today).
    // ===========================================================================================
    gate({ probesToday: 2000 })
    for (const width of WIDTHS) {
      const { context, page } = await newPage(browser, width)
      await open(page, jobUrl(runningId), '[data-testid=notice-daily-cap]')
      const capJob = await apiJob(runningId)
      const notice = await text(page, 'notice-daily-cap')
      const next = dayAndClock(capJob.eta.next_start_at)
      check(`[${width}] daily cap: the notice says 2,000 checks are used and when checking continues (the server's ${next})`, capJob.waiting_reason === 'daily_cap' && notice.includes('Daily cap reached: 2,000 checks used today') && notice.includes(`Checking continues at ${next} (${ZONE}). Nothing is lost.`), notice)
      check(`[${width}] daily cap: the chip says so and the server's estimate stays`, (await text(page, 'job-state')) === 'Waiting for the daily cap' && (await text(page, 'job-estimate')).includes('Expected to finish by'))
      await shot(page, '23-daily-cap', width)
      await context.close()
    }

    // The integration has no daily cap: the server answers null, and the settings say what is used.
    gate({ probesToday: 1384 })
    await setValidator(true, 0)
    {
      const full = await api('GET', `/api/emailValidation.job?workspace_id=${WS}&job_id=${runningId}`)
      check('the real server answers a null daily cap when the integration has none', full.validator.daily_cap == null, JSON.stringify(full.validator))
      const { context, page } = await newPage(browser, WIDTHS[0])
      await open(page, jobUrl(runningId), '[data-testid=job-settings]')
      check(`[${WIDTHS[0]}] with no cap the settings keep "used": Checks today 1,384 used, all imports together`, (await text(page, 'job-settings')).includes('Checks today 1,384 used, all imports together'), await text(page, 'job-settings'))
      await context.close()
    }
    await setValidator(true, 2000)

    // ===========================================================================================
    // Phase 3: the checker is switched off.
    // ===========================================================================================
    gate({ probesToday: 1384 })
    await setValidator(false)
    for (const width of WIDTHS) {
      const { context, page } = await newPage(browser, width)
      await open(page, jobUrl(runningId), '[data-testid=notice-validator-off]')
      const offJob = await apiJob(runningId)
      const notice = await text(page, 'notice-validator-off')
      check(`[${width}] validator off: says nothing is checked until it is back on, shows no estimate`, offJob.waiting_reason === 'validator_off' && notice.includes('Waiting: the validator is switched off') && (await page.getByTestId('job-estimate').count()) === 1 && !(await text(page, 'job-estimate')).includes('Expected to finish'), notice)
      await shot(page, '24-validator-off', width)
      await context.close()
    }

    // ===========================================================================================
    // Phase 4: the checker does not answer (a probe failed more recently than any worked).
    // ===========================================================================================
    await setValidator(true)
    gate({ probesToday: 1384, error: true })
    for (const width of WIDTHS) {
      const { context, page } = await newPage(browser, width)
      await open(page, jobUrl(runningId), '[data-testid=notice-validator-unreachable]')
      const downJob = await apiJob(runningId)
      const notice = await text(page, 'notice-validator-unreachable')
      check(`[${width}] validator not answering: says why, from the server, and what happens next`, downJob.waiting_reason === 'validator_unreachable' && notice.includes('Waiting: the validator is not answering') && notice.includes("The validator's address can't be reached.") && !notice.includes('Connection timed out') && notice.includes('The import goes on by itself as soon as the validator answers.'), notice)
      check(`[${width}] validator not answering: the server's own words wait behind Details`, ((await page.getByTestId('validator-details').textContent()) || '').includes('Connection timed out after 10 s'))
      check(`[${width}] validator not answering: the server sends no finish and no next start, and the page shows no time, never now`, downJob.eta?.finish_at == null && downJob.eta?.next_start_at == null && !(await text(page, 'job-estimate')).includes('Expected to finish') && !(await text(page, 'job-estimate')).includes('next check can start'), JSON.stringify({ f: downJob.eta?.finish_at, n: downJob.eta?.next_start_at }))
      await shot(page, '25-validator-unreachable', width)
      if (width === WIDTHS[0]) {
        await page.getByTestId('test-connection').click()
        await page.waitForSelector('.ant-message-notice', { timeout: 30000 })
        const toast = (await page.locator('.ant-message-notice').first().innerText()).replace(/\s+/g, ' ')
        check(`[${width}] Test connection runs the server's real test and says what it found (the endpoint cannot resolve)`, toast.length > 0 && !/answered/.test(toast) && !toast.includes('dial tcp'), toast)
        await shot(page, '25b-validator-unreachable-tested', width)
      }
      await context.close()
    }
    gate({ probesToday: 1384 })

    // ===========================================================================================
    // Phase 5: the real actions. Pause and resume through the server; a cancel of a job whose rows
    // are in the database (so the server's own recount of what it dropped is the one shown).
    // ===========================================================================================
    {
      const width = WIDTHS[0]
      const pauseId = seedJob({ name: 'pause-me.csv', state: 'running', startedMinutesAgo: 30, total: 900, counts: { waiting: 700, safe: 150, rejected: 50 }, rejects: { invalid: 50 } })
      const { context, page } = await newPage(browser, width)
      await open(page, jobUrl(pauseId), '[data-testid=job-page]')
      await page.getByTestId('pause-import').click()
      await page.waitForSelector('[data-testid=notice-paused]', { timeout: 20000 })
      check(`[${width}] Pause pauses the job on the real server and the page shows it`, (await apiJob(pauseId)).state === 'paused' && (await text(page, 'job-state')) === 'Paused')
      await shot(page, '27-paused-after-pause', width)
      await page.getByTestId('resume-import').click()
      await page.waitForSelector('[data-testid=pause-import]', { timeout: 20000 })
      check(`[${width}] Resume runs it again on the real server`, (await apiJob(pauseId)).state === 'running' && (await text(page, 'job-state')) !== 'Paused')
      await context.close()

      for (const w of WIDTHS) {
        // a fresh copy of the job per width: a cancel cannot be undone
        const id = seedJob({ name: `cancel-me-${w}.csv`, state: 'running', startedMinutesAgo: 20, total: 100, counts: { waiting: 40, safe: 55, risky: 5 } })
        seedRows(id, [
          ...Array.from({ length: 60 }, (_, i) => ({ email: addr(`cp${w}`, i + 1), state: 'passed', result: i < 55 ? 'safe' : 'risky', stage: 'probe', secondsAgo: 600 + i })),
          ...Array.from({ length: 40 }, (_, i) => ({ email: addr(`cw${w}`, i + 1), state: 'waiting', stage: 'rules' }))
        ])
        const { context: c2, page: p2 } = await newPage(browser, w)
        await open(p2, jobUrl(id), '[data-testid=job-page]')
        await p2.getByTestId('cancel-import').click()
        await p2.waitForSelector('[data-testid=cancel-confirm]')
        const dialog = await text(p2, 'cancel-confirm')
        check(`[${w}] cancel: the question counts the 60 added and the 40 not checked yet`, dialog.includes('(60) stays there') && dialog.includes('(40) are never checked'), dialog)
        await p2.getByTestId('confirm-cancel').click()
        await p2.waitForSelector('[data-testid=job-state]:has-text("Cancelled")', { timeout: 20000 })
        const after = await apiJob(id)
        check(`[${w}] cancel: the real server ended the job, kept the 60 added and dropped the 40 it had not checked`, after.state === 'cancelled' && after.counts.cancelled === 40 && after.counts.inserted === 60, JSON.stringify(after.counts))
        check(`[${w}] cancel: the page shows the cancelled job (60 added, 40 never checked), with focus on its title`, (await text(p2, 'stat-cancelled')).includes('40') && (await p2.evaluate(() => document.activeElement?.getAttribute('data-testid'))) === 'job-title')
        await shot(p2, '28-cancelled-after-cancel', w)
        await c2.close()
      }
    }

    // ===========================================================================================
    // The way in and the way back. Last, because the history's chip asks the server about the
    // checker, which the server then remembers for a while.
    // ===========================================================================================
    {
      const { context, page } = await newPage(browser, WIDTHS[0])
      await open(page, `${BASE}/console/workspace/${WS}/contacts/import`, '[data-testid=imports-tab]')
      await page.waitForSelector('[data-testid=imports-table]')
      const link = page.getByTestId('job-link').filter({ hasText: 'cold-batch-3.csv' })
      check('the history lists the file name of each import as a link to its page', (await link.getAttribute('href'))?.endsWith(`/contacts/import/jobs/${finishedId}`) === true, String(await link.getAttribute('href')))
      await link.click()
      await page.waitForSelector('[data-testid=job-page]')
      check('a click on a job in the history opens its page', page.url().endsWith(`/jobs/${finishedId}`), page.url())
      await page.getByTestId('back-to-imports').click()
      await page.waitForSelector('[data-testid=imports-tab]')
      check('the way back from the page leads to the history', page.url().endsWith('/contacts/import'), page.url())
      await context.close()
    }

    // The start page leads here: "Open that import", in the notice of a file the server already holds, opens the
    // page of that import (a cold Start cannot be pressed in this run: no checker is connected).
    {
      const emails = Array.from({ length: 5 }, (_, i) => addr('opn', i + 1))
      const staged = (
        await api('POST', '/api/contacts.import', {
          workspace_id: WS,
          email_check: 'verified',
          verified_name: 'open-that-import.csv',
          subscribe_to_lists: ['qacold'],
          import_all_anyway: true,
          contacts: emails.map((email) => ({ email }))
        })
      ).verified
      const { context, page } = await newPage(browser, WIDTHS[0])
      await open(page, `${BASE}/console/workspace/${WS}/contacts/import/new`, '[data-testid=new-import-page]')
      await page.setInputFiles('input[type=file]', { name: 'the-same-again.csv', mimeType: 'text/csv', buffer: Buffer.from(['email', ...emails].join('\n')) })
      await page.waitForSelector('[data-testid=notice-same-file]', { timeout: 20000 })
      await page.getByTestId('notice-same-file').getByRole('button', { name: 'Open that import' }).click()
      await page.waitForSelector('[data-testid=job-page]', { timeout: 20000 })
      check('"Open that import" opens the page of that import, not the history', page.url().endsWith(`/contacts/import/jobs/${staged.job_id}`) && (await text(page, 'job-title')) === 'open-that-import.csv', page.url())
      await context.close()
    }
  } finally {
    await browser.close()
  }

  const failed = results.filter((r) => !r.ok)
  fs.writeFileSync(path.join(OUT, 'results-job.json'), JSON.stringify(results, null, 2))
  console.log(`\n${results.length - failed.length} passed, ${failed.length} failed`)
  if (failed.length) process.exitCode = 1
}

main().catch((error) => {
  console.error(error)
  process.exit(2)
})
