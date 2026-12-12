// A look at Import and validation on a running server, changing nothing on it (no job is started,
// no setting is touched): signs in, opens the history, the start page with a made-up file in cold and
// warm, at 1440 and 390 wide, writes screenshots to QA_OUT and prints what each page says.
//
//   QA_BASE=http://host:18062 QA_MAIL=http://host:18063 QA_OUT=/tmp/smoke node qa/import-validation.smoke.mjs
import { chromium } from '@playwright/test'
import fs from 'node:fs'
import path from 'node:path'

const BASE = (process.env.QA_BASE || '').replace(/\/$/, '')
const MAIL = (process.env.QA_MAIL || '').replace(/\/$/, '')
const WS = process.env.QA_WORKSPACE || 'qademo'
const ROOT = process.env.QA_ROOT || 'qa+root@example.test'
const OUT = process.env.QA_OUT || 'smoke-out'
const EMIT = process.env.QA_EMIT === '1'
if (!BASE || !MAIL) throw new Error('QA_BASE and QA_MAIL are required')
fs.mkdirSync(OUT, { recursive: true })
const sleep = (ms) => new Promise((resolve) => setTimeout(resolve, ms))

async function raw(method, pathname, body, base = BASE, token = '') {
  const response = await fetch(base + pathname, {
    method,
    headers: { 'Content-Type': 'application/json', ...(token ? { Authorization: `Bearer ${token}` } : {}) },
    body: body === undefined ? undefined : JSON.stringify(body)
  })
  const text = await response.text()
  try {
    return { status: response.status, json: text ? JSON.parse(text) : {} }
  } catch {
    return { status: response.status, json: {} }
  }
}

async function signIn() {
  const seen = new Set(((await raw('GET', '/api/v1/messages', undefined, MAIL)).json.messages || []).map((m) => m.ID))
  const signin = await raw('POST', '/api/user.signin', { email: ROOT })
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
  if (!verified.json.token) throw new Error(`sign-in failed: ${verified.status} ${JSON.stringify(signin.json)}`)
  return verified.json.token
}

async function shot(page, name, width) {
  await sleep(700)
  const file = `${name}-${width}.png`
  await page.screenshot({ path: path.join(OUT, file), fullPage: true })
  if (EMIT) console.log(`@@FILE ${file} ${fs.readFileSync(path.join(OUT, file)).toString('base64')}@@`)
}

const token = await signIn()
const browser = await chromium.launch()
const FILE = {
  name: 'cold-batch-dec.csv',
  mimeType: 'text/csv',
  buffer: Buffer.from(
    ['email,first_name,last_name,country,source', ...Array.from({ length: 5 }, (_, i) => `qa+look${i + 1}@example.test,Ava${i},Reed,AU,dec-cold`)].join('\n')
  )
}
for (const width of [1440, 390]) {
  const context = await browser.newContext({ viewport: { width, height: 900 }, timezoneId: 'Europe/Malta', locale: 'en-US' })
  await context.addInitScript((t) => localStorage.setItem('auth_token', t), token)
  const page = await context.newPage()
  const errors = []
  page.on('pageerror', (e) => errors.push(String(e).slice(0, 160)))
  page.on('response', (r) => {
    if (r.url().includes('/api/') && r.status() >= 400) errors.push(`${r.status()} ${new URL(r.url()).pathname}`)
  })
  await page.goto(`${BASE}/console/workspace/${WS}/contacts/import`, { waitUntil: 'domcontentloaded' })
  await page.waitForSelector('[data-testid=imports-tab]', { timeout: 30000 })
  await sleep(1500)
  console.log(`[${width}] history: ${(await page.getByTestId('imports-summary').innerText()).replace(/\s+/g, ' ')} | chip: ${(await page.getByTestId('validator-chip').innerText()).replace(/\s+/g, ' ')}`)
  await shot(page, 'smoke-history', width)
  await page.goto(`${BASE}/console/workspace/${WS}/contacts/import/new`, { waitUntil: 'domcontentloaded' })
  await page.waitForSelector('[data-testid=new-import-page]', { timeout: 30000 })
  await page.setInputFiles('input[type=file]', FILE)
  await page.waitForSelector('[data-testid=file-chosen]')
  await page.waitForSelector('[data-testid=this-import]', { timeout: 20000 }).catch(() => {})
  console.log(`[${width}] start page, cold: ${(await page.getByTestId('before-you-start').innerText()).replace(/\s+/g, ' ').slice(0, 260)}`)
  await shot(page, 'smoke-new-import-cold', width)
  await page.getByTestId('mode-warm').click()
  await shot(page, 'smoke-new-import-warm', width)
  console.log(`[${width}] errors: ${errors.length ? errors.join(' | ') : 'none'}`)
  await context.close()
}
await browser.close()
