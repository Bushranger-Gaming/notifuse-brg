// QA of the line about a contact's address on the contact's page, against a REAL Notifuse server: the results are
// written through contacts.setEmailChecks with an API key, as the mailbox checker does, and read on the page.
//   QA_BASE=http://host:port QA_MAIL=http://host:8025 QA_OUT=/tmp/qa-out QA_EMIT=1 node qa/contact-check.qa.mjs
//   (in a throwaway container: crmb.sh test <worktree> "export QA_SCRIPT=contact-check.qa.mjs; $(cat qa-run.sh)" pgmail)
// Made-up addresses only, at providers' domain names; nothing is sent to them and no checker is asked.
import { chromium } from '@playwright/test'
import fs from 'node:fs'
import path from 'node:path'

const BASE = (process.env.QA_BASE || '').replace(/\/$/, '')
const MAIL = (process.env.QA_MAIL || '').replace(/\/$/, '')
const OUT = process.env.QA_OUT || 'qa-out'
const WS = 'qacheck'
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

// 20:30 UTC is the next day in Brisbane, the workspace's zone.
const AT = '2026-12-11T20:30:00Z'
const PEOPLE = [
  ['qa.works@gmail.com', { status: 'valid' }, 'Valid', 'Checked 12 Dec 2026: mailbox works'],
  ['qa.gone@gmail.com', { status: 'invalid', reason: 'mailbox_missing' }, 'Invalid', "Checked 12 Dec 2026: mailbox doesn't exist"],
  ['qa.full@gmail.com', { status: 'invalid', reason: 'full_mailbox' }, 'Invalid', 'Checked 12 Dec 2026: mailbox is full'],
  ['qa.any@company.example.test', { status: 'risky', reason: 'accepts_all' }, 'Risky', "Checked 12 Dec 2026: the mail server accepts every address, so we can't be sure"],
  ['qa.silent@hotmail.com', { status: 'unchecked', reason: 'no_answer' }, 'Unchecked', 'Checked 12 Dec 2026: Microsoft gave no answer'],
  ['qa.yahoo@yahoo.com', null, 'Unchecked', "Yahoo can't be checked"],
  ['qa.never@gmail.com', null, 'Unchecked', 'Not checked yet']
]

async function main() {
  token = await signIn()
  if ((await call('GET', `${BASE}/api/workspaces.get?id=${WS}`, undefined, token)).status !== 200) {
    await api('POST', '/api/workspaces.create', { id: WS, name: 'QA check', settings: { timezone: 'Australia/Brisbane', default_language: 'en', languages: ['en'] } })
  }
  const key = (await api('POST', '/api/workspaces.createAPIKey', { workspace_id: WS, email_prefix: `checker${Date.now()}` })).token
  for (const [email] of PEOPLE) await api('POST', '/api/contacts.upsert', { workspace_id: WS, contact: { email, first_name: 'Ava' } })
  // The upsert's own rules have said something about each ("not verified yet"): the mailbox check replaces it.
  const result = await api('POST', '/api/contacts.setEmailChecks', {
    workspace_id: WS,
    checks: [...PEOPLE.filter(([, c]) => c).map(([email, c]) => ({ email, checked_at: AT, ...c })), { email: 'qa.nobody@gmail.com', status: 'valid', checked_at: AT }]
  }, key)
  console.log('the call answered', JSON.stringify(result))
  check('every contact took its result, the address that is no contact is counted', result.unknown === 1 && result.updated === 5, JSON.stringify(result))

  const browser = await chromium.launch()
  for (const width of [1440, 390]) {
    const context = await browser.newContext({ viewport: { width, height: 900 }, locale: 'en-US' })
    await context.addInitScript((value) => localStorage.setItem('auth_token', value), token)
    const page = await context.newPage()
    for (const [email, , tag, words] of PEOPLE) {
      const stored = (await api('GET', `/api/contacts.getByEmail?workspace_id=${WS}&email=${encodeURIComponent(email)}`)).contact
      await page.goto(`${BASE}/console/workspace/${WS}/contacts?email=${encodeURIComponent(email)}`)
      const row = page.locator('tr', { hasText: email }).first()
      await row.waitFor({ timeout: 20000 })
      await row.locator('.contacts-actions-col button').last().click()
      const panel = page.getByTestId('email-check')
      await panel.waitFor({ timeout: 20000 })
      await page.waitForTimeout(600)
      const line = (await page.getByTestId('email-check-sentence').textContent())?.trim()
      check(`[${width}] ${email} reads: ${words}`, line === words && (await panel.textContent())?.includes(tag), `${line} (${stored.email_check_status} ${stored.email_check_reason ?? ''} ${stored.email_check_source ?? ''})`)
      if (email.startsWith('qa.works') || email.startsWith('qa.any') || email.startsWith('qa.yahoo')) {
        await panel.scrollIntoViewIfNeeded()
        const file = `contact-${email.split('@')[0].slice(3)}-${width}.png`
        await page.screenshot({ path: path.join(OUT, file) })
        if (process.env.QA_EMIT === '1') console.log(`@@FILE ${file} ${fs.readFileSync(path.join(OUT, file)).toString('base64')}@@`)
        const wide = await panel.evaluate((node) => node.scrollWidth > node.clientWidth + 1)
        check(`[${width}] ${email}: the line wraps inside the panel`, !wide)
      }
    }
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
