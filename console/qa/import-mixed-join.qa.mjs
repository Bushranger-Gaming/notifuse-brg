// QA of people without a mailbox check who join mixed in with the checked ones, against a REAL Notifuse server and its worker:
// Yahoo's people are ready and wait while the others still need their check, the page says so, a cancel drops them, and a file
// nobody can check joins at once.
//   QA_BASE=http://host:port QA_MAIL=http://host:8025 QA_OUT=/tmp/qa-out QA_EMIT=1 node qa/import-mixed-join.qa.mjs
//   (in a throwaway container: crmb.sh test <worktree> "export QA_SCRIPT=import-mixed-join.qa.mjs; $(cat qa-run.sh)" pgmail)
// No mailbox checker is connected (its address cannot resolve), so nobody at Gmail is ever decided here: half of them are
// written as checked into the workspace's own database, as the worker writes it. Made-up addresses; nothing is sent.
import { chromium } from '@playwright/test'
import { execSync } from 'node:child_process'
import fs from 'node:fs'
import path from 'node:path'

const BASE = (process.env.QA_BASE || '').replace(/\/$/, '')
const MAIL = (process.env.QA_MAIL || '').replace(/\/$/, '')
const OUT = process.env.QA_OUT || 'qa-out'
const WS = 'qamix'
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

async function main() {
  token = await signIn()
  await api('POST', '/api/workspaces.create', { id: WS, name: 'QA mix', settings: { timezone: 'Australia/Brisbane', default_language: 'en', languages: ['en'] } })
  await api('POST', '/api/lists.create', { workspace_id: WS, id: 'qacold', name: 'QA cold', is_double_optin: false, is_public: false })
  await api('POST', '/api/workspaces.createIntegration', {
    workspace_id: WS, name: 'Email validation', type: 'email_validation',
    email_validation_settings: { endpoint_url: 'https://validator.invalid', access_client_id: 'qa-client-id.access', access_client_secret: 'qa-placeholder-secret', enabled: true, daily_cap: 2000, unknown_retry_minutes: 30 }
  })
  const upload = async (name, emails) =>
    (await api('POST', '/api/contacts.import', { workspace_id: WS, contacts: emails.map((email) => ({ email })), subscribe_to_lists: ['qacold'], email_check: 'verified', verified_name: name })).verified.job_id
  const read = async (id) => (await api('GET', `/api/emailValidation.job?workspace_id=${WS}&job_id=${id}`)).job
  const until = async (id, done, seconds = 420) => {
    let job = await read(id)
    for (let i = 0; i < seconds / 2 && !done(job); i++) {
      await sleep(2000)
      job = await read(id)
    }
    return job
  }
  const yahooIn = () => Number(sql(`SELECT COUNT(DISTINCT email) FROM contact_lists WHERE list_id = 'qacold' AND email LIKE '%@yahoo.com'`))
  const gmail = Array.from({ length: 20 }, (_, i) => `qa.mix${i}@gmail.com`)
  const yahoo = Array.from({ length: 8 }, (_, i) => `qa.mix${i}@yahoo.com`)

  // A provider switched off counts as off five minutes after the server started: until then its people wait like any other.
  const id = await upload('Mixed file', gmail.flatMap((email, i) => (i < 8 ? [email, yahoo[i]] : [email])))
  let job = await until(id, (j) => (j.ready_unchecked ?? 0) === 8)
  console.log('nobody checked yet:', JSON.stringify({ counts: job.counts, ready: job.ready_unchecked }))
  check('Yahoo is ready and none of them is on the list', job.ready_unchecked === 8 && yahooIn() === 0)
  sql(`WITH done AS (UPDATE email_validation_rows SET state = 'approved', result = 'safe', stage = 'probe', checked_at = now()
         WHERE job_id = '${id}' AND id IN (SELECT id FROM email_validation_rows WHERE job_id = '${id}' AND state = 'waiting' ORDER BY row_number LIMIT 10) RETURNING 1)
       UPDATE email_validation_jobs SET n_waiting = n_waiting - 10, n_approved = n_approved + 10, n_passed_safe = n_passed_safe + 10,
         pending_groups = jsonb_set(pending_groups, '{gmail}', '10') WHERE id = '${id}' AND (SELECT COUNT(*) FROM done) = 10;`)
  job = await until(id, (j) => j.counts.inserted >= 14, 60)
  await sleep(8000)
  job = await read(id)
  console.log('half checked:', JSON.stringify({ counts: job.counts, ready: job.ready_unchecked }))
  check('half of the others are checked: half of Yahoo joined', yahooIn() === 4 && job.ready_unchecked === 4 && job.counts.inserted === 14, `${yahooIn()} of 8`)

  const browser = await chromium.launch()
  for (const width of [1440, 1728, 390]) {
    const context = await browser.newContext({ viewport: { width, height: 900 }, locale: 'en-US' })
    await context.addInitScript((value) => localStorage.setItem('auth_token', value), token)
    const page = await context.newPage()
    await page.goto(`${BASE}/console/workspace/${WS}/contacts/import/jobs/${id}`)
    const note = page.getByTestId('ready-unchecked-note')
    await note.waitFor({ timeout: 20000 })
    const words = await note.textContent()
    check(`[${width}] the page says who is ready`, /Ready, joins with the others: 4 people without a check\./.test(words), words)
    check(`[${width}] and who was added without a check`, /Not checked: 4 people were added without a check\./.test(await page.getByTestId('not-checked-note').textContent()))
    check(`[${width}] no sideways scroll`, (await page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth)) <= 0)
    if (width === 1440) {
      await page.getByTestId('cancel-import').click()
      check('the cancel question says they are not added', /ready to join \(4\) are not added/.test(await page.getByTestId('cancel-confirm').textContent()))
    }
    await page.waitForTimeout(600)
    const file = `mix-${width}.png`
    await page.screenshot({ path: path.join(OUT, file), fullPage: true })
    if (process.env.QA_EMIT === '1') console.log(`@@FILE ${file} ${fs.readFileSync(path.join(OUT, file)).toString('base64')}@@`)
    await context.close()
  }
  await browser.close()
  await api('POST', '/api/emailValidation.cancelJob', { workspace_id: WS, job_id: id })
  await sleep(10000)
  job = await read(id)
  console.log('cancelled:', JSON.stringify({ state: job.state, counts: job.counts, ready: job.ready_unchecked }))
  check('after the cancel nobody else joined', yahooIn() === 4 && job.counts.approved === 0 && job.counts.not_checked === 4 && job.counts.cancelled === 14)

  const only = await upload('Yahoo only', Array.from({ length: 5 }, (_, i) => `qa.only${i}@yahoo.com`))
  job = await until(only, (j) => j.state === 'finished', 60)
  check('a file nobody can check joins at once', job.state === 'finished' && yahooIn() === 9)
  console.log(`${passed} passed, ${failed} failed`)
  process.exitCode = failed ? 1 : 0
}
main().catch((error) => {
  console.log(error)
  process.exitCode = 2
})
