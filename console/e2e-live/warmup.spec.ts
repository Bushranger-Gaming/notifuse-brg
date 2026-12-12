import { expect, test, type APIRequestContext, type Page } from '@playwright/test'
import { WORKSPACE, api, openConsole, signIn } from './live'

/**
 * The warm-up and the daily stop in a sender domain's drawer, against a real server (see
 * live.ts): each change is made on the page, saved, and read back from the server. The
 * screenshots are compared with the Figma frames 40:2003 (1440), 68:2513 and 41:2366.
 */

const DOMAIN = 'off.example.com'
const WIDTHS = [1440, 1728, 390]

interface LiveDomain {
  domain: string
  daily_cap: number
  todays_cap?: number
  warmup_enabled?: boolean
  warmup_day?: number
  warmup_start_cap?: number
  warmup_steps?: { until_day: number | null; growth_pct: number }[]
  bounce_stop_applies?: boolean
  bounce_stop_reason?: string
}

let token = ''

const stored = async (request: APIRequestContext): Promise<LiveDomain> => {
  const { sender_domains: all } = await api<{ sender_domains: LiveDomain[] }>(
    request,
    `/api/senderDomains.list?workspace_id=${WORKSPACE}`,
    token
  )
  return all.find((one) => one.domain === DOMAIN)!
}

async function openDrawer(page: Page) {
  await openConsole(page, token, `/console/workspace/${WORKSPACE}/settings/sender-domains`)
  await page
    .locator('tr.ant-table-row, [data-testid="sender-domain-card"]')
    .filter({ hasText: DOMAIN })
    .getByRole('button', { name: /^Edit/ })
    .click()
  const panel = page.getByTestId('warmup-panel')
  await expect(panel).toBeVisible()
  return panel
}

const save = async (page: Page) => {
  await page.getByRole('button', { name: 'Save', exact: true }).click()
  await expect(page.getByTestId('warmup-panel')).toBeHidden()
}

test.beforeAll(async ({ playwright, baseURL }) => {
  const request = await playwright.request.newContext({ baseURL })
  token = await signIn(request)
  await api(request, '/api/senderDomains.update', token, {
    workspace_id: WORKSPACE,
    domain: DOMAIN,
    daily_cap: 2000,
    warmup_enabled: false,
    warmup_start_cap: 500,
    bounce_stop_enabled: true
  })
  await request.dispose()
})

test('switches the warm-up on and off, and the server has both', async ({ page, request }) => {
  const panel = await openDrawer(page)
  await expect(panel.getByLabel('Start limit')).toBeDisabled()
  await panel.getByRole('switch', { name: 'Warm-up' }).click()
  await page.getByRole('button', { name: 'Switch on', exact: true }).click()
  await panel.getByLabel('Start limit').fill('600')
  await panel.getByLabel('Growth of step 1').fill('20')
  await save(page)

  const on = await stored(request)
  expect(on).toMatchObject({ warmup_enabled: true, warmup_start_cap: 600, daily_cap: 2000, todays_cap: 600 })
  expect(on.warmup_steps?.[0]).toEqual({ until_day: 5, growth_pct: 20 })
  expect(on.warmup_steps?.at(-1)?.until_day).toBeNull()

  const again = await openDrawer(page)
  await expect(again.getByTestId('warmup-progress')).toHaveText('Day 1 of 14')
  await expect(again.getByTestId('warmup-numbers')).toContainText('600')
  await again.getByRole('switch', { name: 'Warm-up' }).click()
  await page.getByRole('button', { name: 'Switch off', exact: true }).click()
  await save(page)
  expect(await stored(request)).toMatchObject({ warmup_enabled: false, todays_cap: 2000 })
})

test('switches the daily stop off with a reason, shows it, and switches it on again', async ({ page, request }) => {
  const panel = await openDrawer(page)
  await panel.getByRole('switch', { name: 'Daily stop' }).click()
  const turnOff = page.getByRole('button', { name: 'Turn it off' })
  await expect(turnOff).toBeDisabled()
  await page.getByLabel('Reason (required)').fill('running a one-off test')
  await page.waitForTimeout(500)
  await page.screenshot({ path: 'test-results/live/stop-off-dialog-1440.png' })
  await turnOff.click()
  await save(page)
  expect(await stored(request)).toMatchObject({
    bounce_stop_applies: false,
    bounce_stop_reason: 'running a one-off test'
  })

  const again = await openDrawer(page)
  await expect(again.getByTestId('bounce-status')).toContainText('Sending, with no daily stop')
  await expect(again.getByTestId('bounce-off-why')).toContainText('running a one-off test')
  await again.getByRole('switch', { name: 'Daily stop' }).click()
  await save(page)
  expect(await stored(request)).toMatchObject({ bounce_stop_applies: true })
})

for (const width of WIDTHS) {
  test(`${width}px: nothing cut off, no unread text`, async ({ page }) => {
    await page.setViewportSize({ width, height: 2000 })
    const panel = await openDrawer(page)
    const text = await panel.innerText()
    expect(text).not.toContain('—')
    // A text the build's catalogue lacks shows as its id, so known ones are read in full.
    expect(text).toContain('Warm-up raises the daily limit step by step')
    expect(text).toContain('Stop for the day when bounces are high')
    expect(text).toContain('Last 14 days')
    // A number is whole in its box, and nothing paints outside the panel.
    const cut = await panel.evaluate((root) =>
      [root, ...root.querySelectorAll('input')]
        .filter((node) => node.scrollWidth > node.clientWidth + 1)
        .map((node) => node.getAttribute('aria-label') ?? node.tagName)
    )
    expect(cut).toEqual([])
    await page.waitForTimeout(500)
    await page.screenshot({ path: `test-results/live/warmup-off-${width}.png` })
  })
}
