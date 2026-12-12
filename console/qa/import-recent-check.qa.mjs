// QA of an upload whose people were checked less than 30 days ago, against a REAL Notifuse server and its worker:
// the checks are written through contacts.setEmailChecks, the upload goes through contacts.import, and the page of the
// import is read. Nobody in the file has to be asked, so no mailbox checker is needed (its address cannot resolve).
//   QA_BASE=http://host:port QA_MAIL=http://host:8025 QA_OUT=/tmp/qa-out QA_EMIT=1 node qa/import-recent-check.qa.mjs
//   (in a throwaway container: crmb.sh test <worktree> "export QA_SCRIPT=import-recent-check.qa.mjs; $(cat qa-run.sh)" pgmail)
// Made-up addresses only, at providers' domain names; nothing is sent to them.
import { chromium } from '@playwright/test'
import fs from 'node:fs'
import path from 'node:path'

const BASE = (process.env.QA_BASE || '').replace(/\/$/, '')
const MAIL = (process.env.QA_MAIL || '').replace(/\/$/, '')
const OUT = process.env.QA_OUT || 'qa-out'
const WS = 'qarecent'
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

const DAY = 24 * 3600 * 1000
const CHECKED = new Date(Date.now() - 5 * DAY).toISOString().replace(/\.\d+Z/, 'Z')
const PEOPLE = [
  ['qa.works1@gmail.com', { status: 'valid' }],
  ['qa.works2@gmail.com', { status: 'valid' }],
  ['qa.any@hotmail.com', { status: 'risky', reason: 'accepts_all' }],
  ['qa.full@gmail.com', { status: 'invalid', reason: 'full_mailbox' }]
]

async function main() {
  token = await signIn()
  await api('POST', '/api/workspaces.create', { id: WS, name: 'QA recent', settings: { timezone: 'Australia/Brisbane', default_language: 'en', languages: ['en'] } })
  await api('POST', '/api/lists.create', { workspace_id: WS, id: 'qacold', name: 'QA cold', is_double_optin: false, is_public: false })
  await api('POST', '/api/workspaces.createIntegration', {
    workspace_id: WS,
    name: 'Email validation',
    type: 'email_validation',
    email_validation_settings: { endpoint_url: 'https://validator.invalid', access_client_id: 'qa-client-id.access', access_client_secret: 'qa-placeholder-secret', enabled: true, pace_per_minute: 4, daily_cap: 2000, unknown_retry_minutes: 30 }
  })
  const key = (await api('POST', '/api/workspaces.createAPIKey', { workspace_id: WS, email_prefix: `checker${Date.now()}` })).token
  for (const [email] of PEOPLE) await api('POST', '/api/contacts.upsert', { workspace_id: WS, contact: { email, first_name: 'Ava' } })
  const wrote = await api('POST', '/api/contacts.setEmailChecks', { workspace_id: WS, checks: PEOPLE.map(([email, c]) => ({ email, checked_at: CHECKED, ...c })) }, key)
  check('the four checks are on the contacts', wrote.updated === 4, JSON.stringify(wrote))

  const staged = await api('POST', '/api/contacts.import', {
    workspace_id: WS,
    contacts: PEOPLE.map(([email]) => ({ email, first_name: 'Ava' })),
    subscribe_to_lists: ['qacold'],
    email_check: 'verified',
    verified_name: 'Players checked before',
    existing_contacts: 'update'
  })
  const id = staged.verified.job_id
  let job
  for (let i = 0; i < 90; i++) {
    job = (await api('GET', `/api/emailValidation.job?workspace_id=${WS}&job_id=${id}`)).job
    if (job.state === 'finished') break
    await sleep(2000)
  }
  console.log('the import:', JSON.stringify({ state: job.state, counts: job.counts, rejects: job.rejects, checked_recently: job.checked_recently }))
  check('the import finished without a checker', job.state === 'finished')
  check('all four were decided by the earlier check', job.checked_recently === 4, String(job.checked_recently))
  check('three passed and are on the list, the full mailbox is rejected', job.counts.inserted === 3 && job.counts.rejected === 1 && job.rejects.full_mailbox === 1)
  const contact = (await api('GET', `/api/contacts.getByEmail?workspace_id=${WS}&email=${encodeURIComponent(PEOPLE[0][0])}`)).contact
  check('the contact keeps the date of its check', new Date(contact.email_check_at).getTime() === new Date(CHECKED).getTime(), `${contact.email_check_at} / ${CHECKED}`)

  const browser = await chromium.launch()
  for (const width of [1440, 1728, 390]) {
    const context = await browser.newContext({ viewport: { width, height: 900 }, locale: 'en-US' })
    await context.addInitScript((value) => localStorage.setItem('auth_token', value), token)
    const page = await context.newPage()
    const errors = []
    page.on('pageerror', (error) => errors.push(error.message))
    await page.goto(`${BASE}/console/workspace/${WS}/contacts/import/jobs/${id}`)
    const note = page.getByTestId('checked-recently-note')
    await note.waitFor({ timeout: 20000 })
    const words = (await note.textContent())?.trim()
    check(`[${width}] the page says it`, words === 'Checked less than 30 days ago: 4 people were not asked again. The earlier answer counts.', words)
    const sideways = await page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth)
    check(`[${width}] no sideways scroll`, sideways <= 0, String(sideways))
    check(`[${width}] the line wraps inside its box`, !(await note.evaluate((node) => node.scrollWidth > node.clientWidth + 1)))
    check(`[${width}] no script error`, errors.length === 0, errors.join(' | '))
    const file = `recent-${width}.png`
    await page.waitForTimeout(600)
    await page.screenshot({ path: path.join(OUT, file), fullPage: true })
    if (process.env.QA_EMIT === '1') console.log(`@@FILE ${file} ${fs.readFileSync(path.join(OUT, file)).toString('base64')}@@`)
    await context.close()
  }
  await browser.close()
  console.log(`${passed} passed, ${failed} failed`)
  process.exitCode = failed ? 1 : 0
}
main().catch((error) => {
  console.log(error)
  process.exitCode = 2
})
