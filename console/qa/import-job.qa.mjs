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
async function raw(method, pathname, body, base = BASE, as = token) {
  const response = await fetch(base + pathname, {
    method,
    headers: {
      'Content-Type': 'application/json',
      ...(as && base === BASE ? { Authorization: `Bearer ${as}` } : {})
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

/** Signs in as an email through the real sign-in and the mailbox (Mailpit); returns the token. */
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

async function signIn() {
  token = await signInAs(ROOT)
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
async function setValidator(enabled, cap = 2000, extra = {}) {
  const workspace = (await api('GET', `/api/workspaces.get?id=${WS}`)).workspace
  const existing = (workspace.integrations || []).find((i) => i.type === 'email_validation')
  const settings = {
    endpoint_url: 'https://validator.invalid',
    access_client_id: 'qa-client-id.access',
    access_client_secret: 'qa-placeholder-secret',
    enabled,
    pace_per_minute: 4,
    daily_cap: cap,
    unknown_retry_minutes: 30,
    ...extra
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
function seedJob({ name, kind = 'upload', state = 'running', startedMinutesAgo = 60, endedMinutesAgo, total, counts = {}, rejects = {}, lists = ['qacold'], by = 'adrian@example.test', pending }) {
  const c = { staged: 0, waiting: 0, retry: 0, approved: 0, safe: 0, risky: 0, skipped: 0, notChecked: 0, alreadyInCrm: 0, suppressed: 0, rejected: 0, cancelled: 0, ...counts }
  const ended = endedMinutesAgo === undefined ? 'NULL' : `now() - interval '${endedMinutesAgo} minutes'`
  // What is still to decide, per provider group (the ETA reads it): all of it "other" unless the caller says.
  const undecided = c.staged + c.waiting + c.retry
  const groups = pending ?? (undecided > 0 ? { other: undecided } : {})
  return sql(`
    INSERT INTO email_validation_jobs (kind, name, list_ids, state, created_by, created_at, updated_at, finished_at, total,
      n_staged, n_waiting, n_retry, n_approved, n_passed_safe, n_passed_risky, n_skipped, n_not_checked, n_already_in_crm, n_suppressed,
      n_rejected, n_cancelled, rejects, pending_groups)
    VALUES (${lit(kind)}, ${lit(name)}, ARRAY[${lists.map(lit).join(',')}]::text[], ${lit(state)}, ${lit(by)},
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
        }, ${r.attempts ?? 0}, ${r.retryInMinutes === undefined ? 'NULL' : `now() + interval '${r.retryInMinutes} minutes'`}, ${lit(r.group || 'other')})`
    )
    .join(',\n')
  sql(`INSERT INTO email_validation_rows (job_id, row_number, email, state, result, reason_code, reason, suggestion, stage, checked_at, attempts, retry_at, provider_group) VALUES ${values};`)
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
  await sleep(options.settle ?? 600)
  if (interCss) {
    await page.addStyleTag({ content: interCss })
    await page.evaluate(() => document.fonts.ready)
  }
  if (width <= 480) await noSidewaysScroll(page, name, width)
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

async function newPage(browser, width, as = token) {
  // The browser is in another zone than the workspace (Brisbane) on purpose: a time that follows
  // the browser would show.
  const context = await browser.newContext({
    viewport: { width, height: HEIGHT },
    timezoneId: 'Europe/Malta',
    locale: 'en-US',
    acceptDownloads: true
  })
  await context.addInitScript((t) => localStorage.setItem('auth_token', t), as)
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

// ---------------------------------------------------------------------------------------------
// The final server round: the Microsoft stop (both windows), who may start it again, the waiting reasons of
// the last round, the providers whose answers are not trusted for now, the newer reject reasons. The state of the
// stop, the holds and the brakes is written to the gate's own row (email_validation_state), as the worker would
// have left it; everything else is real: the server, its answers, its restart endpoint, its permission check.
// ---------------------------------------------------------------------------------------------
function sysSql(text) {
  return execSync('psql -X -q -t -A -v ON_ERROR_STOP=1 -d notifuse_system', { input: text, encoding: 'utf8', env: process.env, stdio: ['pipe', 'pipe', 'inherit'] }).trim()
}

/** A user of the workspace with a role; the sign-in then really sends the code to the mailbox. */
function seedMember(email, role, permissions = {}) {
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

/** The Microsoft lane stopped by one window, with both windows' counts, as RecordLaneCheck leaves them. */
function stopLane({ window, a, b, minutesAgo = 90 }) {
  const [silent, of] = window === 'a' ? a : b
  sql(`
    UPDATE email_validation_state SET web_stopped = TRUE, web_stopped_at = now() - interval '${minutesAgo} minutes',
      web_stopped_silent = ${silent}, web_stopped_of = ${of}, web_stopped_window = ${lit(window)},
      web_a_silent = ${a[0]}, web_a_of = ${a[1]}, web_b_silent = ${b[0]}, web_b_of = ${b[1]},
      web_restarted_at = NULL, web_restarted_by = NULL, web_restart_reason = NULL WHERE id = 1;`)
}
function clearLane() {
  sql(`
    UPDATE email_validation_state SET web_stopped = FALSE, web_stopped_at = NULL, web_stopped_silent = 0, web_stopped_of = 0, web_stopped_window = NULL,
      web_a_silent = 0, web_a_of = 0, web_b_silent = 0, web_b_of = 0, web_restarted_at = NULL, web_restarted_by = NULL, web_restart_reason = NULL WHERE id = 1;`)
}
function setHold({ ipListed = false, controlFailed = false } = {}) {
  sql(`
    UPDATE email_validation_state SET ip_listed_at = ${ipListed ? 'now()' : 'NULL'},
      canary_ok = ${controlFailed ? 'FALSE' : 'NULL'}, canary_at = ${controlFailed ? `now() - interval '1 minute'` : 'NULL'} WHERE id = 1;`)
}
function setBrakes(brakes) {
  sql(`UPDATE email_validation_state SET brakes = ${lit(JSON.stringify(brakes))}::jsonb WHERE id = 1;`)
}
function setBlocked(reason) {
  sql(`UPDATE email_validation_state SET blocked_reason = ${reason ? lit(reason) : 'NULL'}, blocked_at = ${reason ? 'now()' : 'NULL'} WHERE id = 1;`)
}

const statusOf = async (id, as = token) => {
  if (process.env.QA_SERVED !== '1') alone(id)
  return (await raw('GET', `/api/emailValidation.job?workspace_id=${WS}&job_id=${id}`, undefined, BASE, as)).json
}
const restartAs = (reason, as = token) => raw('POST', '/api/emailValidation.restartMicrosoftLane', { workspace_id: WS, reason }, BASE, as)
const REASON = 'Microsoft answers again, checked by hand'
const focusedId = (page) => page.evaluate(() => document.activeElement?.getAttribute('data-testid'))
/** Opens the page of one of the round's jobs, with every other running job set aside. */
const openAlone = (page, id, ready) => {
  alone(id)
  return open(page, jobUrl(id), ready)
}

/** The jobs the final round set aside (paused) so that the one it looks at is not queued behind the others (first in, first out). */
const parked = new Set()
const roundJobs = new Set()
function alone(id) {
  roundJobs.add(id)
  const others = sql(`SELECT id FROM email_validation_jobs WHERE state = 'running' AND id <> ${lit(id)};`).split('\n').map((l) => l.trim()).filter(Boolean)
  for (const other of others) parked.add(other)
  if (others.length) sql(`UPDATE email_validation_jobs SET state = 'paused' WHERE id IN (${others.map(lit).join(',')});`)
  sql(`UPDATE email_validation_jobs SET state = 'running' WHERE id = ${lit(id)} AND state = 'paused';`)
}

async function finalRound(browser) {
  console.log('== the final server round')
  // The Microsoft group asked by the browser lane: only then does a Microsoft address wait on the lane that can stop.
  await setValidator(true, 2000, { web_stop_max: 5, web_stop_outlook_max: 15, groups: { microsoft: { method: 'browser' } } })
  gate({ probesToday: 1384 })
  clearLane()
  setHold()
  setBrakes({})

  const ownerId = seedMember('qa+owner2@example.test', 'owner')
  const memberId = seedMember('qa+member@example.test', 'member', { contacts: { read: true, write: false }, lists: { read: true, write: false } })
  const ownerToken = await signInAs('qa+owner2@example.test')
  const memberToken = await signInAs('qa+member@example.test')
  check('two more people are in the workspace: an owner by membership and a member who may read contacts', Boolean(ownerId && memberId && ownerToken && memberToken))

  const msJob = (name, extra = {}) =>
    seedJob({ name, state: 'running', startedMinutesAgo: 40, total: 2000, counts: { waiting: 1640, safe: 300, rejected: 60 }, rejects: { invalid: 40, syntax: 20 }, pending: { microsoft: 840, gmail: 800 }, ...extra })

  // ---- the stop by window B (outlook.com alone): the server's own answer first -------------------------------
  const jobB = msJob('ms-outlook-stop.csv')
  stopLane({ window: 'b', a: [1, 30], b: [16, 30] })
  const answerB = await statusOf(jobB)
  const laneB = answerB.validator.microsoft_lane
  console.log(`the server's microsoft_lane (window B): ${JSON.stringify(laneB)}`)
  console.log(`the server's eta (window B): ${JSON.stringify(answerB.job.eta)} waiting_reason=${answerB.job.waiting_reason || ''}`)
  check('the real server says the lane is stopped by window_b, with both windows and their limits', laneB?.stopped === true && laneB.stopped_by === 'window_b' && laneB.window_b?.silent === 16 && laneB.window_b?.of === 30 && laneB.window_b?.max === 15 && laneB.window_a?.silent === 1 && laneB.window_a?.max === 5, JSON.stringify(laneB))
  check('the real server says the job still runs for the other providers: no waiting reason, 840 Microsoft people pending, a finish time', !answerB.job.waiting_reason && answerB.job.eta?.pending_by_group?.microsoft === 840 && Boolean(answerB.job.eta?.finish_at), `${answerB.job.waiting_reason || ''} ${JSON.stringify(answerB.job.eta?.pending_by_group)}`)
  check('the real server answers brakes as an empty list when none holds', Array.isArray(answerB.validator.brakes) && answerB.validator.brakes.length === 0, JSON.stringify(answerB.validator.brakes))

  const sinceB = dayAndClock(laneB.since)
  for (const width of WIDTHS) {
    const { context, page, pageErrors } = await newPage(browser, width)
    await openAlone(page, jobB, '[data-testid=notice-microsoft-stopped]')
    const notice = await text(page, 'notice-microsoft-stopped')
    check(`[${width}] window B: the notice names outlook.com with its count and its limit, and not the other group`, notice.includes('16 of the last 30 checks at outlook.com got no answer (the limit is 15).') && !notice.includes('other Microsoft domains') && !notice.includes('the limit is 5'), notice)
    check(`[${width}] window B: since when, on the workspace clock (${sinceB}), how many wait, the other providers go on, nobody is lost`, notice.includes(`The Microsoft checks stopped themselves on ${sinceB} (${ZONE}).`) && notice.includes('840 people of this import are waiting for Microsoft.') && notice.includes('The other providers go on.') && notice.includes('Nobody is lost or rejected because of this.'), notice)
    check(`[${width}] window B: the server's English sentence is not on the page`, !(await page.getByTestId('job-page').innerText()).includes('16 of the last 30 checks got no answer'))
    check(`[${width}] window B: the job still reads Running, and its finish time says it is for the other providers`, (await text(page, 'job-state')) === 'Running' && (await text(page, 'job-estimate')).includes(`Expected to finish by ${dayAndClock(answerB.job.eta.finish_at)} (${ZONE}) for the other providers.`), await text(page, 'job-estimate'))
    check(`[${width}] window B: the platform admin, an owner of every workspace, is offered the button`, (await page.getByTestId('restart-microsoft').count()) === 1)
    await shot(page, '30-ms-stop-outlook', width)
    check(`[${width}] window B: no script error on the page`, pageErrors.length === 0, pageErrors.join(' | '))
    await context.close()
  }

  // ---- the stop by window A (every other Microsoft domain) ---------------------------------------------------
  const jobA = msJob('ms-others-stop.csv')
  stopLane({ window: 'a', a: [6, 30], b: [2, 30] })
  const answerA = await statusOf(jobA)
  check('the real server says the lane is stopped by window_a, with its own count and limit', answerA.validator.microsoft_lane?.stopped_by === 'window_a' && answerA.validator.microsoft_lane.window_a?.silent === 6 && answerA.validator.microsoft_lane.window_a?.max === 5, JSON.stringify(answerA.validator.microsoft_lane))
  for (const width of WIDTHS) {
    const { context, page } = await newPage(browser, width)
    await openAlone(page, jobA, '[data-testid=notice-microsoft-stopped]')
    const notice = await text(page, 'notice-microsoft-stopped')
    check(`[${width}] window A: the notice names the other Microsoft domains with their count and limit, and not outlook.com`, notice.includes('6 of the last 30 checks at the other Microsoft domains got no answer (the limit is 5).') && !notice.includes('outlook.com') && !notice.includes('the limit is 15'), notice)
    await shot(page, '31-ms-stop-others', width)
    await context.close()
  }

  // ---- only Microsoft left: the job waits, and says why, with no time ----------------------------------------
  const jobOnly = seedJob({ name: 'ms-only.csv', state: 'running', startedMinutesAgo: 40, total: 900, counts: { waiting: 700, safe: 150, rejected: 50 }, rejects: { invalid: 50 }, pending: { microsoft: 700 } })
  const answerOnly = await statusOf(jobOnly)
  console.log(`the server's answer when only Microsoft is left: waiting_reason=${answerOnly.job.waiting_reason} eta=${JSON.stringify(answerOnly.job.eta)}`)
  check('the real server says waiting_reason microsoft_stopped and gives no finish and no next start when only Microsoft is left', answerOnly.job.waiting_reason === 'microsoft_stopped' && answerOnly.job.eta?.finish_at == null && answerOnly.job.eta?.next_start_at == null, JSON.stringify({ r: answerOnly.job.waiting_reason, f: answerOnly.job.eta?.finish_at, n: answerOnly.job.eta?.next_start_at }))
  for (const width of WIDTHS) {
    const { context, page } = await newPage(browser, width)
    await openAlone(page, jobOnly, '[data-testid=notice-microsoft-stopped]')
    const notice = await text(page, 'notice-microsoft-stopped')
    check(`[${width}] only Microsoft left: the chip says so, the notice says the import waits, there is one notice and no time`, (await text(page, 'job-state')) === 'Waiting: Microsoft stopped' && notice.includes("Everything left to check is Microsoft's, so the import waits.") && !notice.includes('The other providers go on.') && (await page.getByTestId('notice-waiting').count()) === 0 && !(await text(page, 'job-estimate')).includes('Expected to finish'), notice)
    await shot(page, '32-ms-only-left', width)
    await context.close()
  }
  // the same words for a check
  const jobCheck = seedJob({ name: 'a-check-of-a-list', kind: 'check', state: 'running', startedMinutesAgo: 15, total: 300, counts: { waiting: 250, safe: 40, rejected: 10 }, rejects: { invalid: 10 }, pending: { microsoft: 250 } })
  {
    const { context, page } = await newPage(browser, WIDTHS[0])
    await openAlone(page, jobCheck, '[data-testid=notice-microsoft-stopped]')
    const notice = await text(page, 'notice-microsoft-stopped')
    check(`[${WIDTHS[0]}] a check says "check", not "import", in the stop`, notice.includes('250 people of this check are waiting for Microsoft.') && notice.includes('so the check waits.') && !notice.includes('import'), notice)
    await context.close()
  }

  // ---- who may start it again: the real endpoint, and the page for each kind of person ----------------------
  check('the real endpoint refuses a member who is not an owner (403)', (await restartAs(REASON, memberToken)).status === 403)
  check('the real endpoint refuses a reason under ten characters from an owner (400)', (await restartAs('too short', token)).status === 400 && (await restartAs('       ', ownerToken)).status === 400)
  const keyAnswer = await raw('POST', '/api/workspaces.createAPIKey', { workspace_id: WS, email_prefix: `qa-key-${Date.now()}` })
  const apiKeyToken = keyAnswer.json.token
  if (apiKeyToken) {
    const refused = await restartAs(REASON, apiKeyToken)
    check('the real endpoint refuses an API key, whatever its permissions (403)', refused.status === 403, `${refused.status} ${JSON.stringify(refused.json)}`)
  } else {
    console.log(`NOTE no API key could be made here: ${keyAnswer.status} ${JSON.stringify(keyAnswer.json).slice(0, 160)}`)
  }
  check('the stop is still there after the refusals', (await statusOf(jobB)).validator.microsoft_lane?.stopped === true)

  stopLane({ window: 'b', a: [1, 30], b: [16, 30] })
  for (const width of WIDTHS) {
    const { context, page } = await newPage(browser, width, memberToken)
    await openAlone(page, jobB, '[data-testid=notice-microsoft-stopped]')
    await page.waitForSelector('[data-testid=job-title]')
    await sleep(1200)
    const notice = await text(page, 'notice-microsoft-stopped')
    check(`[${width}] a member who is not an owner reads that an owner starts them again, and has no button`, (await page.getByTestId('restart-microsoft').count()) === 0 && notice.includes('The checks stay stopped until a workspace owner starts them again.') && notice.includes('16 of the last 30 checks at outlook.com'), notice)
    await shot(page, '33-ms-stop-member', width)
    await context.close()
  }
  {
    const { context, page } = await newPage(browser, WIDTHS[0], ownerToken)
    await openAlone(page, jobB, '[data-testid=notice-microsoft-stopped]')
    await page.waitForSelector('[data-testid=restart-microsoft]', { timeout: 15000 })
    check(`[${WIDTHS[0]}] an owner by membership (not the platform admin) is offered the button`, (await page.getByTestId('restart-microsoft').count()) === 1)
    await context.close()
  }

  // ---- the owner starts them again: the question, the real request, the quiet line ---------------------------
  for (const width of WIDTHS) {
    stopLane({ window: 'b', a: [1, 30], b: [16, 30] })
    const { context, page } = await newPage(browser, width)
    await openAlone(page, jobB, '[data-testid=restart-microsoft]')
    const trigger = page.getByTestId('restart-microsoft')
    await trigger.focus()
    await page.keyboard.press('Enter')
    await page.waitForSelector('[data-testid=restart-panel]')
    check(`[${width}] the question opens with focus in the reason field`, (await focusedId(page)) === 'restart-reason' && (await trigger.getAttribute('aria-expanded')) === 'true')
    const panel = await text(page, 'restart-panel')
    check(`[${width}] the question says what happens and asks for the reason`, panel.includes('Start the Microsoft checks again?') && panel.includes('The checks go on from where they stopped. If Microsoft still does not answer, they stop again.') && panel.includes('Why are you starting them again?') && panel.includes('At least 10 characters. It is kept with the stop. 0 so far.'), panel)
    check(`[${width}] with no reason the confirm button is disabled`, await page.getByTestId('restart-confirm').isDisabled())
    await page.getByTestId('restart-reason').fill('too short')
    check(`[${width}] with nine characters it is still disabled and the count says nine`, (await page.getByTestId('restart-confirm').isDisabled()) && (await text(page, 'restart-hint')).includes('9 so far.'))
    await shot(page, '34-ms-restart-question', width)
    await page.keyboard.press('Escape')
    await page.waitForSelector('[data-testid=restart-panel]', { state: 'detached' })
    check(`[${width}] Escape closes the question and puts focus back on the button`, (await focusedId(page)) === 'restart-microsoft')
    check(`[${width}] asking did not start anything`, (await statusOf(jobB)).validator.microsoft_lane?.stopped === true)

    await trigger.click()
    await page.getByTestId('restart-reason').fill(`  ${REASON}  `)
    check(`[${width}] with a real reason it is enabled`, await page.getByTestId('restart-confirm').isEnabled())
    const restartCalls = []
    page.on('request', (r) => r.url().includes('restartMicrosoftLane') && restartCalls.push(r.postData()))
    await page.getByTestId('restart-confirm').dblclick()
    await page.waitForSelector('[data-testid=microsoft-restarted]', { timeout: 30000 })
    check(`[${width}] a double click sent one request, with the trimmed reason`, restartCalls.length === 1 && JSON.parse(restartCalls[0]).reason === REASON && JSON.parse(restartCalls[0]).workspace_id === WS, JSON.stringify(restartCalls))
    const after = (await statusOf(jobB)).validator.microsoft_lane
    check(`[${width}] the real server started it again and kept who, when and why`, after?.stopped === false && after.restarted_by === ROOT && after.restart_reason === REASON && Boolean(after.restarted_at) && after.window_a?.silent === 0 && after.window_b?.silent === 0, JSON.stringify(after))
    const line = await text(page, 'microsoft-restarted')
    check(`[${width}] one quiet line says by whom (the name before the @), when on the workspace clock, and why`, line === `The Microsoft checks were started again by ${ROOT.split('@')[0]} on ${dayAndClock(after.restarted_at)} (${ZONE}). Reason given: ${REASON}`, line)
    check(`[${width}] the notice and the button are gone, and focus is on the line`, (await page.getByTestId('notice-microsoft-stopped').count()) === 0 && (await page.getByTestId('restart-microsoft').count()) === 0 && (await focusedId(page)) === 'microsoft-restarted')
    check(`[${width}] the estimate no longer says "for the other providers"`, !(await text(page, 'job-estimate')).includes('for the other providers'))
    await shot(page, '35-ms-restarted', width)
    await context.close()
  }
  const second = await restartAs(REASON, token)
  check('the real endpoint answers 409 when the lane is not stopped', second.status === 409, `${second.status} ${JSON.stringify(second.json)}`)

  // ---- somebody else starts it first: the page reads the job again and says so --------------------------------
  {
    stopLane({ window: 'a', a: [6, 30], b: [2, 30] })
    const { context, page } = await newPage(browser, WIDTHS[0])
    await openAlone(page, jobA, '[data-testid=restart-microsoft]')
    await page.getByTestId('restart-microsoft').click()
    await page.getByTestId('restart-reason').fill('Tony started them from his phone')
    // the race: another owner's request lands between the page's read and this click
    const other = await restartAs('Started by the other owner first', ownerToken)
    check('the other owner started it first through the real endpoint', other.status === 200, `${other.status}`)
    await page.getByTestId('restart-confirm').click()
    await page.waitForSelector('[data-testid=microsoft-restarted]', { timeout: 30000 })
    const line = await text(page, 'microsoft-restarted')
    check('a 409 closes the question, the page reads who started it, and says so', line.includes('started again by qa+owner2') && line.includes('Started by the other owner first') && (await page.getByTestId('restart-panel').count()) === 0, line)
    await context.close()
  }
  clearLane()

  // ---- the waiting reasons of the last round -------------------------------------------------------------------
  const plain = (name, extra = {}) => seedJob({ name, state: 'running', startedMinutesAgo: 30, total: 1000, counts: { waiting: 600, safe: 350, rejected: 50 }, rejects: { invalid: 50 }, ...extra })
  async function historyChip(name, chip) {
    const { context, page } = await newPage(browser, WIDTHS[0])
    // The history asks for the validator's status, which makes the server probe the checker and remember it for a while:
    // here the request never leaves the page.
    await page.route('**/api/emailValidation.status*', (route) => route.abort())
    await open(page, `${BASE}/console/workspace/${WS}/contacts/import`, '[data-testid=imports-table]')
    const row = page.locator('[data-testid=imports-table] tbody tr', { hasText: name })
    await row.first().waitFor({ timeout: 20000 })
    const rowText = ((await row.first().innerText()) || '').replace(/\s+/g, ' ')
    check(`the history says "${chip}" for ${name}`, rowText.includes(chip), rowText)
    await context.close()
  }

  // probe_ip_listed
  const listed = plain('reason-listed.csv')
  setHold({ ipListed: true })
  const listedAnswer = await statusOf(listed)
  check('the real server says probe_ip_listed in the job and in the validator hold, with no finish time', listedAnswer.job.waiting_reason === 'probe_ip_listed' && listedAnswer.validator.hold === 'probe_ip_listed' && listedAnswer.job.eta?.finish_at == null, JSON.stringify({ r: listedAnswer.job.waiting_reason, h: listedAnswer.validator.hold, f: listedAnswer.job.eta?.finish_at }))
  for (const width of WIDTHS) {
    const { context, page } = await newPage(browser, width)
    await openAlone(page, listed, '[data-testid=notice-probe-ip-listed]')
    const notice = await text(page, 'notice-probe-ip-listed')
    check(`[${width}] block list: the notice says nothing new is asked, and that nobody is rejected`, notice.includes("Waiting: the validator's server is on a block list") && notice.includes('nothing new is asked while it stays there') && notice.includes('Nobody is rejected because of it.') && (await text(page, 'job-state')) === 'Waiting: validator on a block list', notice)
    await shot(page, '36-probe-ip-listed', width)
    await context.close()
  }
  await historyChip('reason-listed.csv', 'Waiting: validator on a block list')
  setHold()

  // control_inbox_failed
  const control = plain('reason-control.csv')
  setHold({ controlFailed: true })
  const controlAnswer = await statusOf(control)
  check('the real server says control_inbox_failed, with the time the control inbox is tried again', controlAnswer.job.waiting_reason === 'control_inbox_failed' && controlAnswer.validator.hold === 'control_inbox_failed' && Boolean(controlAnswer.validator.hold_until), JSON.stringify({ r: controlAnswer.job.waiting_reason, h: controlAnswer.validator.hold, u: controlAnswer.validator.hold_until }))
  for (const width of WIDTHS) {
    const { context, page } = await newPage(browser, width)
    await openAlone(page, control, '[data-testid=notice-control-inbox-failed]')
    const notice = await text(page, 'notice-control-inbox-failed')
    check(`[${width}] control inbox: the notice says our own test address failed and when it is tried again (the server's ${dayAndClock(controlAnswer.validator.hold_until)})`, notice.includes('Waiting: the validator failed our own test address') && notice.includes(`It is tried again at ${dayAndClock(controlAnswer.validator.hold_until)} (${ZONE}).`) && (await text(page, 'job-state')) === 'Waiting: validator test failed', notice)
    await shot(page, '37-control-inbox-failed', width)
    await context.close()
  }
  await historyChip('reason-control.csv', 'Waiting: validator test failed')
  setHold()

  // waiting_for_retry: every address left waits for its time
  const retry = seedJob({ name: 'reason-retry.csv', state: 'running', startedMinutesAgo: 30, total: 400, counts: { waiting: 30, safe: 330, rejected: 40 }, rejects: { invalid: 40 }, pending: { other: 30 } })
  seedRows(retry, Array.from({ length: 30 }, (_, i) => ({ email: addr('rty', i + 1), state: 'waiting', stage: 'probe', attempts: 1, retryInMinutes: 90 + i })))
  const retryAnswer = await statusOf(retry)
  check('the real server says waiting_for_retry, with the time of the first address that is due', retryAnswer.job.waiting_reason === 'waiting_for_retry' && Boolean(retryAnswer.job.eta?.next_start_at), JSON.stringify({ r: retryAnswer.job.waiting_reason, n: retryAnswer.job.eta?.next_start_at }))
  for (const width of WIDTHS) {
    const { context, page } = await newPage(browser, width)
    await openAlone(page, retry, '[data-testid=notice-waiting-for-retry]')
    const notice = await text(page, 'notice-waiting-for-retry')
    const next = dayAndClock(retryAnswer.job.eta.next_start_at)
    check(`[${width}] waiting for a retry: the notice says every address left waits for its turn, and when the server says (${next})`, notice.includes('Waiting for the next try') && notice.includes('a second try, or an answer we doubted and ask again later. Nothing is lost.') && notice.includes(`The next one is asked at ${next} (${ZONE}).`) && (await text(page, 'job-state')) === 'Waiting for the next try' && !(await text(page, 'job-estimate')).includes('The next check can start'), notice)
    await shot(page, '38-waiting-for-retry', width)
    await context.close()
  }
  await historyChip('reason-retry.csv', 'Waiting for the next try')
  // microsoft_stopped in the history
  stopLane({ window: 'b', a: [1, 30], b: [16, 30] })
  alone(jobOnly)
  await historyChip('ms-only.csv', 'Waiting: Microsoft stopped')
  clearLane()

  // the validator stopped on purpose: the server's `blocked`, which its contract does not name
  const blockedJob = plain('reason-blocked.csv')
  setBlocked('the probe answered by a verification method that was not chosen; run Test connection to clear this')
  const blockedAnswer = await statusOf(blockedJob)
  console.log(`the server's answer while the worker is blocked: waiting_reason=${blockedAnswer.job.waiting_reason} validator=${JSON.stringify(blockedAnswer.validator)}`)
  {
    const { context, page } = await newPage(browser, WIDTHS[0])
    await openAlone(page, blockedJob, '[data-testid=notice-validator-unreachable]')
    const notice = await text(page, 'notice-validator-unreachable')
    check(`[${WIDTHS[0]}] a worker that stopped on purpose is told as that, with the server's words behind Details`, blockedAnswer.validator.blocked !== undefined && notice.includes('The validator answered by a method other than the one chosen in its settings.') && notice.includes('Nothing is asked until a test of the connection passes.') && ((await page.getByTestId('validator-details').textContent()) || '').includes('run Test connection to clear this'), notice)
    await shot(page, '39-validator-blocked', WIDTHS[0])
    await context.close()
  }
  setBlocked(null)

  // ---- providers whose answers are not trusted for now -------------------------------------------------
  const brakeJob = plain('brakes.csv')
  const since = new Date(Date.now() - 45 * 60 * 1000).toISOString()
  setBrakes({ gmail: { invalid: 21, of: 50, since }, other: { invalid: 9, of: 20, since } })
  const brakeAnswer = await statusOf(brakeJob)
  check('the real server answers brakes, one entry per provider group, in the order of the groups', JSON.stringify(brakeAnswer.validator.brakes?.map((b) => [b.provider_group, b.invalid, b.of])) === JSON.stringify([['gmail', 21, 50], ['other', 9, 20]]), JSON.stringify(brakeAnswer.validator.brakes))
  for (const width of WIDTHS) {
    const { context, page } = await newPage(browser, width)
    await openAlone(page, brakeJob, '[data-testid=notice-brakes]')
    const notice = await text(page, 'notice-brakes')
    check(`[${width}] brakes: one notice names each provider with its own count and since when`, notice.includes('Some answers are not trusted for now') && notice.includes(`21 of the last 50 Gmail answers said invalid. We have not trusted them since ${dayAndClock(since)} (${ZONE}).`) && notice.includes('9 of the last 20 answers for other providers said invalid.') && notice.includes("so we don't trust them now: these addresses are asked again later, and nobody is rejected on them alone."), notice)
    check(`[${width}] brakes: the job keeps running`, (await text(page, 'job-state')) === 'Running')
    await shot(page, '40-brakes', width)
    await context.close()
  }
  setBrakes({})
  {
    const { context, page } = await newPage(browser, WIDTHS[0])
    await openAlone(page, brakeJob, '[data-testid=job-page]')
    await sleep(800)
    check('with no brake that holds there is no notice', (await page.getByTestId('notice-brakes').count()) === 0)
    await context.close()
  }

  // ---- the three newer reasons an address is rejected ---------------------------------------------------------
  const rejJob = seedJob({
    name: 'newer-rejects.csv',
    state: 'running',
    startedMinutesAgo: 50,
    total: 500,
    counts: { waiting: 100, safe: 300, rejected: 100 },
    rejects: { no_answer: 30, insert_failed: 2, in_doubt: 12, invalid: 56 }
  })
  seedRows(rejJob, [
    { email: addr('rej', 1), state: 'rejected', code: 'no_answer', reason: 'The checker gave no answer about this address, twice', stage: 'probe', secondsAgo: 5 },
    { email: addr('rej', 2), state: 'rejected', code: 'insert_failed', reason: 'The CRM refused this contact: a value is too long', stage: 'probe', secondsAgo: 6 },
    { email: addr('rej', 3), state: 'rejected', code: 'in_doubt', reason: "The checker said this mailbox doesn't exist, but too many of its answers did, so we couldn't confirm it", stage: 'probe', secondsAgo: 7 },
    { email: addr('rej', 4), state: 'passed', result: 'safe', stage: 'probe', secondsAgo: 8 }
  ])
  for (const width of WIDTHS) {
    const { context, page } = await newPage(browser, width)
    await openAlone(page, rejJob, '[data-testid=rejects-by-reason]')
    const rejects = await text(page, 'rejects-by-reason')
    check(`[${width}] rejects by reason words the three newer reasons`, rejects.includes('The mailbox does not exist 56') && rejects.includes('No answer, asked twice 30') && rejects.includes('The CRM could not save this contact 2') && rejects.includes('The validator said invalid, but we could not confirm it can be uploaded again 12'), rejects)
    if (width >= 768) {
      const feedText = (await page.locator('[data-testid=feed-table] tbody').innerText()).replace(/\s+/g, ' ')
      check(`[${width}] the live feed words them too, in our words and not the server's`, feedText.includes('No answer, asked twice') && feedText.includes('The CRM could not save this contact') && feedText.includes('The validator said invalid, but we could not confirm it') && !feedText.includes("so we couldn't confirm it"), feedText.slice(0, 300))
    }
    await shot(page, '41-newer-rejects', width)
    await context.close()
  }
  // the report of a finished one holds the same codes, and the rejected-only file is what the page offers
  const rejDone = seedJob({
    name: 'newer-rejects-done.csv',
    state: 'finished',
    startedMinutesAgo: 200,
    endedMinutesAgo: 100,
    total: 100,
    counts: { safe: 80, rejected: 20 },
    rejects: { no_answer: 8, insert_failed: 2, in_doubt: 10 }
  })
  seedRows(rejDone, [
    { email: addr('red', 1), state: 'rejected', code: 'no_answer', reason: 'The checker gave no answer about this address, twice', stage: 'probe', secondsAgo: 3000 },
    { email: addr('red', 2), state: 'rejected', code: 'in_doubt', reason: 'in doubt', stage: 'probe', secondsAgo: 3100 },
    { email: addr('red', 3), state: 'rejected', code: 'insert_failed', reason: 'refused', stage: 'probe', secondsAgo: 3200 },
    { email: addr('red', 4), state: 'passed', result: 'safe', stage: 'probe', secondsAgo: 3300 }
  ])
  const reportOnly = await raw('GET', `/api/emailValidation.jobReport?workspace_id=${WS}&job_id=${rejDone}&only=rejected`)
  check('the real server puts the three newer codes in the rejected-only report, and not the passed row', ['no_answer', 'in_doubt', 'insert_failed'].every((code) => reportOnly.text.includes(code)) && !reportOnly.text.includes(addr('red', 4)), reportOnly.text.slice(0, 300))
  {
    const { context, page } = await newPage(browser, WIDTHS[0])
    await openAlone(page, rejDone, '[data-testid=rejects-by-reason]')
    const rejects = await text(page, 'rejects-by-reason')
    check(`[${WIDTHS[0]}] the page of a finished import words them in Rejects by reason`, rejects.includes('No answer, asked twice 8') && rejects.includes('The validator said invalid, but we could not confirm it can be uploaded again 10'), rejects)
    await shot(page, '42-newer-rejects-done', WIDTHS[0])
    await context.close()
  }

  // ---- what a save from the integration screen keeps ----------------------------------------------------------
  // The server keeps what a save does not name (every field of every group, the two limits of the Microsoft stop, the control
  // address, the probe's IP, the two checks of the rules stage); daily_cap, pace_per_minute and enabled are taken as sent. The
  // form sends only the fields it shows, so a save from it must leave the rest as it was.
  {
    const workspace = (await api('GET', `/api/workspaces.get?id=${WS}`)).workspace
    const integration = (workspace.integrations || []).find((i) => i.type === 'email_validation')
    // Non-default values of everything the form does not show.
    const hidden = {
      web_stop_max: 7,
      web_stop_outlook_max: 12,
      groups: { microsoft: { method: 'browser', pace_per_minute: 3, unknown_page_policy: 'not_checked' }, gmail: { pace_per_minute: 5, unknown_policy: 'not_checked' } }
    }
    const shown = { endpoint_url: integration.email_validation_settings.endpoint_url, access_client_id: integration.email_validation_settings.access_client_id, enabled: true, pace_per_minute: 4, daily_cap: 2000, unknown_retry_minutes: 30, typo_suggestions: true, disposable_check: true }
    await api('POST', '/api/workspaces.updateIntegration', { workspace_id: WS, integration_id: integration.id, name: integration.name, email_validation_settings: { ...shown, ...hidden } })
    const stored = (await api('GET', `/api/workspaces.get?id=${WS}`)).workspace.integrations.find((i) => i.type === 'email_validation').email_validation_settings
    console.log(`the stored settings before the form's save: ${JSON.stringify(stored)}`)
    check('the real server stores the non-default groups and Microsoft limits it was given', stored.web_stop_max === 7 && stored.web_stop_outlook_max === 12 && stored.groups?.microsoft?.method === 'browser' && stored.groups?.microsoft?.unknown_page_policy === 'not_checked' && stored.groups?.gmail?.unknown_policy === 'not_checked', JSON.stringify(stored).slice(0, 300))
    // What the form sends: only the fields it shows, with a change to the pace and the cap (which are taken as sent).
    const form = { ...shown, pace_per_minute: 9, daily_cap: 1500 }
    await api('POST', '/api/workspaces.updateIntegration', { workspace_id: WS, integration_id: integration.id, name: integration.name, email_validation_settings: form })
    const after = (await api('GET', `/api/workspaces.get?id=${WS}`)).workspace.integrations.find((i) => i.type === 'email_validation').email_validation_settings
    console.log(`the stored settings after the form's save: ${JSON.stringify(after)}`)
    check('a save with only the fields the form shows KEEPS the groups and the limits of the Microsoft stop', after.web_stop_max === 7 && after.web_stop_outlook_max === 12 && after.groups?.microsoft?.method === 'browser' && after.groups?.microsoft?.pace_per_minute === 3 && after.groups?.microsoft?.unknown_page_policy === 'not_checked' && after.groups?.gmail?.pace_per_minute === 5 && after.groups?.gmail?.unknown_policy === 'not_checked', JSON.stringify(after).slice(0, 400))
    check('the pace and the daily cap are taken as the form sent them', after.pace_per_minute === 9 && after.daily_cap === 1500, `${after.pace_per_minute} / ${after.daily_cap}`)
    // Put the Microsoft lane's limits back to what the rest of this run was written for.
    await api('POST', '/api/workspaces.updateIntegration', { workspace_id: WS, integration_id: integration.id, name: integration.name, email_validation_settings: { ...shown, web_stop_max: 5, web_stop_outlook_max: 15, groups: { microsoft: { method: 'browser', pace_per_minute: 2, unknown_page_policy: 'no_answer' }, gmail: { pace_per_minute: 2, unknown_policy: 'reject_after_retry' } } } })
  }

  // leave the workspace as the next phases expect it: the round's own jobs are done with, the others run again
  const mine = [...roundJobs]
  if (mine.length) sql(`UPDATE email_validation_jobs SET state = 'cancelled', finished_at = now() WHERE id IN (${mine.map(lit).join(',')});`)
  const back = [...parked].filter((id) => !roundJobs.has(id))
  if (back.length) sql(`UPDATE email_validation_jobs SET state = 'running' WHERE id IN (${back.map(lit).join(',')});`)
  await setValidator(true)
  clearLane()
  setHold()
  setBrakes({})
  setBlocked(null)
  gate({ probesToday: 1384 })
}

// ---------------------------------------------------------------------------------------------
// The start page: what Import all anyway counts, and what the page says when nobody is left to import. The dry runs are the real
// server's, against real contacts, a real earlier import and real suppressions; the one thing put on the wire is the validator's
// status (no checker is connected here, so the page would stay blocked): it is answered as a validator that works, for the page only.
// ---------------------------------------------------------------------------------------------
const OK_STATUS = {
  configured: true,
  on: true,
  reachable: true,
  dnsbl: [],
  probes_today: 0,
  daily_capacity: 2000,
  pace_per_minute: 4,
  daily_cap: 2000,
  timezone: ZONE,
  brakes: []
}

async function startPage(browser, width) {
  const { context, page, pageErrors } = await newPage(browser, width)
  await page.route('**/api/emailValidation.status*', (route) =>
    route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify(OK_STATUS) })
  )
  const posts = []
  page.on('request', (r) => {
    if (r.url().includes('/api/contacts.import') && r.method() === 'POST') posts.push(JSON.parse(r.postData() || '{}'))
  })
  await open(page, `${BASE}/console/workspace/${WS}/contacts/import/new`, '[data-testid=new-import-page]')
  return { context, page, posts, pageErrors }
}

const csvOf = (emails, name) => ({ name, mimeType: 'text/csv', buffer: Buffer.from(['email', ...emails].join('\n')) })
const dryRunOf = async (emails, all = false) =>
  (await api('POST', '/api/contacts.import', { workspace_id: WS, email_check: 'verified', dry_run: true, existing_contacts: 'skip', ...(all ? { import_all_anyway: true } : {}), contacts: emails.map((email) => ({ email })) })).verified
const hintOf = (page) => text(page, 'start-hint')

async function startPageRound(browser) {
  console.log('== the start page: Import all anyway and nobody left to import')
  await setValidator(true)
  const tag = Date.now().toString(36)
  const a = (n) => addr(`sa${tag}`, n)

  // ---- Import all anyway -------------------------------------------------------------------------------------
  // 10 addresses. An earlier import holds the first four; since then the first is a contact and the second suppressed. Two more
  // are contacts, one more is suppressed, three are new.
  const file = Array.from({ length: 10 }, (_, i) => a(i + 1))
  await api('POST', '/api/contacts.import', { workspace_id: WS, email_check: 'verified', verified_name: `start-earlier-${tag}.csv`, subscribe_to_lists: ['qacold'], import_all_anyway: true, contacts: file.slice(0, 4).map((email) => ({ email })) })
  await api('POST', '/api/contacts.import', { workspace_id: WS, email_check: 'mark_only', contacts: [file[0], file[4], file[5]].map((email) => ({ email })) })
  sql(`INSERT INTO email_suppressions (email, cause, source) VALUES (${lit(file[1])}, 'bounced', 'qa'), (${lit(file[6])}, 'complained', 'qa');`)
  const base = await dryRunOf(file)
  const all = await dryRunOf(file, true)
  console.log(`the real dry run: ${JSON.stringify({ new_rows: base.new_rows, already_in_job: base.already_in_job, already_in_crm: base.already_in_crm, suppressed: base.suppressed })}; with import_all_anyway: ${JSON.stringify({ new_rows: all.new_rows, already_in_job: all.already_in_job, already_in_crm: all.already_in_crm, suppressed: all.suppressed })}`)
  check('the real server counts the file without the flag: 3 new, 4 already in an import, 2 in the CRM, 1 suppressed', base.new_rows === 3 && base.already_in_job === 4 && base.already_in_crm === 2 && base.suppressed === 1, JSON.stringify(base))
  check('the real server counts it with the flag differently: 5 new, none held, 3 in the CRM, 2 suppressed (the old new + held would say 7)', all.new_rows === 5 && all.already_in_job === 0 && all.already_in_crm === 3 && all.suppressed === 2 && base.new_rows + base.already_in_job === 7, JSON.stringify(all))

  for (const width of WIDTHS) {
    const { context, page, posts, pageErrors } = await startPage(browser, width)
    await page.setInputFiles('input[type=file]', csvOf(file, 'import-all-anyway.csv'))
    await page.waitForSelector('[data-testid=people-count]', { timeout: 20000 })
    check(`[${width}] the panel says how many people are new, not how many addresses will be checked`, (await text(page, 'people-count')) === '3 people are new.' && !(await text(page, 'this-import')).includes('will be checked'), await text(page, 'this-import'))
    const panel = await text(page, 'this-import')
    check(`[${width}] it says who is added without a check and who needs none, without a number per provider`, panel.includes('People at a provider whose checks are off are added without a check. Yahoo and Microsoft start with their checks off.') && panel.includes('People we already delivered to need no check.'), panel)
    check(`[${width}] the people already in the CRM and suppressed are the server's (2 and 1)`, (await text(page, 'split-in-crm')).startsWith('2 people are already in the CRM') && (await text(page, 'split-suppressed')).startsWith('1 person is suppressed'), `${await text(page, 'split-in-crm')} / ${await text(page, 'split-suppressed')}`)
    check(`[${width}] the 4 held addresses are named, and Start says the 3 that will be imported`, (await text(page, 'notice-already-in-job')).includes('4 of 7 addresses are already in an import') && (await text(page, 'start-import')) === 'Start import (3 addresses)', `${await text(page, 'notice-already-in-job')} / ${await text(page, 'start-import')}`)
    await shot(page, '60-start-page', width, { settle: 800 })

    // The choice: asked of the server again with the flag, and its numbers are the ones on the page.
    const before = posts.length
    await page.getByRole('radio', { name: /Import all anyway/ }).click()
    await page.waitForFunction(() => document.querySelector('[data-testid=people-count]')?.textContent?.includes('will be imported'))
    check(`[${width}] Import all anyway asks the server once more, with the flag`, posts.length === before + 1 && posts[posts.length - 1].dry_run === true && posts[posts.length - 1].import_all_anyway === true, JSON.stringify(posts.map((p) => [p.dry_run, p.import_all_anyway])))
    check(`[${width}] the panel and Start say the server's 5, not 7: new + held`, (await text(page, 'people-count')) === '5 people will be imported, those already in an import included.' && (await text(page, 'start-import')) === 'Start import (5 addresses)', `${await text(page, 'people-count')} / ${await text(page, 'start-import')}`)
    check(`[${width}] the CRM and suppressed people are the flagged answer's (3 and 2)`, (await text(page, 'split-in-crm')).startsWith('3 people are already in the CRM') && (await text(page, 'split-suppressed')).startsWith('2 people are suppressed'), `${await text(page, 'split-in-crm')} / ${await text(page, 'split-suppressed')}`)
    check(`[${width}] the radio no longer carries a number of its own`, ((await page.getByRole('radio', { name: /Import all anyway/ }).locator('..').innerText()) || '').includes('Import all anyway'))
    await shot(page, '61-start-page-import-all', width, { settle: 600 })

    // Put the choice back, and make it again: nothing is asked a third time.
    await page.getByRole('radio', { name: /Import only the 3 new addresses/ }).click()
    check(`[${width}] putting the choice back shows the first answer again`, (await text(page, 'people-count')) === '3 people are new.' && (await text(page, 'start-import')) === 'Start import (3 addresses)')
    await page.getByRole('radio', { name: /Import all anyway/ }).click()
    check(`[${width}] making it again shows the second answer, and neither was asked for twice`, (await text(page, 'people-count')).startsWith('5 people will be imported') && posts.filter((p) => p.dry_run).length === 2, `${posts.filter((p) => p.dry_run).length} dry runs`)
    check(`[${width}] no script error on the start page`, pageErrors.length === 0, pageErrors.join(' | '))
    await context.close()
  }

  // Start waits while the flagged answer is on its way, and says so when it cannot come.
  {
    const width = WIDTHS[0]
    const { context, page } = await startPage(browser, width)
    await page.route('**/api/contacts.import', async (route) => {
      const body = JSON.parse(route.request().postData() || '{}')
      if (body.dry_run && body.import_all_anyway) await sleep(2500)
      await route.continue()
    })
    await page.setInputFiles('input[type=file]', csvOf(file, 'import-all-anyway.csv'))
    await page.waitForSelector('[data-testid=people-count]', { timeout: 20000 })
    await page.getByRole('radio', { name: /Import all anyway/ }).click()
    await sleep(500)
    check(`[${width}] Start waits while Import all anyway is counted, and the hint says why`, (await page.getByTestId('start-import').isDisabled()) && (await hintOf(page)) === 'Counting everyone for Import all anyway.', await hintOf(page))
    await page.waitForFunction(() => document.querySelector('[data-testid=people-count]')?.textContent?.includes('will be imported'), null, { timeout: 15000 })
    check(`[${width}] when the answer is there Start has its number`, (await page.getByTestId('start-import').isEnabled()) && (await text(page, 'start-import')) === 'Start import (5 addresses)')
    await context.close()
  }
  {
    const width = WIDTHS[0]
    const { context, page } = await startPage(browser, width)
    await page.route('**/api/contacts.import', async (route) => {
      const body = JSON.parse(route.request().postData() || '{}')
      if (body.dry_run && body.import_all_anyway) return route.abort()
      return route.continue()
    })
    await page.setInputFiles('input[type=file]', csvOf(file, 'import-all-anyway.csv'))
    await page.waitForSelector('[data-testid=people-count]', { timeout: 20000 })
    await page.getByRole('radio', { name: /Import all anyway/ }).click()
    await page.waitForSelector('[data-testid=dry-run-all-error]', { timeout: 15000 })
    check(`[${width}] a flagged answer that fails is said, with Start disabled`, (await page.getByTestId('start-import').isDisabled()) && (await hintOf(page)) === 'Import all anyway could not be counted.' && (await text(page, 'dry-run-all-error')).startsWith('Import all anyway could not be counted:'), `${await hintOf(page)} / ${await text(page, 'dry-run-all-error')}`)
    await page.getByRole('radio', { name: /Import only the 3 new addresses/ }).click()
    check(`[${width}] the first choice still works after it`, (await page.getByTestId('start-import').isEnabled()) && (await page.getByTestId('dry-run-all-error').count()) === 0)
    await context.close()
  }

  // ---- nobody is left to import ------------------------------------------------------------------------------
  const crmOnly = Array.from({ length: 3 }, (_, i) => a(20 + i))
  await api('POST', '/api/contacts.import', { workspace_id: WS, email_check: 'mark_only', contacts: crmOnly.map((email) => ({ email })) })
  const suppressedOnly = Array.from({ length: 3 }, (_, i) => a(30 + i))
  sql(`INSERT INTO email_suppressions (email, cause, source) VALUES ${suppressedOnly.map((e) => `(${lit(e)}, 'bounced', 'qa')`).join(', ')};`)
  const mix = [a(40), a(41), a(42)]
  await api('POST', '/api/contacts.import', { workspace_id: WS, email_check: 'verified', verified_name: `start-mix-${tag}.csv`, subscribe_to_lists: ['qacold'], import_all_anyway: true, contacts: [{ email: mix[2] }] })
  await api('POST', '/api/contacts.import', { workspace_id: WS, email_check: 'mark_only', contacts: [{ email: mix[0] }] })
  sql(`INSERT INTO email_suppressions (email, cause, source) VALUES (${lit(mix[1])}, 'complained', 'qa');`)
  const cases = [
    ['everybody is already in the CRM', crmOnly, 'Nobody is left to import. 3 people are already in the CRM. Choose Update them to import the people already in the CRM.', '62-nothing-left-crm'],
    ['everybody is suppressed', suppressedOnly, 'Nobody is left to import. 3 people are suppressed.', '63-nothing-left-suppressed'],
    ['a mix: one in an import, one in the CRM, one suppressed', mix, 'Nobody is left to import. 1 address is already in an import. 1 person is already in the CRM. 1 person is suppressed. Choose Import all anyway to send them through again. Choose Update them to import the people already in the CRM.', '64-nothing-left-mix']
  ]
  for (const [label, emails, wanted, shotName] of cases) {
    for (const width of WIDTHS) {
      const { context, page } = await startPage(browser, width)
      await page.setInputFiles('input[type=file]', csvOf(emails, 'nothing-left.csv'))
      await page.waitForFunction((want) => document.querySelector('[data-testid=start-hint]')?.textContent?.includes('Nobody is left to import'), wanted, { timeout: 20000 })
      const shown = await hintOf(page)
      check(`[${width}] ${label}: the hint names the real reason, with its numbers`, shown === wanted && !shown.includes('Every address is already in an import') && (await page.getByTestId('start-import').isDisabled()), shown)
      if (width !== WIDTHS[1]) await shot(page, shotName, width, { settle: 600 })
      await context.close()
    }
  }
  // Update them is chosen: the advice about it is not given again.
  {
    const { context, page } = await startPage(browser, WIDTHS[0])
    await page.setInputFiles('input[type=file]', csvOf(crmOnly, 'nothing-left.csv'))
    await page.waitForFunction(() => document.querySelector('[data-testid=start-hint]')?.textContent?.includes('Choose Update them'), null, { timeout: 20000 })
    await page.getByRole('radio', { name: /Update them/ }).click()
    // With "update" the server counts them as new people: Start can be pressed, and the hint is the plain one again.
    await page.waitForFunction(() => document.querySelector('[data-testid=start-hint]')?.textContent?.includes('You can close this page'), null, { timeout: 20000 })
    check(`[${WIDTHS[0]}] with Update them chosen the people already in the CRM are imported: Start has a number`, (await page.getByTestId('start-import').isEnabled()) && (await text(page, 'people-count')) === '3 people are new.', `${await text(page, 'people-count')} / ${await hintOf(page)}`)
    await context.close()
  }
}

/** The status of the validator as the server answers it: asked last, because the server then probes the checker. */
async function finalStatusChecks() {
  const status = await api('GET', `/api/emailValidation.status?workspace_id=${WS}`)
  check('the real status answers brakes as a list and the Microsoft lane with both windows', Array.isArray(status.brakes) && (status.microsoft_lane === undefined || (status.microsoft_lane.window_a && status.microsoft_lane.window_b)), JSON.stringify({ brakes: status.brakes, lane: status.microsoft_lane, cap: status.daily_cap }))
  await setValidator(true, 0)
  const noCap = await api('GET', `/api/emailValidation.status?workspace_id=${WS}`)
  check('the real status answers daily_cap null when the integration has none', noCap.daily_cap === null, JSON.stringify(noCap.daily_cap))
  await setValidator(true)
}

// ---------------------------------------------------------------------------------------------
// A server this script cannot reach the database of (a test server somebody else keeps up, QA_SERVED=1): only what
// its own API and the console show. No seeding; the jobs it already holds are opened, the restart endpoint is asked what
// it answers where nothing is stopped, and the permission check is asked as an API key.
// ---------------------------------------------------------------------------------------------
async function servedSmoke() {
  await signIn()
  check('signed in through the real server and its mailbox', Boolean(token))
  if (process.env.QA_LIST === '1') {
    const list = (await api('GET', '/api/workspaces.list')).workspaces || []
    for (const w of list) {
      const jobs = (await raw('GET', `/api/emailValidation.jobs?workspace_id=${w.id}`)).json.jobs || []
      console.log(`workspace ${w.id} (${w.name}): ${jobs.map((j) => `${j.name}[${j.kind},${j.state},${j.waiting_reason || ''}]`).join('; ')}`)
    }
    return
  }
  const jobs = (await api('GET', `/api/emailValidation.jobs?workspace_id=${WS}`)).jobs || []
  console.log(`jobs on the served server: ${jobs.map((j) => `${j.name}[${j.kind},${j.state},${j.waiting_reason || ''}]`).join('; ')}`)
  check('the served server holds jobs to open', jobs.length > 0, String(jobs.length))
  const first = await statusOf(jobs[0].id)
  console.log(`the served server's validator summary: ${JSON.stringify(first.validator)}`)
  check('a job answer carries brakes as a list (empty when none holds) and a daily_cap that is a number or null', Array.isArray(first.validator.brakes) && (first.validator.daily_cap === null || typeof first.validator.daily_cap === 'number'), JSON.stringify({ b: first.validator.brakes, c: first.validator.daily_cap }))

  // the restart endpoint, where nothing is stopped (or, when a stop is there, only what does not start it)
  const lane = first.validator.microsoft_lane
  check('a reason under ten characters is a 400 from the real endpoint', (await restartAs('too short')).status === 400)
  if (!lane?.stopped) {
    const answer = await restartAs(REASON)
    check('a valid reason where the lane is not stopped is a 409 from the real endpoint', answer.status === 409, `${answer.status} ${JSON.stringify(answer.json)}`)
  } else {
    console.log(`NOTE the lane is stopped on this server (${JSON.stringify(lane)}): the 409 is not asked`)
  }
  const keyAnswer = await raw('POST', '/api/workspaces.createAPIKey', { workspace_id: WS, email_prefix: `qa-served-key-${Date.now()}` })
  if (keyAnswer.json.token) {
    const refused = await restartAs(REASON, keyAnswer.json.token)
    check('an API key is refused by the real endpoint (403)', refused.status === 403, `${refused.status} ${JSON.stringify(refused.json)}`)
  } else {
    console.log(`NOTE no API key could be made: ${keyAnswer.status} ${JSON.stringify(keyAnswer.json).slice(0, 160)}`)
  }

  const browser = await chromium.launch({ executablePath: process.env.QA_CHROMIUM || undefined })
  try {
    for (const width of WIDTHS) {
      for (const job of jobs.slice(0, 6)) {
        const { context, page, pageErrors } = await newPage(browser, width)
        await open(page, jobUrl(job.id), '[data-testid=job-page]')
        await sleep(900)
        const title = await text(page, 'job-title')
        const chip = await text(page, 'job-state')
        check(`[${width}] ${job.name}: the page opens, names the file and shows a state`, title === job.name && chip.length > 0, `${title} / ${chip}`)
        check(`[${width}] ${job.name}: no script error`, pageErrors.length === 0, pageErrors.join(' | '))
        const lastRow = (await page.getByTestId('job-page').innerText()).replace(/\s+/g, ' ')
        check(`[${width}] ${job.name}: nothing on the page says "undefined", "null" or "NaN"`, !/\bundefined\b|\bnull\b|\bNaN\b/.test(lastRow), lastRow.slice(0, 200))
        await shot(page, `50-served-${job.name.replace(/[^a-z0-9]+/gi, '-')}`, width)
        await context.close()
      }
    }
    // the history last: its chip asks the server about the checker
    const { context, page } = await newPage(browser, WIDTHS[0])
    await open(page, `${BASE}/console/workspace/${WS}/contacts/import`, '[data-testid=imports-table]')
    await shot(page, '51-served-history', WIDTHS[0])
    check('the history lists the jobs', (await page.locator('[data-testid=imports-table] tbody tr').count()) >= 1)
    const status = await api('GET', `/api/emailValidation.status?workspace_id=${WS}`)
    check('the real status answers brakes as a list and daily_cap as a number or null', Array.isArray(status.brakes) && (status.daily_cap === null || typeof status.daily_cap === 'number'), JSON.stringify({ b: status.brakes, c: status.daily_cap, lane: status.microsoft_lane }))
    await context.close()
  } finally {
    await browser.close()
  }
  const failed = results.filter((r) => !r.ok)
  fs.writeFileSync(path.join(OUT, 'results-served.json'), JSON.stringify(results, null, 2))
  console.log(`\n${results.length - failed.length} passed, ${failed.length} failed`)
  if (failed.length) process.exitCode = 1
}

async function main() {
  if (process.env.QA_SERVED === '1') return servedSmoke()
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
      // Done: everybody except those still waiting for a check, waiting for the retry or never decided (cancelled).
      const done = live.counts.total - live.counts.staged - live.counts.unknown_retrying - live.counts.cancelled
      const expectHeading = `${done.toLocaleString('en-US')} of ${live.counts.total.toLocaleString('en-US')} done`
      check(`[${width}] the heading is the server's own count: ${expectHeading}`, heading === expectHeading, heading)
      const pct = Math.min(99, Math.round((done / live.counts.total) * 100))
      check(`[${width}] the percentage and the progress bar agree with the server's counters`, (await text(page, 'summary-percent')) === `${pct}%` && (await page.getByRole('progressbar').first().getAttribute('aria-valuenow')) === String(pct), `${pct}%`)
      for (const [id, value] of [
        ['staged', live.counts.total],
        ['checked', live.counts.checked - (live.counts.not_checked ?? 0)],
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
      // The final server's finish time moves with the clock (it is counted from now): the page shows what the server said
      // when it was read, so it has to be the server's answer from just before or just after.
      const finishNow = (await apiJob(runningId)).eta.finish_at
      const finishTexts = [dayAndClock(live.eta.finish_at), dayAndClock(finishNow)]
      check(`[${width}] the estimate is the server's finish time, on the workspace clock, and nothing of the page's own`, finishTexts.some((finishText) => estimate.includes(`Expected to finish by ${finishText} (${ZONE}).`)) && estimate.includes('3,154 addresses are still waiting for their check.'), `${estimate} (server: ${finishTexts.join(' / ')})`)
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
        check(`[${width}] the feed shows each decision's time on the workspace clock, with address, stage, result and reason`, firstRow.includes(clock) && firstRow.includes(addr('cold', 1847)) && /Mailbox (probe|check)/.test(firstRow) && firstRow.includes('Passed · safe') && firstRow.includes('Mailbox exists'), `${firstRow} (clock ${clock})`)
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
      check(`[${width}] every number on the page is the server's`, shown.staged === 950 && shown.checked === 390 && shown.passed === 250 && shown.rejected === 120 && shown.retrying === 10 && shown.skipped === 20 && shown['not-checked'] === 40 && shown['already-in-crm'] === 150 && shown.suppressed === 60, JSON.stringify(shown))
      const waiting = Number(/(\d[\d,]*) addresses are still waiting/.exec(await text(page, 'job-estimate'))?.[1]?.replace(/,/g, ''))
      check(`[${width}] the sum adds up on the page: staged 950 = checked ${shown.checked} + not checked ${shown['not-checked']} + already in the CRM ${shown['already-in-crm']} + suppressed ${shown.suppressed} + still waiting ${waiting}`, shown.staged === shown.checked + shown['not-checked'] + shown['already-in-crm'] + shown.suppressed + waiting, `waiting ${waiting}`)
      const passedCard = await text(page, 'stat-passed')
      check(`[${width}] approved people are counted as checked and passed, not as added: the card says 10 are not added yet`, passedCard.includes('10 not added yet') && !passedCard.includes('inserted'), passedCard)
      const notes = (await page.getByTestId('job-summary').innerText()).replace(/\s+/g, ' ')
      check(`[${width}] one plain sentence each for not checked, already in the CRM and suppressed`, notes.includes("Not checked: 40 people were added without a check. Their provider can't be checked, its checks were off, or it gave no answer twice.") && notes.includes('Already in CRM: 150 people were already contacts.') && notes.includes('Suppressed: 60 people must not be mailed again.'), notes.slice(0, 120))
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

    // The final server round (the Microsoft stop, the waiting reasons, the brakes, the newer reject reasons) comes
    // before the phases that make the checker unreachable: the server remembers that for a while.
    await finalRound(browser)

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
    // The start page: what Import all anyway counts, and what it says when nobody is left to import.
    await startPageRound(browser)

    // Last of all: the server's status of the validator, which makes it probe the checker and remember the answer.
    await finalStatusChecks()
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
