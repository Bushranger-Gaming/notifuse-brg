// QA of Contacts > Import and validation (PR 1) against a REAL Notifuse server, never a mock.
//
//   QA_BASE=http://host:18062 QA_MAIL=http://host:18063 QA_OUT=/tmp/qa-out node qa/import-validation.qa.mjs
//   (add QA_ONLY=flows to run only the flows and confirmation part, QA_ONLY=archive to run only the archive export on the start page,
//    QA_ONLY=unchecked to run only the imports without checks:
//    a run with REACHER_TEST_URL set, i.e. crmb.sh test ... pgmailreacher, so that a cold import can start)
//
// What it needs: a server of this branch's tree (the console is served by it at /console/), with a
// workspace (QA_WORKSPACE, default qademo) and its mailbox (Mailpit) for the sign-in code. It signs
// in as QA_ROOT (default qa+root@example.test), puts the workspace's email validation integration in
// each state the server can really be in without a mailbox checker (none, switched off, enabled but
// unreachable), starts jobs through the server's own API, and drives the console in Chromium at
// 1440, 1728 and 390 wide. Every screenshot is written to QA_OUT; a line "@@FILE <name> <base64>@@"
// is printed for each when QA_EMIT=1, so a run in a throwaway container can bring them back.
// Test data: only made-up addresses at example.test, in test lists. Never a player.
//
// What it cannot show for real: a validator that is on and reachable (no checker is connected, on
// purpose), so a cold import cannot be started from the page here; the component tests cover that
// path with typed fixtures, and this script starts jobs through the API to have real ones to list.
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
const WIDTHS = (process.env.QA_WIDTHS || '1440,1728,390').split(',').map(Number)
const HEIGHT = 900
// QA_ONLY=flows runs only the flows and confirmation part (the start page's last word before an import).
const ONLY = process.env.QA_ONLY || ''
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

/** The workspace's email validation integration, in a state the real server can be in without a checker. */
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

async function ensureList(id, name) {
  const lists = (await api('GET', `/api/lists.list?workspace_id=${WS}`)).lists || []
  if (!lists.some((l) => l.id === id)) {
    await api('POST', '/api/lists.create', { workspace_id: WS, id, name, is_double_optin: false, is_public: false })
  }
}

/** A flow through the server's own automations API: a trigger and one delay, in the status asked for. */
async function ensureFlow(name, trigger, status) {
  const existing = (await api('GET', `/api/automations.list?workspace_id=${WS}`)).automations || []
  if (existing.some((a) => a.name === name)) return
  const id = `qa${Math.random().toString(16).slice(2, 12)}`
  const now = new Date().toISOString()
  await api('POST', '/api/automations.create', {
    workspace_id: WS,
    automation: {
      id,
      workspace_id: WS,
      name,
      status: 'draft',
      list_id: 'qacold',
      trigger: { frequency: 'once', ...trigger },
      root_node_id: `${id}-t`,
      nodes: [
        { id: `${id}-t`, automation_id: id, type: 'trigger', config: {}, next_node_id: `${id}-d`, position: { x: 0, y: 0 }, created_at: now },
        { id: `${id}-d`, automation_id: id, type: 'delay', config: { duration: 1, unit: 'days' }, position: { x: 0, y: 120 }, created_at: now }
      ],
      created_at: now,
      updated_at: now
    }
  })
  if (status !== 'draft') await api('POST', '/api/automations.activate', { workspace_id: WS, automation_id: id })
  if (status === 'paused') await api('POST', '/api/automations.pause', { workspace_id: WS, automation_id: id })
}

async function ensureSegment(id, name) {
  const segments = (await api('GET', `/api/segments.list?workspace_id=${WS}`)).segments || []
  if (segments.some((x) => x.id === id)) return
  await api('POST', '/api/segments.create', {
    workspace_id: WS,
    id,
    name,
    color: 'blue',
    timezone: 'Australia/Brisbane',
    tree: { kind: 'leaf', leaf: { source: 'contacts', contact: { filters: [{ field_name: 'country', field_type: 'string', operator: 'equals', string_values: ['AU'] }] } } }
  })
}

const addr = (prefix, n) => Array.from({ length: n }, (_, i) => `qa+${prefix}${String(i + 1).padStart(4, '0')}@example.test`)
const bad = (n) => Array.from({ length: n }, (_, i) => `not-an-address-${i + 1}`)

async function stageJob(name, emails, listIds = ['qacold']) {
  const answer = await api('POST', '/api/contacts.import', {
    workspace_id: WS,
    email_check: 'verified',
    verified_name: name,
    subscribe_to_lists: listIds,
    import_all_anyway: true,
    contacts: emails.map((email) => ({ email }))
  })
  return answer.verified
}
const jobs = async () => (await api('GET', `/api/emailValidation.jobs?workspace_id=${WS}&kind=upload&limit=50`)).jobs || []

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
  return { context, page }
}

async function chooseListQa(page, ...labels) {
  const input = page.getByTestId('list-select').locator('input').first()
  await input.click()
  for (const label of labels) {
    // Looked up by its name: among many lists an option can lie below a small window.
    await input.fill(label)
    await page.locator('.ant-select-item-option-content', { hasText: label }).first().click()
  }
  await page.keyboard.press('Escape')
}

/** The server of the throwaway container: its runner starts it again within a second, unless its file is out of the way. */
const SERVER_BIN = process.env.QA_SERVER_BIN || '/tmp/server'
function serverPids() {
  return fs.readdirSync('/proc').filter((pid) => {
    if (!/^\d+$/.test(pid)) return false
    try {
      return fs.readFileSync(`/proc/${pid}/cmdline`, 'utf8').split('\0')[0] === SERVER_BIN
    } catch {
      return false
    }
  })
}
const answersNow = () => fetch(`${BASE}/api/setup.status`).then((r) => r.ok, () => false)
async function stopServer() {
  fs.renameSync(SERVER_BIN, `${SERVER_BIN}.held`)
  for (const pid of serverPids()) process.kill(Number(pid), 'SIGKILL')
  for (let i = 0; i < 50 && (await answersNow()); i++) await sleep(100)
  return !(await answersNow())
}
async function startServer() {
  fs.renameSync(`${SERVER_BIN}.held`, SERVER_BIN)
  for (let i = 0; i < 120 && !(await answersNow()); i++) await sleep(500)
  return answersNow()
}

/** An import without checks runs in the page itself: wait for the end it says. */
async function uncheckedDone(page) {
  await page.waitForFunction(() => document.querySelector('[data-testid=run-state]')?.textContent === 'Finished', undefined, { timeout: 60000 })
}

function csv(rows, name = 'cold-batch-dec.csv') {
  return { name, mimeType: 'text/csv', buffer: Buffer.from(rows.join('\n')) }
}

async function main() {
  await signIn()
  check('signed in through the real server and its mailbox', Boolean(token))
  const inter = execSync('fc-list 2>/dev/null | grep -ci inter || true').toString().trim()
  console.log(`fonts: ${inter} Inter faces installed in this container`)

  await ensureList('qacold', 'Kanga cold – Dec')
  await ensureList('qaplayers', 'Kanga players')
  await ensureList('qacross', 'Cross-sell')
  // Start from a workspace with no email validation integration.
  await setValidator('none')

  const browser = await chromium.launch()
  const api404 = []
  try {
    if (!ONLY) for (const width of WIDTHS) {
      const { context, page } = await newPage(browser, width)
      const requests = []
      page.on('request', (r) => requests.push({ url: r.url(), at: Date.now() }))
      page.on('response', (r) => {
        if (r.url().includes('/api/') && r.status() === 404) api404.push(r.url())
      })
      const pageErrors = []
      page.on('pageerror', (e) => pageErrors.push(String(e).slice(0, 200)))

      // --- the area is lazy: the dashboard loads none of it ---------------------------------
      await page.goto(`${BASE}/console/workspace/${WS}`, { waitUntil: 'domcontentloaded' })
      await page.waitForSelector('.ant-menu, [data-testid=nav-menu-button]', { timeout: 30000 })
      await sleep(1500)
      const chunkOf = (list) => list.filter((r) => /\/assets\/.*(ImportValidationLayout|ImportsTab|NewImportPage|CheckListTab|ValidationStatusTab)/.test(r.url))
      check(
        `[${width}] the console loads none of the area before it is opened`,
        chunkOf(requests).length === 0,
        `${requests.filter((r) => r.url.endsWith('.js')).length} scripts`
      )

      // --- the menu entry ---------------------------------------------------------------------
      if (width >= 768) {
        const entry = page.locator('.ant-menu-item', { hasText: 'Import and validation' })
        check(`[${width}] the menu lists Import and validation`, (await entry.count()) === 1)
        await entry.click()
      } else {
        await page.getByTestId('nav-menu-button').click()
        await page.locator('.ant-drawer-open .ant-menu-item', { hasText: 'Import and validation' }).click()
      }
      await page.waitForSelector('[data-testid=import-validation-area]', { timeout: 30000 })
      check(
        `[${width}] opening the entry loads the area on demand`,
        chunkOf(requests).length > 0,
        chunkOf(requests).map((r) => path.basename(new URL(r.url).pathname)).join(', ')
      )
      check(`[${width}] the address is /contacts/import`, page.url().endsWith('/contacts/import'), page.url())

      // --- tabs and chip: empty history, no integration ------------------------------------
      await page.waitForSelector('[data-testid=imports-tab]')
      await page.waitForFunction(() => document.querySelector('[data-testid=validator-chip]')?.textContent?.includes('Validator'))
      await shot(page, '01-imports-empty-no-validator', width)
      const chip = await page.getByTestId('validator-chip').innerText()
      check(`[${width}] the validator chip says there is no validator set up`, chip.includes('Validator not set up'), chip)
      const tabs = await page.locator('nav[aria-label="Import and validation sections"] a').allInnerTexts()
      check(
        `[${width}] three tabs: Imports, Check a list, Validation status`,
        tabs.length === 3 && tabs[1].trim() === 'Check a list' && tabs[2].trim() === 'Validation status',
        tabs.join(' | ')
      )

      await page.getByTestId('tab-check').click()
      await page.waitForSelector('[data-testid=check-list-tab]')
      check(`[${width}] Check a list opens under the same header, and the chip stays`, (await page.getByTestId('validator-chip').count()) === 1)
      await shot(page, '02-check-a-list', width)
      await page.getByTestId('tab-status').click()
      await page.waitForSelector('[data-testid=validation-status-tab]')
      await shot(page, '03-validation-status', width)
      await page.getByTestId('tab-imports').click()
      await page.waitForSelector('[data-testid=imports-tab]')

      // --- keyboard: the tabs are links, reachable and operable --------------------------------
      await page.getByTestId('tab-imports').focus()
      await page.keyboard.press('Tab')
      const focused = await page.evaluate(() => document.activeElement?.getAttribute('data-testid'))
      check(`[${width}] Tab moves from the Imports tab to the next tab`, focused === 'tab-check', String(focused))

      await context.close()
      if (pageErrors.length) console.log(`page errors at ${width}: ${pageErrors.join(' / ')}`)
    }

    if (!ONLY) {
    // ===========================================================================================
    // Jobs through the real API, then the history in each state the real server shows.
    // ===========================================================================================
    await setValidator('unreachable')
    const have = new Set((await jobs()).map((j) => j.name))
    // Jobs through the real API. No mailbox checker is connected, so an address that passes the free
    // rules would wait for a probe; at example.test none passes (no mail server), so a small job of
    // them is rejected at once and finishes, and a big one is a job that is still being worked
    // through (the real worker decides about 700 rows a second) when the page reads it.
    // A server that already holds a job of that name (an earlier run) gets this run's as "<name>-<time>.csv".
    const stamp = new Date().toISOString().slice(11, 16).replace(':', '')
    const ensureJob = async (name, emails, after, lists) => {
      const unique = have.has(name) ? name.replace(/\.csv$/, `-${stamp}.csv`) : name
      const staged = await stageJob(unique, emails, lists)
      if (after) await after(staged.job_id)
    }
    const big = (prefix, n) => Array.from({ length: n }, (_, i) => `qa+${prefix}${String(i).padStart(6, '0')}@example.test`)
    const action = (name) => (jobId) => api('POST', `/api/emailValidation.${name}Job`, { workspace_id: WS, job_id: jobId })
    await ensureJob('judge-leads-nov.csv', bad(6))
    await ensureJob('cold-batch-1.csv', big('b1', 8000), action('cancel'))
    await ensureJob('kangapokies-optin-nov.csv', [...addr('optin', 20), ...bad(4)])
    await ensureJob('cold-batch-2.csv', big('b2', 8000), action('pause'))
    await ensureJob('cold-batch-3.csv', [...addr('b3-', 14), ...bad(5)], undefined, ['qacold', 'qacross'])
    await sleep(2000)
    let list = await jobs()
    console.log(
      `jobs on the server: ${list
        .map((j) => `${j.name}=${j.state}${j.waiting_reason ? `/${j.waiting_reason}` : ''} total=${j.counts.total} checked=${j.counts.checked} rejected=${j.counts.rejected} cancelled=${j.counts.cancelled}`)
        .join('; ')}`
    )
    check('the real server lists the jobs started through its API', list.length >= 5, `${list.length} jobs`)

    // Rows are few on purpose (the test database is small and nothing here deletes them): a job of
    // 12,000 to 20,000 made-up addresses is still being worked through by the real worker (about 575
    // rows a second) for twenty-odd seconds, long enough to be read as Running, and a fresh one is
    // started just before each width reads the history.
    let runIndex = 0
    for (const width of WIDTHS) {
      const runName = runIndex === 0 ? 'cold-batch-dec.csv' : `cold-batch-dec-${runIndex + 1}.csv`
      const unique = have.has(runName) ? runName.replace(/\.csv$/, `-${stamp}.csv`) : runName
      await stageJob(unique, big(`dec${runIndex}`, runIndex === 0 ? 20000 : 12000))
      runIndex += 1
      list = await jobs()
      if (width === WIDTHS[0]) {
        check('the real server has a running, a paused, a cancelled and finished jobs', ['running', 'paused', 'cancelled', 'finished'].every((s) => list.some((j) => j.state === s)), list.map((j) => j.state).join(','))
      }
      const { context, page } = await newPage(browser, width)
      const requests = []
      page.on('request', (r) => requests.push({ url: r.url(), at: Date.now() }))
      await open(page, areaUrl(), '[data-testid=imports-tab]')
      await page.waitForSelector(width >= 768 ? '[data-testid=imports-table]' : '[data-testid=imports-cards]')
      await shot(page, '10-imports-history', width, { settle: 800 })

      const text = await page.getByTestId('imports-tab').innerText()
      check(`[${width}] the history lists no address`, !/@/.test(text))
      const names = list.map((j) => j.name)
      check(`[${width}] every job of the server is in the history`, names.every((n) => text.includes(n)), names.join(', '))
      const summary = await page.getByTestId('imports-summary').innerText()
      check(`[${width}] the summary counts the imports`, summary.includes(`${list.length} imports`), summary.replace(/\s+/g, ' '))
      const tabText = await page.getByTestId('tab-imports').innerText()
      check(`[${width}] the Imports tab carries the same count`, tabText.includes(String(list.length)), tabText.replace(/\s+/g, ' '))

      // Times are the workspace's (Brisbane), not the browser's (Malta): compare with the API's own instant.
      const first = list[0]
      const brisbane = new Intl.DateTimeFormat('en-US', { timeZone: 'Australia/Brisbane', hour: '2-digit', minute: '2-digit', hour12: false })
        .format(new Date(first.created_at))
        .replace(/^24:/, '00:')
      check(`[${width}] a start time is on the workspace clock (Brisbane), not the browser's`, text.includes(brisbane), `${first.created_at} -> ${brisbane}`)

      // Polling: a running job is read again about every 5 s, in one request; hidden, not at all.
      if (width === WIDTHS[0]) {
        const running = list.some((j) => j.state === 'running')
        const countJobs = () => requests.filter((r) => r.url.includes('/api/emailValidation.jobs')).length
        const before = countJobs()
        await sleep(12500)
        const during = countJobs() - before
        check(
          `[${width}] while an import runs the history is read again every ~5 s (one request)`,
          running ? during >= 2 && during <= 4 : during === 0,
          `${during} reads in 12.5 s, running=${running}`
        )
        await page.evaluate(() => {
          Object.defineProperty(document, 'hidden', { configurable: true, get: () => true })
          document.dispatchEvent(new Event('visibilitychange'))
        })
        await sleep(1000)
        const hiddenFrom = countJobs()
        await sleep(11000)
        check(`[${width}] a hidden tab is not read`, countJobs() === hiddenFrom, `${countJobs() - hiddenFrom} reads while hidden`)
        await page.evaluate(() => {
          Object.defineProperty(document, 'hidden', { configurable: true, get: () => false })
          document.dispatchEvent(new Event('visibilitychange'))
        })
        check(
          `[${width}] no read per row: only the history route is polled`,
          requests.filter((r) => r.url.includes('/api/emailValidation.job?')).length === 0
        )

        // Report download: the real endpoint answers a CSV for a job.
        const button = page.getByRole('button', { name: /Download the (partial )?report of cold-batch-3.csv/ })
        const [download] = await Promise.all([page.waitForEvent('download', { timeout: 20000 }), button.click()])
        const saved = path.join(OUT, `report-${download.suggestedFilename()}`)
        await download.saveAs(saved)
        const body = fs.readFileSync(saved, 'utf8')
        check(`[${width}] the report button downloads the job report CSV from the server`, body.split('\n')[0].toLowerCase().startsWith('email'), body.split('\n')[0])
      }
      await context.close()
    }
    }

    // ===========================================================================================
    // The start page, in each state the real server leaves it in.
    // ===========================================================================================
    const COLD = [
      'email,first_name,last_name,country,source',
      ...addr('cold', 5).map((e, i) => `${e},${['Ava', 'Noah', 'Mia', 'Leo', 'Ivy'][i]},${['Reed', 'Cole', 'Lane', 'Park', 'Shaw'][i]},AU,dec-cold`)
    ]
    if (!ONLY) for (const [mode, label] of [
      ['none', 'not-set-up'],
      ['off', 'validator-off'],
      ['unreachable', 'validator-unreachable']
    ]) {
      await setValidator(mode)
      for (const width of WIDTHS) {
        const { context, page } = await newPage(browser, width)
        await open(page, areaUrl('/new'), '[data-testid=new-import-page]')
        await page.waitForSelector('[data-testid=validator-block]')
        if (mode === 'none') await shot(page, '20-new-import-empty', width)
        await page.setInputFiles('input[type=file]', csv(COLD))
        await page.waitForSelector('[data-testid=file-chosen]')
        await page.waitForSelector('[data-testid=this-import]', { timeout: 15000 })
        await shot(page, `21-new-import-cold-${label}`, width, { settle: 800 })
        const block = await page.getByTestId('validator-block').innerText()
        const start = page.getByTestId('start-import')
        check(
          `[${width}] ${label}: cold Start is disabled and says why`,
          (await start.isDisabled()) && (await page.getByTestId('notice-start-blocked').count()) === 1,
          block.replace(/\s+/g, ' ').slice(0, 90)
        )
        if (mode === 'unreachable') {
          check(`[${width}] ${label}: Test connection is offered`, (await page.getByTestId('test-connection').count()) === 1)
          if (width === WIDTHS[0]) {
            const status = await api('GET', `/api/emailValidation.status?workspace_id=${WS}`)
            check(
              `[${width}] the status the page shows is the server's: configured, on, not reachable`,
              status.configured && status.on && status.reachable === false,
              JSON.stringify({ configured: status.configured, on: status.on, reachable: status.reachable, error: status.reachable_error })
            )
            await page.getByTestId('test-connection').click()
            await sleep(3000)
            await shot(page, '22-new-import-test-connection-result', width)
          }
        }
        // The mapping preview shows the first values of each column (addresses are allowed here).
        const preview = await page.getByTestId('match-row-email').innerText()
        check(`[${width}] ${label}: the mapping preview shows the first addresses`, preview.includes('qa+cold0001@example.test'))
        // The dry run is the server's own answer: nothing of this file is staged yet.
        check(
          `[${width}] ${label}: the dry run split is the server's answer`,
          (await page.getByTestId('this-import').innerText()).includes('5 people are new.')
        )
        if (mode === 'unreachable') {
          await page.getByTestId('mode-warm').click()
          await sleep(400)
          check(`[${width}] warm: never blocked`, !(await start.isDisabled()) && (await page.getByTestId('notice-start-blocked').count()) === 0)
          await shot(page, '23-new-import-warm', width)
        }
        await context.close()
      }
    }

    // (QA_ONLY=archive skips everything from here to the archive export.)
    if (ONLY !== 'archive' && ONLY !== 'unchecked') {
    // The flows an import starts, from real automations: live, paused, draft and a segment flow.
    await setValidator('unreachable')
    await ensureSegment('qaaus', 'QA Australians')
    await ensureFlow('Cold campaign', { event_kind: 'list.subscribed', list_id: 'qacold' }, 'live')
    await ensureFlow('Cross-sell', { event_kind: 'list.subscribed', list_id: 'qacross' }, 'paused')
    await ensureFlow('Welcome draft', { event_kind: 'list.subscribed', list_id: 'qacold' }, 'draft')
    await ensureFlow('Segment win-back', { event_kind: 'segment.joined', segment_id: 'qaaus' }, 'live')
    const chooseLists = async (page, ...labels) => {
      await page.getByTestId('list-select').locator('input').first().click()
      for (const label of labels) await page.locator('.ant-select-item-option-content', { hasText: label }).first().click()
      await page.keyboard.press('Escape')
    }
    for (const width of WIDTHS) {
      const { context, page } = await newPage(browser, width)
      await open(page, areaUrl('/new'), '[data-testid=new-import-page]')
      await page.setInputFiles('input[type=file]', csv(COLD))
      await page.waitForSelector('[data-testid=file-chosen]')
      await page.waitForSelector('[data-testid=flows-result]', { timeout: 20000 })
      const before = await page.getByTestId('flows-preview').innerText()
      check(
        `[${width}] with no list chosen the page says the people are added to the CRM only`,
        (await page.getByText('Contacts that pass are added to the CRM only, to no list.').count()) === 1 && (await page.getByText(/added to this list/).count()) === 0
      )
      check(`[${width}] with no list chosen, no live flow starts from the lists (only flows that may start are named)`, !before.includes('Cold campaign'), before.replace(/\s+/g, ' ').slice(0, 140))
      await chooseLists(page, 'Kanga cold', 'Cross-sell')
      await page.waitForSelector('[data-testid=flows-live]', { timeout: 20000 })
      const live = await page.getByTestId('flows-live').innerText()
      check(`[${width}] a real live flow on a chosen list is named, with its trigger`, live.includes('Cold campaign') && live.includes('when someone joins Kanga cold'), live.replace(/\s+/g, ' ').slice(0, 160))
      const paused = await page.getByTestId('flows-paused').innerText()
      check(`[${width}] a real paused flow says people added now won't get it`, paused.includes("Cross-sell is paused: people added now won't get it."), paused)
      check(`[${width}] a real draft starts nobody`, (await page.getByTestId('flows-drafts').innerText()).includes('Welcome draft is a draft: it starts nobody.'))
      check(`[${width}] a real live segment flow may also start`, (await page.getByTestId('flows-may').innerText()).includes('May also start: Segment win-back.'))
      check(`[${width}] the cold choice about people already in the CRM is skip by default`, await page.getByTestId('existing-skip').locator('input').isChecked())
      await shot(page, '60-new-import-flows', width, { settle: 800 })
      if (width === WIDTHS[0]) {
        // The confirmation, through Warm / known (a cold start is blocked here): cancelled, nothing is imported.
        await page.getByTestId('mode-warm').click()
        await page.waitForFunction(() => !document.querySelector('[data-testid=start-import]')?.disabled)
        await page.getByTestId('start-import').click()
        await page.waitForSelector('.ant-modal-confirm')
        const confirm = await page.locator('.ant-modal-confirm').innerText()
        check(`[${width}] the confirmation names the live flow again`, confirm.includes('Cold campaign') && confirm.includes('People will get emails because of it.'), confirm.replace(/\s+/g, ' ').slice(0, 200))
        await shot(page, '61-new-import-confirm', width)
        await page.locator('.ant-modal-confirm').getByRole('button', { name: 'Cancel' }).click()
      }
      await context.close()
    }
    if (!ONLY) {
      const { context, page } = await newPage(browser, WIDTHS[0])
      await open(page, areaUrl(), '[data-testid=imports-table]')
      const lists = await page.getByTestId('imports-table').innerText()
      check('[1440] a job started with two lists shows both in the history', lists.includes('Kanga cold – Dec, Cross-sell'), 'cold-batch-3.csv')
      await context.close()
    }

    // The last word: the flows are read again when Start is pressed. A flow switched on after the page
    // was loaded (here through the API, as another person in another tab would) is named in the
    // confirmation; one switched off since is not. Two clicks at once open one confirmation.
    {
      const width = WIDTHS[0]
      const flowId = async (name) => ((await api('GET', `/api/automations.list?workspace_id=${WS}`)).automations || []).find((a) => a.name === name)?.id
      await ensureFlow('Stale check', { event_kind: 'list.subscribed', list_id: 'qaplayers' }, 'paused')
      const id = await flowId('Stale check')
      const setFlow = (action) => api('POST', `/api/automations.${action}`, { workspace_id: WS, automation_id: id })
      const status = async () => ((await api('GET', `/api/automations.list?workspace_id=${WS}`)).automations || []).find((a) => a.id === id)?.status
      if ((await status()) !== 'paused') await setFlow('pause')

      const { context, page } = await newPage(browser, width)
      const reads = []
      page.on('request', (r) => {
        if (r.url().includes('/api/automations.list')) reads.push(r.url())
      })
      const staged = []
      page.on('request', (r) => {
        if (r.url().includes('/api/contacts.import') && !String(r.postData() || '').includes('"dry_run":true')) staged.push(r.url())
      })
      await open(page, areaUrl('/new'), '[data-testid=new-import-page]')
      await page.setInputFiles('input[type=file]', csv(['email', ...addr('stale', 3)], 'stale-check.csv'))
      await page.waitForSelector('[data-testid=file-chosen]')
      await chooseLists(page, 'Kanga players')
      await page.waitForSelector('[data-testid=flows-paused]', { timeout: 20000 })
      check(`[${width}] the page shows the flow as paused before anyone switches it on`, (await page.getByTestId('flows-paused').innerText()).includes('Stale check is paused'), await page.getByTestId('flows-preview').innerText().then((x) => x.replace(/\s+/g, ' ').slice(0, 120)))
      await page.getByTestId('mode-warm').click()
      await page.waitForFunction(() => !document.querySelector('[data-testid=start-import]')?.disabled)
      check(`[${width}] nothing is shown as live from the players list yet`, (await page.getByTestId('flows-live').count()) === 0)

      // Somebody else switches the flow on; this page still shows it paused.
      await setFlow('activate')
      check(`[${width}] the server now says the flow is live`, (await status()) === 'live', String(await status()))
      check(`[${width}] the page still shows the old answer (paused)`, (await page.getByTestId('flows-paused').count()) === 1)
      const readsBefore = reads.length
      await page.getByTestId('start-import').click()
      await page.waitForSelector('.ant-modal-confirm', { timeout: 20000 })
      const dialog = await page.locator('.ant-modal-confirm').innerText()
      check(`[${width}] Start read the flows again (one more read)`, reads.length === readsBefore + 1, `${reads.length - readsBefore} reads`)
      check(`[${width}] the confirmation names the flow that went live after the page loaded`, dialog.includes('Stale check') && dialog.includes('People will get emails because of it.'), dialog.replace(/\s+/g, ' ').slice(0, 200))
      check(`[${width}] nothing was started before the confirmation was answered`, (await page.getByTestId('unchecked-import').count()) === 0 && staged.length === 0)
      await shot(page, '62-new-import-confirm-stale-flow', width)
      await page.locator('.ant-modal-confirm').getByRole('button', { name: 'Cancel' }).click()
      await page.waitForSelector('.ant-modal-confirm', { state: 'detached', timeout: 10000 })

      // Cancelled: Start works again, and the flow is switched off meanwhile, so the new answer drops it.
      await setFlow('pause')
      await page.getByTestId('start-import').click()
      await page.waitForSelector('.ant-modal-confirm', { timeout: 20000 })
      const again = await page.locator('.ant-modal-confirm').innerText()
      check(`[${width}] a flow switched off since the page loaded is not named any more`, !again.includes('Stale check'), again.replace(/\s+/g, ' ').slice(0, 200))
      await page.locator('.ant-modal-confirm').getByRole('button', { name: 'Cancel' }).click()
      await page.waitForSelector('.ant-modal-confirm', { state: 'detached', timeout: 10000 })

      // Two clicks in the same tick: one confirmation, nothing started twice.
      await setFlow('activate')
      await page.evaluate(() => {
        const button = document.querySelector('[data-testid=start-import]')
        button.click()
        button.click()
      })
      await page.waitForSelector('.ant-modal-confirm', { timeout: 20000 })
      await sleep(1500)
      check(`[${width}] two clicks at once open one confirmation`, (await page.locator('.ant-modal-confirm').count()) === 1, `${await page.locator('.ant-modal-confirm').count()} dialogs`)
      await page.locator('.ant-modal-confirm').getByRole('button', { name: 'Cancel' }).click()
      await page.waitForSelector('.ant-modal-confirm', { state: 'detached', timeout: 10000 })
      check(`[${width}] no import was started by any of these presses`, staged.length === 0 && (await page.getByTestId('unchecked-import').count()) === 0)
      await setFlow('pause')
      check(`[${width}] the test flow is left paused`, (await status()) === 'paused', String(await status()))
      await context.close()
    }


    // Back button: the confirmation goes with the page, and its Start import can not stage the file afterwards.
    {
      const width = WIDTHS[0]
      const { context, page } = await newPage(browser, width)
      const imports = []
      page.on('request', (r) => {
        // The dry run made while Cold was still chosen stages nothing; only an import counts.
        if (r.url().includes('/api/contacts.import') && !String(r.postData() || '').includes('"dry_run":true')) imports.push(String(r.postData() || ''))
      })
      await open(page, areaUrl(), '[data-testid=imports-tab]')
      await page.getByTestId('import-contacts-button').click()
      await page.waitForSelector('[data-testid=new-import-page]')
      await page.setInputFiles('input[type=file]', csv(['email', ...addr('back', 3)], 'back-button.csv'))
      await page.waitForSelector('[data-testid=file-chosen]')
      await chooseLists(page, 'Kanga players')
      await page.getByTestId('mode-warm').click()
      await page.waitForFunction(() => !document.querySelector('[data-testid=start-import]')?.disabled)
      await page.getByTestId('start-import').click()
      await page.waitForSelector('.ant-modal-confirm', { timeout: 20000 })
      await page.goBack()
      await page.waitForSelector('[data-testid=imports-tab]', { timeout: 15000 })
      await page.waitForSelector('.ant-modal-confirm', { state: 'detached', timeout: 5000 }).catch(() => {})
      check(`[${width}] the browser's Back button closes the confirmation with the page`, (await page.locator('.ant-modal-confirm').count()) === 0, page.url())
      await sleep(800)
      check(`[${width}] nothing was imported by going back`, imports.length === 0 && (await page.getByTestId('unchecked-import').count()) === 0, `${imports.length} requests`)
      await context.close()
    }

    // Resume: progress an interrupted session left is offered only for the same import (same rows, lists
    // and matches). The first batch goes to the real server; the second is never answered, as when the
    // tab is closed in the middle of an import.
    {
      const width = WIDTHS[0]
      const file = () => csv(['email,first_name', ...addr('resume', 250).map((e, i) => `${e},Resume${i + 1}`)], 'resume-players.csv')
      const isBatch = (route) => {
        const body = JSON.parse(route.request().postData() || '{}')
        return body.email_check || body.dry_run ? null : body
      }
      const startWarm = async (page, list) => {
        await open(page, areaUrl('/new'), '[data-testid=new-import-page]')
        await page.setInputFiles('input[type=file]', file())
        await page.waitForSelector('[data-testid=file-chosen]')
        await chooseLists(page, list)
        await page.getByTestId('mode-warm').click()
        await page.waitForFunction(() => !document.querySelector('[data-testid=start-import]')?.disabled)
        await page.getByTestId('start-import').click()
        // The segment flow may start: the confirmation comes first.
        const flowsDialog = page.locator('.ant-modal-confirm', { hasText: 'Start this import?' })
        await flowsDialog.waitFor({ timeout: 20000 })
        await flowsDialog.getByRole('button', { name: 'Start import' }).click()
      }
      const interrupt = async (context) => {
        const page = await context.newPage()
        const sent = []
        await page.route('**/api/contacts.import', async (route) => {
          const body = isBatch(route)
          if (!body) return route.continue()
          sent.push(body)
          if (sent.length === 1) return route.continue()
          // never answered
        })
        await startWarm(page, 'Kanga players')
        for (let i = 0; i < 100 && sent.length < 2; i++) await sleep(200)
        const saved = await page.evaluate(() => Object.entries(localStorage).filter(([k]) => k.startsWith('csv_upload_progress_')))
        await page.close()
        return { sent, saved }
      }
      const { context } = await newPage(browser, width)

      // 1. Interrupted after the first batch: progress is saved, with a fingerprint and no address.
      const first = await interrupt(context)
      const [key, value] = first.saved[0] || ['', '{}']
      const progress = JSON.parse(value)
      check(`[${width}] an interrupted import leaves progress for the file (row 100)`, key.endsWith('_resume-players.csv') && progress.currentRow === 100, `${key} row ${progress.currentRow}`)
      check(`[${width}] the progress carries a fingerprint and holds no address`, typeof progress.fingerprint === 'string' && progress.fingerprint.length > 10 && !value.includes('@') && !value.includes('Resume1'), String(progress.fingerprint))

      // 2. The same file into ANOTHER list: not the same import. No question, the old progress is set aside, row 1.
      {
        const page = await context.newPage()
        const sent = []
        await page.route('**/api/contacts.import', async (route) => {
          const body = isBatch(route)
          if (body) sent.push(body)
          return route.continue()
        })
        await startWarm(page, 'Cross-sell')
        await uncheckedDone(page)
        const asked = await page.getByText('Resume Previous Upload').count()
        check(`[${width}] the same file name into another list is not offered Resume`, asked === 0)
        check(`[${width}] it starts at row 1, into the lists of the page`, sent.length === 3 && sent[0].contacts[0].email === 'qa+resume0001@example.test' && sent[0].subscribe_to_lists.join() === 'qacross', `${sent.length} batches, first ${sent[0]?.contacts?.[0]?.email} into ${sent[0]?.subscribe_to_lists}`)
        const left = await page.evaluate(() => Object.keys(localStorage).filter((k) => k.startsWith('csv_upload_progress_')))
        check(`[${width}] the old progress is cleared`, left.length === 0, left.join(','))
        await page.close()
      }

      // 3. Interrupted again, then the same import: Resume is offered and goes on at row 101, in the page's list.
      await interrupt(context)
      {
        const page = await context.newPage()
        const sent = []
        await page.route('**/api/contacts.import', async (route) => {
          const body = isBatch(route)
          if (body) sent.push(body)
          return route.continue()
        })
        // What the real server answers to each batch (it refuses made-up @example.test addresses, so it
        // answers with the rows it received and why each was refused).
        const answers = []
        page.on('response', async (res) => {
          if (!res.url().includes('/api/contacts.import') || res.request().method() !== 'POST') return
          const sentBody = String(res.request().postData() || '')
          if (sentBody.includes('"dry_run":true')) return
          try {
            answers.push(await res.json())
          } catch {
            /* a response that never came */
          }
        })
        await startWarm(page, 'Kanga players')
        const question = page.locator('.ant-modal-confirm', { hasText: 'Resume Previous Upload' })
        await question.waitFor({ timeout: 20000 })
        await shot(page, '63-resume-offered', width)
        check(`[${width}] the same file into the same list is offered Resume`, (await question.getByRole('button', { name: 'Resume' }).count()) === 1)
        await question.getByRole('button', { name: 'Resume' }).click()
        await uncheckedDone(page)
        check(
          `[${width}] Resume goes on at row 101 into the page's list (two batches, rows 101 to 250)`,
          sent.length === 2 && sent[0].contacts[0].email === 'qa+resume0101@example.test' && sent[0].subscribe_to_lists.join() === 'qaplayers',
          `${sent.length} batches, first ${sent[0]?.contacts?.[0]?.email} into ${sent[0]?.subscribe_to_lists}`
        )
        // What the server answers about a row depends on how it is run: with the address check's DNS rules on, a made-up
        // @example.test address is rejected (no such domain); with them off (ADDRESS_CHECK_DNS=false, as the harness runs it) it is
        // accepted (an operation). Either way every row it received is answered once, in order, so the answers are read as one list.
        const answered = answers.flatMap((a) => [...(a.operations ?? []).map((o) => o.email), ...(a.rejected ?? []).map((r) => r.email)])
        const expected = Array.from({ length: 150 }, (_, i) => `qa+resume${String(i + 101).padStart(4, '0')}@example.test`)
        const batches = sent.map((b) => `${b.contacts.length} rows ${b.contacts[0]?.email}..${b.contacts[b.contacts.length - 1]?.email}`).join(' | ')
        const kinds = answers.map((a) => `${a.operations?.length ?? 0} accepted/${a.rejected?.length ?? 0} rejected`).join(' + ')
        check(
          `[${width}] the real server received rows 101 to 250 and none before`,
          answers.length === 2 && answered.length === 150 && expected.every((email) => answered.includes(email)),
          `sent: ${batches}; answered: ${kinds}`
        )
        await page.close()
      }
      await context.close()
    }

    if (!ONLY) {
    // Duplicate states, from the real dry run: a job already holds these addresses.
    await setValidator('unreachable')
    const DUP = addr('dup', 6)
    if (!(await jobs()).some((j) => j.name === 'earlier-dup-import.csv')) await stageJob('earlier-dup-import.csv', DUP.slice(0, 4))
    for (const width of WIDTHS) {
      const { context, page } = await newPage(browser, width)
      await open(page, areaUrl('/new'), '[data-testid=new-import-page]')
      await page.setInputFiles('input[type=file]', csv(['email', ...DUP], 'second-pass.csv'))
      await page.waitForSelector('[data-testid=notice-already-in-job]', { timeout: 20000 })
      const text = await page.getByTestId('duplicate-notices').innerText()
      check(`[${width}] the real dry run says 4 of 6 addresses are already in an import`, text.includes('4 of 6 addresses are already in an import'), text.replace(/\s+/g, ' ').slice(0, 120))
      await shot(page, '30-new-import-already-in-job', width, { settle: 800 })
      await page.getByRole('radio', { name: /Import all anyway/ }).click()
      // The server is asked again with the flag; its new_rows is what Start says (the six, none of them a contact or suppressed).
      await page.waitForFunction(() => document.querySelector('[data-testid=start-import]')?.textContent?.includes('(6 addresses)'), null, { timeout: 20000 })
      check(`[${width}] choosing Import all anyway is reflected on Start, from the server's own answer for it`, (await page.getByTestId('start-import').innerText()).includes('(6 addresses)'))
      await context.close()
    }
    // The same file again: the real server finds it by content.
    {
      const width = WIDTHS[0]
      const { context, page } = await newPage(browser, width)
      await open(page, areaUrl('/new'), '[data-testid=new-import-page]')
      await page.setInputFiles('input[type=file]', csv(['email', ...DUP.slice(0, 4)], 'earlier-dup-import-again.csv'))
      await page.waitForSelector('[data-testid=notice-same-file]', { timeout: 20000 })
      const text = await page.getByTestId('notice-same-file').innerText()
      check(`[${width}] the same file is found by its content`, text.includes('This file was already imported') && text.includes('earlier-dup-import.csv'), text.replace(/\s+/g, ' ').slice(0, 160))
      await shot(page, '31-new-import-same-file', width, { settle: 800 })
      await context.close()
    }

    // File problems, read in the browser.
    for (const width of WIDTHS) {
      const { context, page } = await newPage(browser, width)
      await open(page, areaUrl('/new'), '[data-testid=new-import-page]')
      await page.setInputFiles('input[type=file]', { name: 'empty.csv', mimeType: 'text/csv', buffer: Buffer.from('') })
      await page.waitForSelector('[data-testid=file-problem-empty]')
      await shot(page, '40-new-import-file-empty', width)
      await page.setInputFiles('input[type=file]', {
        name: 'cold-batch.xlsx',
        mimeType: 'application/vnd.openxmlformats-officedocument.spreadsheetml.sheet',
        buffer: Buffer.from('PK')
      })
      await page.waitForSelector('[data-testid=file-problem-excel]')
      await shot(page, '41-new-import-file-excel', width)
      await page.setInputFiles('input[type=file]', csv(['id,name,city,state,zip,note', '1,Ava,Perth,WA,6000,x', '2,Noah,Hobart,TAS,7000,y'], 'no-email.csv'))
      await page.waitForSelector('[data-testid=file-problem-no-email]')
      check(`[${width}] a file with no email column says so, and Start is disabled`, await page.getByTestId('start-import').isDisabled())
      await shot(page, '42-new-import-file-no-email', width)
      await context.close()
    }

    // Warm / known from the same page: today's import runs, against the real server.
    {
      const width = WIDTHS[0]
      const { context, page } = await newPage(browser, width)
      await open(page, areaUrl('/new'), '[data-testid=new-import-page]')
      await page.setInputFiles('input[type=file]', csv(['email,first_name', ...addr('warm', 4).map((e, i) => `${e},Warm${i + 1}`)], 'known-players.csv'))
      await page.waitForSelector('[data-testid=file-chosen]')
      await page.getByTestId('mode-warm').click()
      await page.getByTestId('start-import').click()
      // A flow that may start (the segment one) asks for a confirmation first.
      const confirmDialog = page.locator('.ant-modal-confirm')
      if (await confirmDialog.waitFor({ timeout: 5000 }).then(() => true, () => false)) {
        await confirmDialog.getByRole('button', { name: 'Start import' }).click()
      }
      await uncheckedDone(page)
      await shot(page, '50-warm-import-done', width)
      const ran = await page.getByTestId('unchecked-import').innerText()
      check(
        `[${width}] Warm / known runs today's import from the start page, with no second file step`,
        ran.includes('4 of 4 done') && (await page.locator('input[type=file]').count()) === 0,
        ran.replace(/\s+/g, ' ').slice(0, 140)
      )
      await context.close()
    }
    }


    }

    // ===========================================================================================
    // The archive export (the CSV download of the Metabase model, 76 columns) on the start page: matched by itself,
    // the rest folded, the values the flows need, the people left out, then a real cold import read back through the API.
    // ===========================================================================================
    if (!ONLY || ONLY === 'archive') {
      const REACHER = process.env.REACHER_TEST_URL || ''
      check('the container has a Reacher that answers as the validator (the throwaway stock one, never the live checker)', Boolean(REACHER), 'REACHER_TEST_URL is empty: run with pgmailreacher')
      const HEADERS = ['EmailNormalized', 'Email', 'EmailDomain', 'PrimaryBrand', 'FirstName', 'MiddleName', 'Surname', 'Gender', 'DateOfBirth', 'AgeAtDataEnd', 'PhoneNumber', 'City', 'State', 'Postcode', 'CountryCode', 'Country', 'Language', 'Currency', 'Accounts', 'Brands', 'OnBothBrands', 'Rr Accounts', 'Tp Accounts', 'Rr UserId', 'Tp UserId', 'FirstRegisteredDt', 'FirstDepositDt', 'LastDepositDt', 'LastWithdrawDt', 'LastTransactionDt', 'LastPlayDt', 'LastBonusDt', 'Deposits ($)', 'DepositCount', 'Deposits30d ($)', 'Deposits90d ($)', 'WithdrawalsNet ($)', 'NetCash ($)', 'BonusGranted ($)', 'BonusCount', 'Ggr ($)', 'NGRApprox ($)', 'LifetimeWagered ($)', 'ActiveDays', 'BalanceAtDataEnd ($)', 'Rr Deposits ($)', 'Tp Deposits ($)', 'Rr NetCash ($)', 'Tp NetCash ($)', 'Rr Ggr ($)', 'Tp Ggr ($)', 'Rr VipTier', 'Tp VipTier', 'MaxVipPoints', 'LifecycleStage', 'NetCashBand', 'SelfExcludedEver', 'IsSelfExcluded', 'SelfExclusionEndDate', 'AnyDisabled', 'AllDisabled', 'IsFlaggedForFraud', 'IsTestingUser', 'IsDemoAccount', 'BonusIneligible', 'EmailConfirmed', 'PhoneConfirmed', 'UsedCard', 'UsedBankAccount', 'UsedCrypto', 'EverOnVpn', 'Rr PaymentMethods', 'Tp PaymentMethods', 'Rr Affiliate', 'Tp Affiliate', 'Marketable']
      const HIDDEN = ['Marketable', 'AgeAtDataEnd', 'AnyDisabled', 'AllDisabled', 'IsFlaggedForFraud', 'IsTestingUser', 'IsDemoAccount', 'SelfExcludedEver', 'IsSelfExcluded', 'SelfExclusionEndDate']
      const KEEPS = { Marketable: 'true', AgeAtDataEnd: '34', AnyDisabled: 'false', AllDisabled: 'false', IsFlaggedForFraud: 'false', IsTestingUser: 'false', IsDemoAccount: 'false', SelfExcludedEver: 'false', IsSelfExcluded: 'false' }
      const cell = (value) => (/[",\n]/.test(value) ? `"${value.replace(/"/g, '""')}"` : value)
      const asCsv = (rows) => rows.map((row) => row.map(cell).join(',')).join('\n')
      /** Made-up people in the archive's columns; `change(i)` sets other values for person i. */
      const people = (count, domain, prefix, change = () => ({})) =>
        Array.from({ length: count }, (_, i) => {
          const n = String(i + 1).padStart(prefix === 'perf' ? 5 : 4, '0')
          const value = {
            EmailNormalized: `qa+${prefix}${n}@${domain}`, Email: `Qa+${prefix}${n}@${domain}`, EmailDomain: domain, PrimaryBrand: 'Royal Reels', FirstName: 'Zoë',
            Surname: `Tester${n}`, PhoneNumber: '0400000000', City: 'Brisbane', State: 'QLD', Postcode: '4000', CountryCode: 'AU', Country: 'Australia', Language: 'English',
            Brands: 'Royal Reels', 'Deposits ($)': '49,998.75', DepositCount: '12', Gender: 'F', DateOfBirth: '1990-01-01', 'Rr UserId': `1000${n}`,
            'Rr PaymentMethods': 'card', 'BalanceAtDataEnd ($)': '5.00', ...KEEPS, ...change(i)
          }
          return HEADERS.map((header) => value[header] ?? '')
        })
      const archiveFile = (rows, name) => csv([asCsv([HEADERS, ...rows])], name)
      const KANGA = { custom_string_3: 'Self-excluded', custom_string_4: 'Marketing allowed', custom_string_5: 'Account disabled', custom_string_6: 'Archive brand', custom_number_6: 'Archive deposits (A$)', custom_number_7: 'Archive deposit count', custom_json_1: 'Tags' }
      await api('POST', '/api/workspaces.setCustomFieldLabels', { workspace_id: WS, custom_field_labels: KANGA })

      // The container's own stock Reacher answers, so a cold import can start. Yahoo's checks are off, so a made-up yahoo.com
      // address is added without a check, and real insertion is proven on the test server.
      const stored = (await api('GET', `/api/workspaces.get?id=${WS}`)).workspace.integrations.find((i) => i.type === 'email_validation')
      const settings = { endpoint_url: REACHER, enabled: true, pace_per_minute: 60, daily_cap: 100000, unknown_retry_minutes: 30, groups: { yahoo: { method: 'off' }, microsoft: { method: 'off' } } }
      const body = { workspace_id: WS, name: 'Email validation', email_validation_settings: settings }
      if (stored) await api('POST', '/api/workspaces.updateIntegration', { ...body, integration_id: stored.id })
      else await api('POST', '/api/workspaces.createIntegration', { ...body, type: 'email_validation' })
      let reachable = false
      for (let i = 0; i < 20 && !reachable; i++) {
        const now = (await api('GET', `/api/workspaces.get?id=${WS}`)).workspace.integrations.find((x) => x.type === 'email_validation')
        await raw('POST', '/api/emailValidation.testConnection', { workspace_id: WS, integration_id: now.id })
        reachable = (await api('GET', `/api/emailValidation.status?workspace_id=${WS}`)).reachable === true
        if (!reachable) await sleep(1500)
      }
      check('the validator answers (the container\'s own Reacher), so a cold import can start', reachable)
      // A provider whose checks are off adds its people as "not checked" only once the worker has seen it off for five minutes
      // (the server's grace): a first job makes it look now, and the import below waits for the grace to pass.
      await api('POST', '/api/contacts.import', { workspace_id: WS, email_check: 'verified', verified_name: 'grace-start.csv', import_all_anyway: true, contacts: [{ email: 'qa+grace0001@yahoo.com' }] })

      const SIZE = 463
      const NOT_MARKETABLE = 172
      const rows463 = people(SIZE, 'yahoo.com', 'arc', (i) => (i < NOT_MARKETABLE ? { Marketable: 'false' } : {}))
      const kept = rows463.slice(NOT_MARKETABLE)
      // A flow that may start (the segment one of an earlier part of this script) asks for a confirmation first.
      const pressStart = async (page) => {
        await page.getByTestId('start-import').click()
        const dialog = page.locator('.ant-modal-confirm')
        if (await dialog.waitFor({ timeout: 4000 }).then(() => true, () => false)) await dialog.getByRole('button', { name: 'Start import' }).click()
      }
      const ready = async (page) => page.waitForFunction(() => !document.querySelector('[data-testid=start-import]')?.disabled, null, { timeout: 60000 })
      // A column set to "Not imported" by hand: typed into the select and chosen with Enter (a click on the option is lost when the page redraws).
      const notImported = async (page, header) => {
        const done = (h) => document.querySelector(`[data-testid="match-row-${h}"] .ant-select-content`)?.textContent === 'Not imported'
        for (let attempt = 0; attempt < 4; attempt++) {
          await page.getByTestId(`match-row-${header}`).getByRole('combobox').click()
          await page.keyboard.type('Not imported')
          await page.keyboard.press('Enter')
          if (await page.waitForFunction(done, header, { timeout: 4000 }).then(() => true, () => false)) return
          await page.keyboard.press('Escape')
        }
        throw new Error(`could not set ${header} to Not imported`)
      }
      const selected = (page, header) => page.getByTestId(`match-row-${header}`).locator('.ant-select-content').innerText()

      for (const width of [1440, 1728, 390, 360]) {
        const { context, page } = await newPage(browser, width)
        const dry = []
        page.on('request', (r) => {
          if (r.url().includes('/api/contacts.import')) dry.push(String(r.postData() || ''))
        })
        await open(page, areaUrl('/new'), '[data-testid=new-import-page]')
        await page.setInputFiles('input[type=file]', archiveFile(rows463, 'archive-463.csv'))
        await page.waitForSelector('[data-testid=left-out]', { timeout: 30000 })
        await page.waitForSelector('[data-testid=this-import]', { timeout: 30000 })
        await shot(page, '70-archive-matched', width, { settle: 800 })
        const matching = await page.getByTestId('match-columns').innerText()

        const matched = {
          EmailNormalized: 'Email', FirstName: 'First Name', Surname: 'Last Name', PhoneNumber: 'Phone', CountryCode: 'Country', State: 'State', Postcode: 'Postcode',
          Language: 'Language', Brands: 'Archive brand', 'Deposits ($)': 'Archive deposits (A$)', DepositCount: 'Archive deposit count'
        }
        const got = {}
        for (const header of Object.keys(matched)) got[header] = await selected(page, header)
        check(`[${width}] the columns the CRM has a field for are matched by themselves`, JSON.stringify(got) === JSON.stringify(matched), JSON.stringify(got))
        check(`[${width}] only those 11 columns are listed, the other address column and the country with full names are not`, (await page.locator('[data-testid^=match-row-]').count()) === 11 && (await page.getByTestId('match-row-Email').count()) === 0)
        const folded = await page.getByTestId('folded-columns').innerText()
        check(`[${width}] the rest is folded into one line (76 columns, 10 that only leave people out, 11 matched)`, /55 columns are not imported/.test(folded), folded.replace(/\s+/g, ' '))
        check(`[${width}] the columns that leave people out are not in the matching at all`, HIDDEN.every((header) => !matching.includes(header)) && !/Only used to leave/.test(matching), '')
        const closedHeight = (await page.getByTestId('match-columns').boundingBox()).height
        const notice = await page.getByTestId('left-out').innerText()
        check(`[${width}] the page says "172 of 463 people are left out before anything is sent." with the reason by number`, notice.includes('172 of 463 people are left out before anything is sent.') && notice.includes('172 people marked as not marketable in the archive are left out'), notice.replace(/\s+/g, ' '))
        const pageText = await page.locator('body').innerText()
        check(`[${width}] no address of a person who is left out is on the page`, !/qa\+arc0(0[0-9][0-9]|1[0-6][0-9]|17[0-2])@/.test(pageText))
        const box = await page.getByTestId('fixed-values').innerText()
        check(`[${width}] the box offers the three values, ticked`, box.includes('Set for everybody in this file: Self-excluded: false, Marketing allowed: true, Account disabled: false.') && box.includes('The emails of a flow only go to people with these values.') && (await page.getByTestId('fixed-values').getByRole('checkbox').isChecked()), box.replace(/\s+/g, ' ').slice(0, 160))
        const split = await page.getByTestId('this-import').innerText()
        check(`[${width}] the dry run (the server's own answer) counts the 291 people who are left`, split.includes('291 people are new.'), split.replace(/\s+/g, ' ').slice(0, 90))
        const dryBodies = dry.map((b) => JSON.parse(b)).filter((b) => b.dry_run)
        check(`[${width}] the dry run sent only the 291 people who are left, addresses only`, dryBodies.length >= 1 && dryBodies[0].contacts.length === 291 && dryBodies[0].contacts.every((c) => Object.keys(c).join() === 'email') && !dryBodies[0].contacts.some((c) => /arc0(0[0-9][0-9]|1[0-6][0-9]|17[0-2])@/.test(c.email)), `${dryBodies.length} dry runs, ${dryBodies[0]?.contacts.length} contacts`)
        await page.getByTestId('folded-columns').getByRole('button', { name: 'Show them' }).click()
        await sleep(300)
        const opened = await page.locator('[data-testid^=match-row-]').count()
        const openedText = await page.getByTestId('match-columns').innerText()
        check(`[${width}] Show them opens the 55 other columns to be matched by hand, and still not the columns that leave people out`, opened === 66 && HIDDEN.every((header) => !openedText.includes(header)), `${opened} rows`)
        const openHeight = (await page.getByTestId('match-columns').boundingBox()).height
        check(`[${width}] the page is not long: the folded matching is under a fifth of the same matching opened (${Math.round(closedHeight)} px against ${Math.round(openHeight)} px)`, closedHeight * 5 < openHeight)
        await shot(page, '71-archive-fold-open', width, { settle: 500 })
        await page.getByTestId('folded-columns').getByRole('button', { name: 'Hide them' }).click()
        await context.close()
      }

      // The file of 24,500 people still previews in about a second.
      {
        const { context, page } = await newPage(browser, 1440)
        await open(page, areaUrl('/new'), '[data-testid=new-import-page]')
        const big = archiveFile(people(24500, 'example.test', 'perf', (i) => (i % 7 === 0 ? { IsTestingUser: 'true' } : {})), 'archive-24500.csv')
        const t0 = Date.now()
        await page.setInputFiles('input[type=file]', big)
        await page.waitForSelector('[data-testid=left-out]', { timeout: 60000 })
        const ms = Date.now() - t0
        const text = await page.getByTestId('left-out').innerText()
        check('a file of 24,500 people is read, matched and counted in about a second', ms < 4000 && text.includes('3,500 of 24,500 people are left out'), `${ms} ms; ${text.replace(/\s+/g, ' ').slice(0, 80)}`)
        await shot(page, '72-archive-24500', 1440, { settle: 300 })
        await context.close()
      }

      // The cold import against the real server: only the 291 people are staged, with the three values; read back through the API.
      let jobId = ''
      {
        const width = 1440
        const { context, page } = await newPage(browser, width)
        const sent = []
        page.on('request', (r) => {
          if (r.url().includes('/api/contacts.import') && !String(r.postData() || '').includes('"dry_run":true')) sent.push(JSON.parse(String(r.postData() || '{}')))
        })
        await open(page, areaUrl('/new'), '[data-testid=new-import-page]')
        await page.setInputFiles('input[type=file]', archiveFile(rows463, 'archive-463.csv'))
        await page.waitForSelector('[data-testid=this-import]', { timeout: 30000 })
        // By hand: the phone is not wanted.
        await notImported(page, 'PhoneNumber')
        await ready(page)
        await pressStart(page)
        await page.waitForURL(/\/contacts\/import\/jobs\//, { timeout: 60000 })
        check('Start stages the import on the real server and opens its page', /\/jobs\//.test(page.url()), page.url())
        const staged = sent[0]
        check('the real start carried only the 291 people who are left, with the three values and number fields as numbers', staged && staged.contacts.length === 291 && staged.contacts.every((c) => c.custom_string_3 === 'false' && c.custom_string_4 === 'true' && c.custom_string_5 === 'false' && c.custom_number_6 === 49998.75 && c.custom_number_7 === 12 && c.language === 'en' && c.country === 'AU' && !('phone' in c)), JSON.stringify(staged?.contacts?.[0]))
        const everything = JSON.stringify(sent)
        check('no value of a column that leaves people out is in the request', !/marketable|AgeAtDataEnd|IsTesting|IsDemo|AnyDisabled|AllDisabled|SelfExclu|IsFlagged/i.test(everything) && !/arc0(0[0-9][0-9]|1[0-6][0-9]|17[0-2])@/.test(everything))
        jobId = page.url().split('/jobs/')[1] || ''
        await context.close()
      }
      // Wait for the job to finish, then read the stored contacts back.
      let job
      // The five minutes of the off grace may still have to pass: wait for up to 12 minutes.
      for (let i = 0; i < 144; i++) {
        job = (await api('GET', `/api/emailValidation.job?workspace_id=${WS}&job_id=${jobId}`)).job
        if (job && ['finished', 'failed', 'cancelled'].includes(job.state)) break
        await sleep(5000)
      }
      check('the import finishes on the real server', job?.state === 'finished', JSON.stringify({ state: job?.state, waiting: job?.waiting_reason, counts: job?.counts }))
      const byEmail = async (email) => raw('GET', `/api/contacts.getByEmail?workspace_id=${WS}&email=${encodeURIComponent(email)}`)
      const first = await byEmail('qa+arc0173@yahoo.com')
      const c = first.json.contact || {}
      check('a stored person has the fields, the three values and the numbers, read back through the API', first.status === 200 && c.first_name === 'Zoë' && c.last_name === 'Tester0173' && c.country === 'AU' && c.language === 'en' && c.state === 'QLD' && c.postcode === '4000' && c.custom_string_3 === 'false' && c.custom_string_4 === 'true' && c.custom_string_5 === 'false' && c.custom_string_6 === 'Royal Reels' && Number(c.custom_number_6) === 49998.75 && Number(c.custom_number_7) === 12, JSON.stringify(c).slice(0, 400))
      check('the phone the person unmatched by hand was not stored', !c.phone)
      check('a stored person carries no value of a forbidden column (no date of birth, gender, balance, user id, payment methods)', !c.custom_datetime_6 && !c.custom_string_9 && !/1990-01-01|card|1000\d{4}/.test(JSON.stringify(c)), '')
      const last = await byEmail('qa+arc0463@yahoo.com')
      check('the last of the 291 is stored too', last.status === 200)
      for (const left of ['qa+arc0001@yahoo.com', 'qa+arc0172@yahoo.com']) {
        check(`${left} was left out: not in the CRM`, (await byEmail(left)).status === 404)
      }
      let stored291 = 0
      let cursor = ''
      for (let i = 0; i < 10; i++) {
        const page100 = await api('GET', `/api/contacts.list?workspace_id=${WS}&country=AU&limit=100${cursor ? `&cursor=${encodeURIComponent(cursor)}` : ''}`)
        stored291 += (page100.contacts || []).filter((x) => x.email.startsWith('qa+arc')).length
        cursor = page100.next_cursor || ''
        if (!cursor) break
      }
      check('exactly the 291 people who were left are in the CRM, none of the 172', stored291 === 291, String(stored291))

      // Remembered: the same headers in another order, in another file, come with the matching of last time.
      {
        const { context, page } = await newPage(browser, 1440)
        await open(page, areaUrl('/new'), '[data-testid=new-import-page]')
        await page.setInputFiles('input[type=file]', archiveFile(people(3, 'yahoo.com', 'rem'), 'archive-again.csv'))
        await page.waitForSelector('[data-testid=match-columns]')
        check('a browser that has imported nothing before matches by itself and does not say "as last time"', (await page.getByTestId('matched-as-before').count()) === 0)
        await notImported(page, 'PhoneNumber')
        await ready(page)
        await pressStart(page)
        await page.waitForURL(/\/contacts\/import\/jobs\//, { timeout: 60000 })
        await page.goto(areaUrl('/new'), { waitUntil: 'domcontentloaded' })
        await page.waitForSelector('[data-testid=new-import-page]')
        // The same headers, shuffled, with other people.
        const order = [...HEADERS.keys()].reverse()
        const shuffled = [order.map((i) => HEADERS[i]), ...people(3, 'yahoo.com', 'rem2').map((row) => order.map((i) => row[i]))]
        await page.setInputFiles('input[type=file]', csv([asCsv(shuffled)], 'archive-shuffled.csv'))
        await page.waitForSelector('[data-testid=matched-as-before]', { timeout: 15000 })
        check('the next file with the same headers (in another order) is matched as the last one ended, and says so', (await page.getByTestId('matched-as-before').innerText()).includes('Matched as last time.') && (await page.getByTestId('match-row-PhoneNumber').count()) === 0)
        const storedKey = await page.evaluate(() => Object.entries(localStorage).filter(([k]) => k.startsWith('notifuse.import.matches.')))
        check('what the browser remembers is header names and field keys only, no value and no address', storedKey.length === 1 && !/@|yahoo|Tester|qa\+/.test(storedKey[0][1]), storedKey.map(([k, v]) => `${k} ${v.length} chars`).join(';'))
        await shot(page, '73-archive-matched-as-last-time', 1440, { settle: 500 })
        await page.getByTestId('matched-as-before').getByRole('button', { name: 'Match again' }).click()
        await sleep(300)
        check('Match again goes back to the automatic matching', (await page.getByTestId('matched-as-before').count()) === 0 && (await page.getByTestId('match-row-PhoneNumber').count()) === 1)
        await context.close()
      }

      // By person, not by row: the same address on two rows (Royal Reels self-excluded, Pokies not) is one person, left out on both
      // rows, and the address does not reach the server (the dry run and the start are read from the requests the browser sends).
      {
        const { context, page } = await newPage(browser, 1440)
        const bodies = []
        page.on('request', (r) => {
          if (r.url().includes('/api/contacts.import')) bodies.push(JSON.parse(String(r.postData() || '{}')))
        })
        await open(page, areaUrl('/new'), '[data-testid=new-import-page]')
        const dupRows = people(3, 'yahoo.com', 'dup', (i) =>
          i === 0 ? { IsSelfExcluded: 'true', PrimaryBrand: 'Royal Reels' } : i === 1 ? { EmailNormalized: 'qa+dup0001@yahoo.com', Email: 'Qa+Dup0001@yahoo.com', PrimaryBrand: 'Pokies' } : {}
        )
        await page.setInputFiles('input[type=file]', archiveFile(dupRows, 'archive-same-person.csv'))
        await page.waitForSelector('[data-testid=left-out]', { timeout: 30000 })
        await page.waitForSelector('[data-testid=this-import]', { timeout: 30000 })
        const said = await page.getByTestId('left-out').innerText()
        check('a person on two rows, left out on one, is counted once: "1 of 2 people" (people, not rows)', said.includes('1 of 2 people is left out before anything is sent.'), said.replace(/\s+/g, ' ').slice(0, 120))
        const dry = bodies.filter((b) => b.dry_run)
        check('the dry run carries only the other person: the address of the two rows does not reach the server', dry.length >= 1 && dry.every((b) => b.contacts.length === 1 && b.contacts[0].email === 'qa+dup0003@yahoo.com'), JSON.stringify(dry.map((b) => b.contacts)))
        await ready(page)
        await pressStart(page)
        await page.waitForURL(/\/contacts\/import\/jobs\//, { timeout: 60000 })
        const staged = bodies.filter((b) => !b.dry_run)
        check('the start carries only the other person either', staged.length === 1 && staged[0].contacts.length === 1 && staged[0].contacts[0].email === 'qa+dup0003@yahoo.com', JSON.stringify(staged.map((b) => b.contacts?.map((c) => c.email))))
        check('no request of this page names the address of the two rows', !/dup0001/i.test(JSON.stringify(bodies)))
        await context.close()
      }

      // The CRM names, with Kanga's labels: the file as Metabase now writes it, and the same one with the technical names.
      for (const [label, header] of [['CRM names', ['Email', 'First Name', 'Last Name', 'Phone', 'Country', 'State', 'Postcode', 'Self-excluded', 'Marketing allowed', 'Account disabled', 'Archive brand', 'Archive deposits (A$)', 'Archive deposit count', 'Tags']], ['technical names', ['email', 'first_name', 'last_name', 'phone', 'country', 'state', 'postcode', 'custom_string_3', 'custom_string_4', 'custom_string_5', 'custom_string_6', 'custom_number_6', 'custom_number_7', 'custom_json_1']]]) {
        for (const width of [1440, 390]) {
          const { context, page } = await newPage(browser, width)
          await open(page, areaUrl('/new'), '[data-testid=new-import-page]')
          const line = ['qa+nm0001@yahoo.com', 'Ava', 'Reed', '0400000001', 'AU', 'QLD', '4000', 'false', 'true', 'false', 'Royal Reels', '1,250.50', '3', '["archive_rr"]']
          await page.setInputFiles('input[type=file]', csv([asCsv([header, line])], `metabase-${label.replace(' ', '-')}.csv`))
          await page.waitForSelector('[data-testid=match-columns]')
          await sleep(500)
          const text = await page.getByTestId('match-columns').innerText()
          check(`[${width}] a file with ${label}: all 14 columns are matched, nothing folded, no technical name on the page`, (await page.locator('[data-testid^=match-row-]').count()) === 14 && (await page.getByTestId('folded-columns').count()) === 0 && !/custom_(string|number|json)_\d/.test(text) && (await page.getByTestId('fixed-values').count()) === 0, text.replace(/\s+/g, ' ').slice(0, 120))
          if (label === 'technical names') {
            check(`[${width}] the technical key is only the hint on hover`, (await page.locator('[data-testid^=match-row-] [title="custom_string_3"]').count()) === 1)
            await shot(page, '74-archive-technical-names', width, { settle: 300 })
          } else if (width === 1440) await shot(page, '74-archive-crm-names', width, { settle: 300 })
          await context.close()
        }
      }

      // Every import button leads to the start page; the one of a list chooses it.
      {
        const width = 1440
        const { context, page } = await newPage(browser, width)
        await open(page, `${BASE}/console/workspace/${WS}/contacts`, '[data-testid=nav-menu-button], .ant-menu')
        await page.getByRole('button', { name: 'CSV' }).hover()
        await page.locator('.ant-dropdown-menu-item', { hasText: 'Import' }).click()
        await page.waitForSelector('[data-testid=new-import-page]', { timeout: 20000 })
        check('the Import entry of the Contacts page opens the start page', page.url().endsWith('/contacts/import/new'), page.url())
        await page.goto(`${areaUrl('/new')}?list=qaplayers`, { waitUntil: 'domcontentloaded' })
        await page.waitForSelector('[data-testid=new-import-page]')
        await page.waitForFunction(() => document.body.innerText.includes('Contacts that pass are added to this list.'), null, { timeout: 15000 })
        check('?list=<id> chooses that list on the page', true)
        await page.goto(`${areaUrl('/new')}?list=nosuchlist`, { waitUntil: 'domcontentloaded' })
        await page.waitForSelector('[data-testid=new-import-page]')
        await sleep(1500)
        check('an id that is not a list of the workspace is ignored', (await page.locator('body').innerText()).includes('to no list'))
        await open(page, `${BASE}/console/workspace/${WS}/lists`, '.ant-card, .ant-empty, [data-testid=lists-page]')
        const importIcons = page.locator('button:has(.anticon-upload)')
        await importIcons.first().waitFor({ timeout: 15000 })
        await importIcons.first().click()
        await page.waitForSelector('[data-testid=new-import-page]', { timeout: 20000 })
        check('the Import button of a list opens the start page with that list chosen', /\/contacts\/import\/new\?list=/.test(page.url()), page.url())
        await context.close()
      }
    }


    // ===========================================================================================
    // The two imports Adrian made on 12 December: the file without checks and without a list, then the same file as a cold
    // import into a list, with "Skip them" left as it is. Every text on the way is read; then "Update them", after which
    // the list holds the people. Made-up yahoo.com addresses (their checks are off, so they are added without a checker).
    // ===========================================================================================
    if (!ONLY || ONLY === 'archive') {
      await ensureList('qadeposits', 'Deposits 5000-5050')
      const N = 30
      const file = (name) => csv(['email,first_name,language', ...Array.from({ length: N }, (_, i) => `qa+adr${String(i + 1).padStart(4, '0')}@yahoo.com,Adr${i + 1},English`)], name)
      const known = Array.from({ length: N }, (_, i) => `qa+adr${String(i + 1).padStart(4, '0')}@yahoo.com`)
      const inList = async () => {
        let count = 0
        let cursor = ''
        for (let i = 0; i < 10; i++) {
          const answer = await api('GET', `/api/contacts.list?workspace_id=${WS}&list_id=qadeposits&limit=100${cursor ? `&cursor=${encodeURIComponent(cursor)}` : ''}`)
          count += (answer.contacts || []).filter((c) => c.email.startsWith('qa+adr')).length
          cursor = answer.next_cursor || ''
          if (!cursor) break
        }
        return count
      }
      const settle = async (jobId) => {
        let job
        for (let i = 0; i < 120; i++) {
          job = (await api('GET', `/api/emailValidation.job?workspace_id=${WS}&job_id=${jobId}`)).job
          if (['finished', 'failed', 'cancelled'].includes(job.state)) break
          await sleep(1500)
        }
        return job
      }
      for (const width of [1440, 390]) {
        // A fresh set of made-up people for each width: the prefix changes with the width.
        const prefix = `adr${width}`
        const rows = Array.from({ length: N }, (_, i) => `qa+${prefix}${String(i + 1).padStart(4, '0')}@yahoo.com,Adr${i + 1},English`)
        const upload = (name) => csv(['email,first_name,language', ...rows], name)
        const addresses = rows.map((row) => row.split(',')[0])
        const { context, page } = await newPage(browser, width)

        // 1. Warm, no list: the confirmation says it, in one dialog.
        await open(page, areaUrl('/new'), '[data-testid=new-import-page]')
        await page.setInputFiles('input[type=file]', upload(`deposits-${prefix}.csv`))
        await page.waitForSelector('[data-testid=file-chosen]')
        check(`[${width}] Cold (verified) is chosen to begin with`, await page.getByTestId('mode-cold').locator('input[type=radio]').isChecked())
        await page.getByTestId('mode-warm').click()
        await page.waitForFunction(() => !document.querySelector('[data-testid=start-import]')?.disabled)
        await page.getByTestId('start-import').click()
        const dialog = page.locator('.ant-modal-confirm')
        await dialog.waitFor({ timeout: 20000 })
        const said = await dialog.innerText()
        check(`[${width}] a warm import into no list asks first, in one dialog, and says nobody is checked and no list is chosen`, (await dialog.count()) === 1 && said.includes('Start this import?') && said.includes('These people are added without checking their mailboxes.') && said.includes("No list is chosen. Flows that start from a list won't email these people."), said.replace(/\s+/g, ' ').slice(0, 260))
        await shot(page, '80-warm-no-list-confirmation', width, { settle: 400 })
        await dialog.getByRole('button', { name: 'Start import' }).click()
        await uncheckedDone(page)
        const stored = await raw('GET', `/api/contacts.getByEmail?workspace_id=${WS}&email=${encodeURIComponent(addresses[0])}`)
        check(`[${width}] the warm import added the people to the CRM, into no list`, stored.status === 200 && (stored.json.contact?.contact_lists || []).length === 0, `${stored.status}`)
        check(`[${width}] a language written out is stored as its code`, stored.json.contact?.language === 'en', String(stored.json.contact?.language))
        await page.keyboard.press('Escape')

        // 2. A cold import of the same people into a list that skips them: a job that added nobody, and its page says so.
        const answer = await api('POST', '/api/contacts.import', {
          workspace_id: WS, email_check: 'verified', verified_name: `skipped-${prefix}.csv`, subscribe_to_lists: ['qadeposits'], existing_contacts: 'skip',
          contacts: [...addresses.map((email) => ({ email })), { email: `not-an-address-${prefix}-1` }, { email: `not-an-address-${prefix}-2` }]
        })
        const skippedId = answer.verified?.job_id || answer.job_id
        const skippedJob = await settle(skippedId)
        check(`[${width}] the cold import that skips everybody known finishes having added nobody`, skippedJob.state === 'finished' && (skippedJob.counts.inserted ?? 0) === 0 && (skippedJob.counts.already_in_crm ?? 0) === N, JSON.stringify(skippedJob.counts))
        await open(page, `${BASE}/console/workspace/${WS}/contacts/import/jobs/${skippedId}`, '[data-testid=job-page]')
        await page.waitForSelector('[data-testid=notice-nobody-added]', { timeout: 20000 })
        const nobody = await page.getByTestId('notice-nobody-added').innerText()
        check(`[${width}] the page of that import says why, from its own counts, biggest reason first, and what to do`, nobody.includes('Nobody was added.') && nobody.includes(`${N} people were already in the CRM and were skipped, 2 addresses were rejected.`) && nobody.includes('To check them and add them to the list, import the file again and choose Update them.'), nobody.replace(/\s+/g, ' '))
        await shot(page, '81-nobody-was-added', width, { settle: 500 })
        const noListAnswer = await api('POST', '/api/contacts.import', { workspace_id: WS, email_check: 'verified', verified_name: `skipped-nolist-${prefix}.csv`, existing_contacts: 'skip', contacts: addresses.map((email) => ({ email })) })
        const noListId = noListAnswer.verified?.job_id || noListAnswer.job_id
        await settle(noListId)
        await open(page, `${BASE}/console/workspace/${WS}/contacts/import/jobs/${noListId}`, '[data-testid=job-page]')
        await page.waitForSelector('[data-testid=notice-nobody-added]', { timeout: 20000 })
        const noList = await page.getByTestId('notice-nobody-added').innerText()
        check(`[${width}] an import into no list says it without the words about the list`, noList.includes('To check them, import the file again and choose Update them.') && !noList.includes('to the list'), noList.replace(/\s+/g, ' '))

        // 3. The same file as a cold import into the list, with Skip them as it is: the page says so where the choice is made.
        await open(page, areaUrl('/new'), '[data-testid=new-import-page]')
        await page.setInputFiles('input[type=file]', upload(`deposits-${prefix}-again.csv`))
        await page.waitForSelector('[data-testid=this-import]', { timeout: 30000 })
        await chooseListQa(page, 'Deposits 5000-5050')
        await page.waitForSelector('[data-testid=existing-skipped]', { timeout: 20000 })
        const skippedText = await page.getByTestId('existing-skipped').innerText()
        check(`[${width}] the cold import into a list says where the choice is made that they are skipped and will not get into the list`, skippedText.includes(`${N} of ${N} people are already in the CRM.`) && skippedText.includes("They are skipped and won't get into Deposits 5000-5050. Choose Update them to check them and add them to the list."), skippedText.replace(/\s+/g, ' '))
        check(`[${width}] and Start says nobody is left to import`, (await page.getByTestId('start-import').isDisabled()) && (await page.getByTestId('start-hint').innerText()).includes('Nobody is left to import.'), (await page.getByTestId('start-hint').innerText()).replace(/\s+/g, ' ').slice(0, 160))
        await shot(page, '82-skipped-notice', width, { settle: 400 })

        // 4. "Update them" there: the choice switches, the server counts again, the import starts, and the list holds the people.
        await page.getByTestId('existing-skipped-update').click()
        await page.waitForFunction(() => !document.querySelector('[data-testid=start-import]')?.disabled, null, { timeout: 30000 })
        check(`[${width}] Update them switches the choice right there`, await page.getByTestId('existing-update').locator('input[type=radio]').isChecked() && (await page.getByTestId('existing-skipped').count()) === 0)
        const before = await inList()
        await page.getByTestId('start-import').click()
        const confirm = page.locator('.ant-modal-confirm')
        if (await confirm.waitFor({ timeout: 4000 }).then(() => true, () => false)) await confirm.getByRole('button', { name: 'Start import' }).click()
        await page.waitForURL(/\/contacts\/import\/jobs\//, { timeout: 60000 })
        const updateJob = await settle(page.url().split('/jobs/')[1])
        const after = await inList()
        check(`[${width}] after Update them the list holds the ${N} people (made-up yahoo.com addresses, added without a checker)`, updateJob.state === 'finished' && after - before === N, `${before} -> ${after}; ${JSON.stringify(updateJob.counts)}`)
        await shot(page, '83-after-update-them', width, { settle: 500 })
        await context.close()
      }
    }

    // ===========================================================================================
    // An import never loosens what protects a player (the server's rule, PR 75): a contact stored with Self-excluded true,
    // Marketing allowed false and Account disabled true is imported again with "Update them", through the page, from a file
    // that says false / true / false (the CRM's own column names), from a file without the three columns with the box ticked,
    // and as an import without checks. The page does not leave these people out (the file does not say they must not be
    // emailed), so the server's rule is what holds. The contact is read back: all three values unchanged; a contact with
    // empty values gets them filled. Made-up yahoo.com addresses, added without a checker.
    // ===========================================================================================
    if (!ONLY || ONLY === 'archive') {
      const WANT = ['true', 'false', 'true']
      const FILLED = ['false', 'true', 'false']
      const three = (c) => [c?.custom_string_3, c?.custom_string_4, c?.custom_string_5]
      const get = async (email) => (await raw('GET', `/api/contacts.getByEmail?workspace_id=${WS}&email=${encodeURIComponent(email)}`)).json.contact
      const put = (email, extra) => api('POST', '/api/contacts.upsert', { workspace_id: WS, contact: { email, first_name: 'Prot', ...extra } })
      const jobDone = async (id) => {
        let found
        for (let i = 0; i < 144; i++) {
          found = (await api('GET', `/api/emailValidation.job?workspace_id=${WS}&job_id=${id}`)).job
          if (['finished', 'failed', 'cancelled'].includes(found.state)) break
          await sleep(5000)
        }
        return found
      }
      const strictOne = (email) => put(email, { custom_string_3: 'true', custom_string_4: 'false', custom_string_5: 'true' })
      const stamp2 = Date.now().toString(36)
      const addr2 = (n) => `qa+prot${stamp2}${n}@yahoo.com`
      const { context, page } = await newPage(browser, 1440)
      const answers = []
      page.on('response', async (res) => {
        if (!res.url().includes('/api/contacts.import') || res.request().method() !== 'POST') return
        if (String(res.request().postData() || '').includes('"dry_run":true')) return
        try {
          answers.push(await res.json())
        } catch {
          /* no answer */
        }
      })
      const upload = async (lines, name) => {
        await open(page, areaUrl('/new'), '[data-testid=new-import-page]')
        await page.setInputFiles('input[type=file]', csv(lines, name))
        await page.waitForSelector('[data-testid=this-import]', { timeout: 30000 })
      }
      const coldUpdate = async () => {
        await page.getByTestId('existing-update').locator('input[type=radio]').click()
        await page.waitForFunction(() => !document.querySelector('[data-testid=start-import]')?.disabled, null, { timeout: 30000 })
        await page.getByTestId('start-import').click()
        const dialog = page.locator('.ant-modal-confirm')
        if (await dialog.waitFor({ timeout: 4000 }).then(() => true, () => false)) await dialog.getByRole('button', { name: 'Start import' }).click()
        await page.waitForURL(/\/contacts\/import\/jobs\//, { timeout: 60000 })
        return jobDone(page.url().split('/jobs/')[1])
      }

      // 1. A file with the CRM's own column names, false / true / false: the page leaves nobody out, the server keeps the stricter values.
      {
        const strict = addr2('a1')
        const empty = addr2('a2')
        await strictOne(strict)
        await put(empty, {})
        check('a contact is stored with Self-excluded true, Marketing allowed false and Account disabled true', three(await get(strict)).join() === WANT.join(), three(await get(strict)).join())
        await upload(['Email,First Name,Self-excluded,Marketing allowed,Account disabled', `${strict},Ava,false,true,false`, `${empty},Noah,false,true,false`], 'protected-columns.csv')
        check('the page leaves nobody out for a file that says false / true / false', (await page.getByTestId('left-out').count()) === 0)
        const job = await coldUpdate()
        check('the cold import with "Update them" finishes', job?.state === 'finished' && job.counts.inserted === 2, JSON.stringify(job?.counts))
        const kept = await get(strict)
        check('the contact with the stricter values keeps all three unchanged (true / false / true)', three(kept).join() === WANT.join() && kept.first_name === 'Ava', JSON.stringify(three(kept)))
        check('the job says one person kept a stricter protection', job?.kept_stricter === 1, String(job?.kept_stricter))
        check('the contact with empty values gets them filled (false / true / false)', three(await get(empty)).join() === FILLED.join(), three(await get(empty)).join())
        await shot(page, '90-import-never-loosens', 1440, { settle: 500 })
      }

      // 2. A file without the three columns, the box ticked: it sets false / true / false for everybody, and the stricter values stay.
      {
        const strict = addr2('b1')
        const empty = addr2('b2')
        await strictOne(strict)
        await put(empty, {})
        await upload(['Email,First Name', `${strict},Ava`, `${empty},Noah`], 'protected-box.csv')
        const box = page.getByTestId('fixed-values')
        check('the box is offered, ticked, for a file without the three columns', (await box.count()) === 1 && (await box.getByRole('checkbox').isChecked()))
        const job = await coldUpdate()
        check('the cold import with the box and "Update them" finishes', job?.state === 'finished' && job.counts.inserted === 2, JSON.stringify(job?.counts))
        check('the contact with the stricter values keeps all three unchanged (the box set false / true / false)', three(await get(strict)).join() === WANT.join(), three(await get(strict)).join())
        check('the job says one person kept a stricter protection', job?.kept_stricter === 1, String(job?.kept_stricter))
        check('the contact with empty values gets the three values of the box', three(await get(empty)).join() === FILLED.join(), three(await get(empty)).join())
      }

      // 3. The same file as an import without checks: the call's answer says who kept a stricter value.
      {
        const strict = addr2('c1')
        const empty = addr2('c2')
        await strictOne(strict)
        await put(empty, {})
        answers.length = 0
        await upload(['Email,First Name,Self-excluded,Marketing allowed,Account disabled', `${strict},Ava,false,true,false`, `${empty},Noah,false,true,false`], 'protected-warm.csv')
        await page.getByTestId('mode-warm').click()
        await page.waitForFunction(() => !document.querySelector('[data-testid=start-import]')?.disabled)
        await page.getByTestId('start-import').click()
        const dialog = page.locator('.ant-modal-confirm')
        await dialog.waitFor({ timeout: 20000 })
        await dialog.getByRole('button', { name: 'Start import' }).click()
        await uncheckedDone(page)
        check('the import without checks keeps all three values of the contact unchanged (true / false / true)', three(await get(strict)).join() === WANT.join(), three(await get(strict)).join())
        check('the import without checks fills the contact with empty values (false / true / false)', three(await get(empty)).join() === FILLED.join(), three(await get(empty)).join())
        check('the answer of the import says one person kept a stricter protection', answers.reduce((sum, a) => sum + (a.kept_stricter ?? 0), 0) === 1, JSON.stringify(answers.map((a) => a.kept_stricter)))
      }
      await context.close()
    }

    // ===========================================================================================
    // An import without checks, on the page itself: it runs, pauses, goes on after a reload from the row it got to, is
    // cancelled and resumed, and lists the rows the real server refused. Nobody may be sent twice: what was sent is kept
    // here, and what the server holds is read back through its API. The requests go to the real server, only later.
    // ===========================================================================================
    if (!ONLY || ONLY === 'unchecked') {
      for (const width of [1440, 1728, 390, 360]) {
        const deep = width === 1440
        const list = `qarun${width}`
        const listName = `QA run ${width}`
        await ensureList(list, listName)
        const prefix = `run${width}n`
        const people = addr(prefix, 250)
        // Four rows the server refuses, two in the first batch and two in the last: no address, and a consent that is neither yes nor no.
        const bad1 = `not-an-address-${width}`
        const bad2 = `not-an-address-either-${width}`
        const refused = { 29: [bad1, ''], 49: [people[49], 'maybe'], 219: [bad2, ''], 239: [people[239], 'maybe'] }
        const lines = people.map((email, i) => (refused[i] ? `${refused[i][0]},Run${i + 1},${refused[i][1]}` : `${email},Run${i + 1},`))
        const good = people.filter((_, i) => !refused[i])
        const file = (name) => csv(['email,first_name,tracking_opens_consent', ...lines], name)
        const { context, page } = await newPage(browser, width)
        const sent = []
        const answers = []
        // Nothing is answered in the place of the server: a request is only held back for a moment, so that the page can be seen while it waits.
        let delay = 1500
        await page.route('**/api/contacts.import', async (route) => {
          const body = JSON.parse(route.request().postData() || '{}')
          if (body.email_check || body.dry_run) return route.continue()
          sent.push(body.contacts.map((c) => c.email))
          await sleep(delay)
          return route.continue().catch(() => {})
        })
        page.on('response', async (res) => {
          if (!res.url().includes('/api/contacts.import') || String(res.request().postData() || '').includes('"email_check"')) return
          answers.push(await res.json().catch(() => ({})))
        })
        const asked = []
        page.on('dialog', (dialog) => {
          asked.push(dialog.type())
          void dialog.accept()
        })
        const start = async (name) => {
          await open(page, areaUrl('/new'), '[data-testid=new-import-page]')
          await page.setInputFiles('input[type=file]', file(name))
          await page.waitForSelector('[data-testid=file-chosen]')
          await chooseListQa(page, listName)
          await page.getByTestId('mode-warm').click()
          await page.waitForFunction(() => !document.querySelector('[data-testid=start-import]')?.disabled)
          await page.getByTestId('start-import').click()
          const dialog = page.locator('.ant-modal-confirm', { hasText: 'Start this import?' })
          await dialog.waitFor({ timeout: 20000 })
          await dialog.getByRole('button', { name: 'Start import' }).click()
        }
        const until = async (what, ms = 30000) => {
          for (let i = 0; i < ms / 100 && !(await what()); i++) await sleep(100)
          return what()
        }
        const savedRow = (name) =>
          page.evaluate((key) => JSON.parse(localStorage.getItem(key) ?? '{}').currentRow ?? 0, `csv_upload_progress_${WS}_${name}`)
        const text = (id) => page.getByTestId(id).innerText()
        /** The people of this width the server holds in the list, each with how often the list has them. */
        const stored = async (wanted) => {
          const found = []
          let cursor = ''
          for (let i = 0; i < 20; i++) {
            const answer = await api('GET', `/api/contacts.list?workspace_id=${WS}&list_id=${list}&limit=100${cursor ? `&cursor=${encodeURIComponent(cursor)}` : ''}`)
            found.push(...(answer.contacts || []).map((c) => c.email).filter((email) => email.includes(wanted)))
            cursor = answer.next_cursor || ''
            if (!cursor) break
          }
          return found
        }

        // 1. Pause and Resume. The page is the run: it is at its top, and says what it does.
        const name = `players-${width}.csv`
        await start(name)
        await page.waitForSelector('[data-testid=unchecked-import]', { timeout: 20000 })
        check(`[${width}] Start turns the page into the running import, seen from its top`, (await text('run-title')) === name && (await page.evaluate(() => window.scrollY)) === 0, String(await page.evaluate(() => window.scrollY)))
        await page.getByTestId('pause-import').click()
        await until(async () => (await savedRow(name)) === 100)
        await sleep(2500)
        check(`[${width}] paused: the batch on its way is counted and no other is sent`, sent.length === 1 && (await text('run-state')) === 'Paused' && (await text('progress-heading')) === '100 of 250 done', `${sent.length} sent`)
        await shot(page, '91-unchecked-paused', width, { settle: 300 })
        await page.getByTestId('resume-import').click()
        await until(() => sent.length === 2)
        const running = await text('unchecked-import')
        check(
          `[${width}] running: the words of the drawing, with the numbers of the server's answer`,
          ['Running', 'Without checks · into ' + listName, 'Keep this browser tab open', 'to go on from row 101.', '100 of 250 done', '40%', 'What happens to each person', '250 rows', '98 so far', 'Not added so far: 2, listed below', 'Not added so far: 2 rows', 'Line 31', bad1, 'Line 51', people[49]].every((part) => running.includes(part)),
          running.replace(/\s+/g, ' ').slice(0, 700)
        )
        await shot(page, '90-unchecked-running', width, { settle: 200 })

        // 2. A reload in the middle: the browser asks first. Then the same file goes on from the last row.
        await page.getByTestId('pause-import').click()
        await until(async () => (await savedRow(name)) === 200)
        await page.reload({ waitUntil: 'domcontentloaded' })
        check(`[${width}] the browser asks before the tab is reloaded`, asked.includes('beforeunload'), asked.join())
        const left = await page.evaluate((key) => localStorage.getItem(key), `csv_upload_progress_${WS}_${name}`)
        check(`[${width}] what stays in the browser holds no address`, left !== null && !left.includes('@') && !left.includes('not-an'), left ?? 'nothing')
        await start(name)
        const question = page.locator('.ant-modal-confirm', { hasText: 'Resume Previous Upload' })
        await question.waitFor({ timeout: 20000 })
        await page.keyboard.press('Escape')
        await sleep(600)
        check(`[${width}] nothing is sent while the question is open, and the Escape key does not answer it`, sent.length === 2 && (await question.isVisible()))
        await question.getByRole('button', { name: 'Resume' }).click()
        await uncheckedDone(page)
        check(`[${width}] it went on from row 201: three batches in all, nobody sent twice`, sent.map((b) => b.length).join() === '100,100,50' && new Set(sent.flat()).size === 250 && sent[2][0] === people[200], sent.map((b) => `${b.length} from ${b[0]}`).join(' | '))
        const kinds = answers.flatMap((a) => (a.operations ?? []).map((o) => o.action))
        check(`[${width}] the server created each person once and updated nobody`, kinds.filter((k) => k === 'create').length === good.length && !kinds.includes('update'), `${kinds.filter((k) => k === 'create').length} created, ${kinds.filter((k) => k === 'update').length} updated`)
        const there = await stored(prefix)
        check(`[${width}] read back: the list holds the ${good.length} people of the file, each once`, there.length === good.length && new Set(there).size === good.length && good.every((email) => there.includes(email)), `${there.length} in the list`)
        const done = await text('unchecked-import')
        check(`[${width}] finished: all of it is counted, the rows before the reload too, and the page says which of them it lists`, ['Finished', '250 of 250 done', '100%', `${good.length} added or updated`, 'Not added: 4, listed below', 'This upload was resumed', 'Line 221', bad2, 'Line 241'].every((part) => done.includes(part)) && !done.includes('Keep this browser tab open'), done.replace(/\s+/g, ' ').slice(0, 900))
        check(`[${width}] the progress is cleared`, (await savedRow(name)) === 0)
        await shot(page, '92-unchecked-finished-after-reload', width)

        // 3. Cancel, then Resume in the same tab: nobody twice, and every refused row is in the download. The people are in the CRM
        // by now, so they are updated.
        sent.length = 0
        answers.length = 0
        const second = `cancelled-${width}.csv`
        await start(second)
        await until(() => sent.length === 2)
        await page.getByTestId('cancel-import').click()
        check(`[${width}] cancelled at once; Resume waits for the batch on its way`, (await text('run-state')) === 'Cancelled' && (await page.getByTestId('resume-import').isDisabled()))
        await until(async () => (await savedRow(second)) === 200)
        await sleep(2000)
        check(`[${width}] after Cancel no other batch is sent`, sent.length === 2 && (await text('run-ended')).includes('Choose Resume to go on from row 201.'), `${sent.length} sent`)
        await shot(page, '93-unchecked-cancelled', width, { settle: 200 })
        delay = 100
        await page.getByTestId('resume-import').click()
        await uncheckedDone(page)
        check(`[${width}] resumed to the end, nobody sent twice`, sent.map((b) => b.length).join() === '100,100,50' && new Set(sent.flat()).size === 250)
        const [download] = await Promise.all([page.waitForEvent('download'), page.getByTestId('download-not-added').click()])
        const failedFile = fs.readFileSync(await download.path(), 'utf8')
        const cells = failedFile.trim().split(/\r?\n/)
        check(`[${width}] the download has the four refused rows with line, address and reason`, cells.length === 5 && cells[0] === 'row,email,reason,suggestion,reason_code' && cells[1].startsWith(`31,${bad1},`) && cells[2].startsWith(`51,${people[49]},`) && cells[3].startsWith(`221,${bad2},`) && cells[4].startsWith(`241,${people[239]},`) && cells.slice(1).every((line) => line.split(',')[2].length > 5), cells.join(' / '))
        check(`[${width}] the rows that are not shown are said to be in the download`, (await text('not-added-more')) === 'and 1 more in the download')
        await shot(page, '94-unchecked-finished', width)

        // 4. Leaving by a link: asked while it runs, not once it is over.
        if (deep || width === 390) {
          await page.getByTestId('back-to-imports').click()
          await page.waitForSelector('[data-testid=imports-tab]', { timeout: 20000 })
          check(`[${width}] a finished import is left without a question`, true)
          delay = 1500
          sent.length = 0
          await start(`left-${width}.csv`)
          await until(() => sent.length === 1)
          await page.getByTestId('back-to-imports').click()
          const leave = page.locator('.ant-modal', { hasText: 'Leave and stop this import?' })
          await leave.waitFor({ timeout: 20000 })
          await shot(page, '95-unchecked-leave-question', width, { settle: 400 })
          await leave.getByRole('button', { name: 'Stay on this page' }).click()
          await leave.waitFor({ state: 'hidden' })
          check(`[${width}] Stay keeps the import running`, (await text('run-state')) === 'Running')
          await page.getByTestId('back-to-imports').click()
          await leave.waitFor({ timeout: 20000 })
          const before = sent.length
          await leave.getByRole('button', { name: 'Leave and stop it' }).click()
          await page.waitForSelector('[data-testid=imports-tab]', { timeout: 20000 })
          await sleep(4000)
          check(`[${width}] Leave goes there and stops the import`, before < 3 && sent.length === before, `${before} before, ${sent.length} after`)
        }
        await context.close()
      }
    }

    // The server goes away in the middle of an import without checks: killed for real, and held down for longer than the
    // one more try. The import stops before the batch that did not arrive, and goes on with it once the server is back.
    if (!ONLY || ONLY === 'unchecked') {
      for (const width of [1440, 390]) {
        const list = `qagone${width}`
        const listName = `QA gone ${width}`
        await ensureList(list, listName)
        const people = addr(`gone${width}n`, 250)
        const { context, page } = await newPage(browser, width)
        const sent = []
        const kinds = []
        await page.route('**/api/contacts.import', async (route) => {
          const body = JSON.parse(route.request().postData() || '{}')
          if (body.email_check || body.dry_run) return route.continue()
          sent.push(body.contacts.map((c) => c.email))
          await sleep(1500)
          return route.continue().catch(() => {})
        })
        page.on('response', async (res) => {
          if (!res.url().includes('/api/contacts.import') || String(res.request().postData() || '').includes('"email_check"')) return
          kinds.push(...((await res.json().catch(() => ({}))).operations ?? []).map((o) => o.action))
        })
        const until = async (what, ms = 30000) => {
          for (let i = 0; i < ms / 100 && !(await what()); i++) await sleep(100)
          return what()
        }
        const text = (id) => page.getByTestId(id).innerText()
        const name = `gone-${width}.csv`
        await open(page, areaUrl('/new'), '[data-testid=new-import-page]')
        await page.setInputFiles('input[type=file]', csv(['email,first_name', ...people.map((email, i) => `${email},Gone${i + 1}`)], name))
        await page.waitForSelector('[data-testid=file-chosen]')
        await chooseListQa(page, listName)
        await page.getByTestId('mode-warm').click()
        await page.waitForFunction(() => !document.querySelector('[data-testid=start-import]')?.disabled)
        await page.getByTestId('start-import').click()
        const dialog = page.locator('.ant-modal-confirm', { hasText: 'Start this import?' })
        await dialog.waitFor({ timeout: 20000 })
        await dialog.getByRole('button', { name: 'Start import' }).click()
        await page.waitForSelector('[data-testid=unchecked-import]', { timeout: 20000 })
        const early = await text('keep-open')
        check(`[${width}] before the first answer no row to go on from is named`, early.includes('it stops; the same file can be started again.') && !/\brow\b/.test(early), early.replace(/\s+/g, ' '))
        await until(() => sent.length === 2)
        let down = false
        try {
          down = await stopServer()
          await until(async () => (await text('run-state')) === 'Stopped')
          await sleep(5000)
          const said = await text('run-ended')
          const saved = await page.evaluate((key) => JSON.parse(localStorage.getItem(key) ?? '{}'), `csv_upload_progress_${WS}_${name}`)
          check(
            `[${width}] the server is gone: the import stops before the batch that did not arrive, and says why`,
            down && said.includes("The server can't be reached. Choose Resume to go on from row 101.") && (await text('progress-heading')) === '100 of 250 done' && (await page.getByTestId('not-added').count()) === 0,
            said.replace(/\s+/g, ' ')
          )
          check(`[${width}] that batch was tried once more and no other was sent; the progress stays at the row before it`, sent.map((b) => b[0]).join() === [people[0], people[100], people[100]].join() && saved.currentRow === 100 && saved.successCount === 100 && saved.failureCount === 0, `${sent.length} sent, row ${saved.currentRow}`)
          await shot(page, '96-unchecked-server-gone', width, { settle: 200 })
        } finally {
          check(`[${width}] the server is back`, await startServer())
        }
        await page.getByTestId('resume-import').click()
        await uncheckedDone(page)
        check(`[${width}] Resume sent that batch and the rest`, sent.slice(3).map((b) => `${b[0]} ${b.length}`).join() === `${people[100]} 100,${people[200]} 50`, sent.slice(3).map((b) => `${b[0]} ${b.length}`).join())
        check(`[${width}] the server created the 250 people once and updated nobody`, kinds.length === 250 && kinds.every((k) => k === 'create'), `${kinds.length} answered`)
        const there = []
        let cursor = ''
        for (let i = 0; i < 20; i++) {
          const answer = await api('GET', `/api/contacts.list?workspace_id=${WS}&list_id=${list}&limit=100${cursor ? `&cursor=${encodeURIComponent(cursor)}` : ''}`)
          there.push(...(answer.contacts || []).map((c) => c.email))
          cursor = answer.next_cursor || ''
          if (!cursor) break
        }
        check(`[${width}] read back: nobody is missing and nobody is there twice`, there.length === 250 && new Set(there).size === 250 && people.every((email) => there.includes(email)), `${there.length} in the list`)
        check(`[${width}] the page counts all of them`, (await text('step-add')).includes('250 added or updated') && (await page.getByTestId('not-added').count()) === 0)
        await context.close()
      }
    }

    check('no API route the console calls is missing on the server', api404.length === 0, api404.join(' '))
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
