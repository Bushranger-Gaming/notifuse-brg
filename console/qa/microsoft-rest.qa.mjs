// QA of the Microsoft checks that stopped themselves, against a REAL Notifuse server and its worker: the page of an import
// and the validation status say when they go on, and the worker starts them when the rest is over, with nobody doing anything.
//   QA_BASE=http://host:port QA_MAIL=http://host:8025 QA_OUT=/tmp/qa-out QA_EMIT=1 node qa/microsoft-rest.qa.mjs
//   (in a throwaway container: crmb.sh test <worktree> "export QA_SCRIPT=microsoft-rest.qa.mjs; $(cat qa-run.sh)" pgmail)
// The stop itself is written into the workspace's own database, as the worker writes it: no mailbox checker is connected (its
// address cannot resolve). Made-up addresses only; nothing is sent to them.
import { chromium } from '@playwright/test'
import { execSync } from 'node:child_process'
import fs from 'node:fs'
import path from 'node:path'

const BASE = (process.env.QA_BASE || '').replace(/\/$/, '')
const MAIL = (process.env.QA_MAIL || '').replace(/\/$/, '')
const OUT = process.env.QA_OUT || 'qa-out'
const WS = 'qarest'
const ROOT = 'qa+root@example.test'
if (!BASE || !MAIL) throw new Error('QA_BASE and QA_MAIL are required')
fs.mkdirSync(OUT, { recursive: true })

let failed = 0
let passed = 0
function check(name, ok, detail = '') {
  if (ok) passed++
  else failed++
  console.log(`${ok ? 'PASS' : 'FAIL'} ${name}${detail ? ` -- ${detail}` : ''}`)
}
const sleep = (ms) => new Promise((resolve) => setTimeout(resolve, ms))

async function call(method, url, body, token) {
  const response = await fetch(url, {
    method,
    headers: { 'Content-Type': 'application/json', ...(token ? { Authorization: `Bearer ${token}` } : {}) },
    body: body === undefined ? undefined : JSON.stringify(body)
  })
  const text = await response.text()
  let json = {}
  try {
    json = JSON.parse(text)
  } catch {
    json = { raw: text.slice(0, 200) }
  }
  return { status: response.status, json }
}
let token = ''
async function api(method, pathname, body, as = token) {
  const { status, json } = await call(method, BASE + pathname, body, as)
  if (status >= 400) throw new Error(`${method} ${pathname}: HTTP ${status} ${JSON.stringify(json).slice(0, 300)}`)
  return json
}
async function signIn() {
  const mails = async () => (await call('GET', `${MAIL}/api/v1/messages`)).json.messages || []
  const seen = new Set((await mails()).map((m) => m.ID))
  let code = (await api('POST', '/api/user.signin', { email: ROOT }, '')).code
  for (let i = 0; i < 60 && !code; i++) {
    await sleep(500)
    const fresh = (await mails()).filter((m) => !seen.has(m.ID))
    if (fresh.length > 0) {
      const message = (await call('GET', `${MAIL}/api/v1/message/${fresh[0].ID}`)).json
      code = /\b(\d{6})\b/.exec(`${message.Text || ''} ${message.Subject || ''}`)?.[1]
    }
  }
  return (await api('POST', '/api/user.verify', { email: ROOT, code }, '')).token
}

const sql = (text) =>
  execSync(`psql -X -q -t -A -v ON_ERROR_STOP=1 -d notifuse_ws_${WS}`, { input: text, encoding: 'utf8', env: process.env }).trim()
const when = (iso) => {
  const part = (options) => new Intl.DateTimeFormat('en-AU', { timeZone: 'Australia/Brisbane', ...options }).format(new Date(iso))
  return { day: part({ day: 'numeric' }), clock: part({ hour: '2-digit', minute: '2-digit', hour12: false }) }
}

async function main() {
  token = await signIn()
  await api('POST', '/api/workspaces.create', { id: WS, name: 'QA rest', settings: { timezone: 'Australia/Brisbane', default_language: 'en', languages: ['en'] } })
  await api('POST', '/api/lists.create', { workspace_id: WS, id: 'qacold', name: 'QA cold', is_double_optin: false, is_public: false })
  await api('POST', '/api/workspaces.createIntegration', {
    workspace_id: WS,
    name: 'Email validation',
    type: 'email_validation',
    email_validation_settings: {
      endpoint_url: 'https://validator.invalid', access_client_id: 'qa-client-id.access', access_client_secret: 'qa-placeholder-secret', enabled: true,
      daily_cap: 2000, unknown_retry_minutes: 30, groups: { microsoft: { method: 'browser' } }
    }
  })
  const staged = await api('POST', '/api/contacts.import', {
    workspace_id: WS, contacts: [1, 2, 3, 4].map((n) => ({ email: `qa.rest${n}@hotmail.com` })), subscribe_to_lists: ['qacold'],
    email_check: 'verified', verified_name: 'Microsoft rests'
  })
  const id = staged.verified.job_id
  const read = async () => api('GET', `/api/emailValidation.job?workspace_id=${WS}&job_id=${id}`)
  sql(`INSERT INTO email_validation_state (id) VALUES (1) ON CONFLICT DO NOTHING;
    UPDATE email_validation_state SET web_stopped = TRUE, web_stopped_at = now(), web_stopped_silent = 6, web_stopped_of = 30, web_stopped_window = 'a',
      web_a_silent = 6, web_a_of = 30, web_rest_until = now() + interval '12 hours', web_rest_hours = 12;`)
  await sleep(6000)
  const lane = (await read()).validator.microsoft_lane
  console.log('the lane:', JSON.stringify(lane))
  check('the API says when the checks go on', lane.stopped && lane.rest_hours === 12 && Math.abs(new Date(lane.resumes_at) - Date.now() - 12 * 3600e3) < 60000)
  const { day, clock } = when(lane.resumes_at)

  const browser = await chromium.launch()
  const shot = async (page, file) => {
    await page.waitForTimeout(600)
    await page.screenshot({ path: path.join(OUT, file), fullPage: true })
    if (process.env.QA_EMIT === '1') console.log(`@@FILE ${file} ${fs.readFileSync(path.join(OUT, file)).toString('base64')}@@`)
  }
  for (const width of [1440, 1728, 390]) {
    const context = await browser.newContext({ viewport: { width, height: 900 }, locale: 'en-US' })
    await context.addInitScript((value) => localStorage.setItem('auth_token', value), token)
    const page = await context.newPage()
    for (const [name, address, notice] of [['job', `contacts/import/jobs/${id}`, 'notice-microsoft-stopped'], ['status', 'contacts/import?tab=validation-status', 'status-microsoft-stopped']]) {
      await page.goto(`${BASE}/console/workspace/${WS}/${address}`)
      const box = page.getByTestId(notice)
      if (name === 'status' && !(await box.isVisible().catch(() => false))) await page.getByRole('tab', { name: /Validation status/ }).click({ timeout: 8000 }).catch(() => {})
      await box.waitFor({ timeout: 20000 })
      const words = (await box.textContent())?.replace(/\s+/g, ' ')
      check(`[${width}] ${name}: says when they go on`, new RegExp(`The checks go on by themselves on \\w+ ${day} \\w+, ${clock} \\(Australia/Brisbane\\)\\.`).test(words), words)
      check(`[${width}] ${name}: no sideways scroll`, (await page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth)) <= 0)
      await shot(page, `rest-${name}-${width}.png`)
    }
    await context.close()
  }

  // The rest is over: the worker starts the lane at its next pass.
  sql(`UPDATE email_validation_state SET web_rest_until = now() WHERE id = 1`)
  let after
  for (let i = 0; i < 60; i++) {
    after = (await read()).validator.microsoft_lane
    if (!after.stopped) break
    await sleep(2000)
  }
  console.log('after the rest:', JSON.stringify(after))
  check('the worker started the checks by itself', after.stopped === false && after.restarted_by === 'automatic')
  const context = await browser.newContext({ viewport: { width: 1440, height: 900 }, locale: 'en-US' })
  await context.addInitScript((value) => localStorage.setItem('auth_token', value), token)
  const page = await context.newPage()
  await page.goto(`${BASE}/console/workspace/${WS}/contacts/import/jobs/${id}`)
  const line = page.getByTestId('microsoft-restarted')
  await line.waitFor({ timeout: 20000 })
  check('the page says they went on by themselves', /The Microsoft checks went on by themselves on /.test(await line.textContent()), await line.textContent())
  await shot(page, 'rest-over-1440.png')
  await browser.close()
  console.log(`${passed} passed, ${failed} failed`)
  process.exitCode = failed ? 1 : 0
}
main().catch((error) => {
  console.log(error)
  process.exitCode = 2
})
