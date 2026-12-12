// QA of Contacts > Import and validation (PR 1) against a REAL Notifuse server, never a mock.
//
//   QA_BASE=http://host:18062 QA_MAIL=http://host:18063 QA_OUT=/tmp/qa-out node qa/import-validation.qa.mjs
//   (add QA_ONLY=flows to run only the flows and confirmation part)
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
      check(`[${width}] nothing was started before the confirmation was answered`, (await page.locator('.ant-drawer-open').count()) === 0 && staged.length === 0)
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
      check(`[${width}] no import was started by any of these presses`, staged.length === 0 && (await page.locator('.ant-drawer-open').count()) === 0)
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
      check(`[${width}] nothing was imported by going back`, imports.length === 0 && (await page.locator('.ant-drawer-open').count()) === 0, `${imports.length} requests`)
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
        await page.waitForSelector('text=Upload Complete', { timeout: 60000 })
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
        await page.waitForSelector('text=Upload Complete', { timeout: 60000 })
        check(
          `[${width}] Resume goes on at row 101 into the page's list (two batches, rows 101 to 250)`,
          sent.length === 2 && sent[0].contacts[0].email === 'qa+resume0101@example.test' && sent[0].subscribe_to_lists.join() === 'qaplayers',
          `${sent.length} batches, first ${sent[0]?.contacts?.[0]?.email} into ${sent[0]?.subscribe_to_lists}`
        )
        const firstRejected = answers[0]?.rejected?.[0]?.email
        const total = answers.reduce((sum, a) => sum + (a.rejected?.length ?? 0) + (a.operations?.length ?? 0), 0)
        check(`[${width}] the real server received rows 101 to 250 and none before`, answers.length === 2 && firstRejected === 'qa+resume0101@example.test' && total === 150, `${answers.length} answers, first row ${firstRejected}, ${total} rows answered`)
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
      await page.waitForSelector('.ant-drawer-open', { timeout: 20000 })
      await page.waitForSelector('text=Upload Complete', { timeout: 60000 })
      await shot(page, '50-warm-import-drawer-done', width)
      const drawerText = await page.locator('.ant-drawer-open').innerText()
      check(
        `[${width}] Warm / known runs today's import from the start page, with no second file step`,
        /imported/.test(drawerText) && (await page.locator('.ant-drawer-open input[type=file]').count()) === 0,
        drawerText.replace(/\s+/g, ' ').slice(0, 140)
      )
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
