import { expect, test, type APIRequestContext, type Page } from '@playwright/test'
import { WORKSPACE, api, createApiKey, deleteApiKey, openConsole, signIn } from './live'

/**
 * Settings, Sender domains, against a real server (see live.ts): every state the page can
 * show is written through the server's own routes, then read off the rendered page at the
 * three widths the design is drawn at. The screenshots land in `test-results/live/` and are
 * compared with the Figma frames 16:1098 (1440), 16:1656 (1728) and 16:2214 (390).
 */

const WIDTHS = [
  { width: 1440, height: 1000 },
  { width: 1728, height: 1000 },
  { width: 390, height: 844 }
]

const MANUAL = 'news.example.com'
const GATE = 'mail.example.org'
const LISTED = 'promo.example.com'
const FREE = 'relay.example.net'

let token = ''

async function write(request: APIRequestContext, bearer: string, body: Record<string, unknown>) {
  await api(request, '/api/senderDomains.update', bearer, { workspace_id: WORKSPACE, ...body })
}

async function open(page: Page) {
  await openConsole(page, token, `/console/workspace/${WORKSPACE}/settings/sender-domains`)
  await expect(page.getByTestId('sender-domains-summary')).toBeVisible()
}

/** What the page shows for one domain, as a table row or as a card. */
const entry = (page: Page, domain: string) =>
  page.locator('tr.ant-table-row, [data-testid="sender-domain-card"]').filter({ hasText: domain })

test.beforeAll(async ({ playwright, baseURL }) => {
  const request = await playwright.request.newContext({ baseURL })
  token = await signIn(request)
  // The gate's hold and a listing are controllers' words: the server takes them from an API
  // key only, so the states the page reads are written the way they are in production.
  const key = await createApiKey(request, token)

  const { sender_domains: current } = await api<{
    sender_domains: { domain: string; state: string; has_record: boolean }[]
  }>(request, `/api/senderDomains.list?workspace_id=${WORKSPACE}`, token)
  for (const { domain, state } of current) {
    if (state !== 'active') {
      await write(request, key, {
        domain,
        blocklist_status: 'clear',
        state: 'active',
        state_reason: 'QA start'
      })
    }
  }

  await write(request, key, {
    domain: GATE,
    daily_cap: 3000,
    warmup_day: 3,
    warmup_status: 'warming',
    warmup_gates_enabled: true,
    blocklist_status: 'clear',
    blocklist_checked_at: new Date().toISOString(),
    state: 'held_gate',
    state_reason: 'Bounce rate 6.2% over the last 500 sends, above the 5% gate.'
  })
  await write(request, key, {
    domain: LISTED,
    daily_cap: 48000,
    warmup_status: 'warm',
    blocklist_status: 'listed',
    blocklist_since: new Date().toISOString(),
    state_reason: 'Listed on Spamhaus DBL.'
  })
  await write(request, token, {
    domain: MANUAL,
    daily_cap: 480,
    state: 'held_manual',
    state_reason: 'Provider refuses our login'
  })
  await deleteApiKey(request, token, key)
  await request.dispose()
})

for (const viewport of WIDTHS) {
  test.describe(`${viewport.width}px`, () => {
    test.use({ viewport })

    test('shows every state in words, with no bare dash and nothing cut off', async ({ page }) => {
      await open(page)

      await expect(entry(page, MANUAL)).toContainText('held: manual')
      await expect(entry(page, MANUAL)).toContainText(/by qa\+root · \d+ \w{3}/)
      await expect(entry(page, GATE)).toContainText('held: bounce gate')
      await expect(entry(page, GATE)).toContainText(/since \d\d:\d\d today/)
      await expect(entry(page, GATE)).toContainText('Day 3')
      await expect(entry(page, LISTED)).toContainText('held: blocklist')
      await expect(entry(page, LISTED)).toContainText('Listed')
      await expect(entry(page, LISTED)).toContainText('48,000')
      await expect(entry(page, FREE)).toContainText('active')
      await expect(entry(page, FREE)).toContainText('Not checked')
      await expect(page.getByTestId('sender-domains-summary')).toContainText('3 held')

      const main = page.locator('main').last()
      expect(await main.innerText()).not.toContain('—')

      // A text the build's catalogue lacks shows as its id, so the help is read to its end.
      await expect(main).toContainText('Bounce % turns red at 5% or more, once a domain has sent 100')

      // The page never scrolls sideways; only the table inside it may.
      const page_ = await page.evaluate(() => ({
        scroll: document.documentElement.scrollWidth,
        client: document.documentElement.clientWidth
      }))
      expect(page_.scroll).toBeLessThanOrEqual(page_.client)

      // A domain stays on one line.
      const name = entry(page, MANUAL).getByText(MANUAL, { exact: true })
      expect((await name.boundingBox())!.height).toBeLessThan(26)

      if (viewport.width > 768) {
        // The table is as wide as its column of the window: 1440 and 1728 minus the two
        // 250px menus and the 24px padding on each side.
        const table = await page.locator('.ant-table-wrapper').boundingBox()
        expect(Math.abs(table!.width - (viewport.width - 500 - 48))).toBeLessThanOrEqual(4)
        // The pinned columns hide what scrolls behind them.
        // Under the pointer too: antd repaints the cells of a hovered row.
        await page.locator('tr.ant-table-row').first().hover()
        const pinned = await page
          .locator('.ant-table-cell-fix')
          .evaluateAll((cells) => cells.map((cell) => getComputedStyle(cell).backgroundColor))
        expect(pinned.length).toBeGreaterThan(0)
        expect(pinned.filter((colour) => /rgba\(.*, 0(\.\d+)?\)|transparent/.test(colour))).toEqual([])
      } else {
        await expect(page.locator('.ant-table')).toHaveCount(0)
        // The held ones come first, whatever other domains the test server has.
        const cards = await page.getByTestId('sender-domain-card').allInnerTexts()
        const firstFree = cards.findIndex((card) => card.includes(FREE))
        for (const held of [MANUAL, GATE, LISTED]) {
          expect(cards.findIndex((card) => card.includes(held))).toBeLessThan(firstFree)
        }
      }
      await page.screenshot({
        path: `test-results/live/sender-domains-${viewport.width}.png`,
        fullPage: true
      })
    })

    test('the drawer shows the reason, and no Release for a controller hold', async ({ page }) => {
      await open(page)
      await entry(page, GATE).getByRole('button', { name: /Edit/ }).click()
      const block = page.getByTestId('sender-domain-hold-block')
      await expect(block).toContainText('Bounce rate 6.2%')
      await expect(block).toContainText('Released by the bounce gate, not by hand')
      await expect(page.getByRole('button', { name: 'Release' })).toHaveCount(0)
      await page.waitForTimeout(400)
      await page.screenshot({ path: `test-results/live/sender-domains-drawer-${viewport.width}.png` })
    })
  })
}

test('holds a domain and releases it, each with a reason, and the server has both', async ({
  page,
  request
}) => {
  await page.setViewportSize({ width: 1440, height: 1000 })
  await open(page)
  await entry(page, FREE).getByRole('button', { name: /Edit/ }).click()
  const block = page.getByTestId('sender-domain-hold-block')

  await block.getByRole('button', { name: 'Hold this domain' }).click()
  const confirm = page.getByRole('button', { name: 'Hold domain' })
  await expect(confirm).toBeDisabled()
  await page.getByTestId('hold-reason').fill('QA hold')
  await page.waitForTimeout(400)
  await page.screenshot({ path: 'test-results/live/sender-domains-hold-1440.png' })
  await confirm.click()

  // The open drawer and the row behind it both follow the server.
  await expect(block).toContainText('held: manual')
  await expect(block).toContainText('QA hold')
  await expect(entry(page, FREE)).toContainText('held: manual')

  await block.getByRole('button', { name: 'Release' }).click()
  // The server's own count, asked without writing: the domain is still held while it shows.
  await expect(page.getByTestId('release-numbers')).toContainText('within the daily limits')
  await expect(block).toContainText('held: manual')
  await page.getByTestId('hold-reason').fill('QA release')
  await page.waitForTimeout(400)
  await page.screenshot({ path: 'test-results/live/sender-domains-release-1440.png' })
  await page.locator('.ant-modal').getByRole('button', { name: 'Release' }).click()
  await expect(block).toContainText('active')

  const { sender_domains: domains } = await api<{
    sender_domains: { domain: string; state: string }[]
  }>(request, `/api/senderDomains.list?workspace_id=${WORKSPACE}`, token)
  expect(domains.find((view) => view.domain === FREE)?.state).toBe('active')
})

test('saves a new cap, and the row shows it', async ({ page }) => {
  await page.setViewportSize({ width: 1440, height: 1000 })
  await open(page)
  await entry(page, FREE).getByRole('button', { name: /Edit/ }).click()
  const cap = String(1000 + (Date.now() % 900))
  await page.getByLabel('Cap per day').fill(cap)
  await expect(page.getByTestId('cap-change')).toContainText(
    `After saving: ${Number(cap).toLocaleString('en-US')}`
  )
  await page.getByRole('button', { name: 'Save' }).click()
  await expect(entry(page, FREE)).toContainText(Number(cap).toLocaleString('en-US'))
})
