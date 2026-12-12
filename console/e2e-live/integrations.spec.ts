import { expect, test, type APIRequestContext, type Page } from '@playwright/test'
import { WORKSPACE, api, createApiKey, deleteApiKey, openConsole, signIn } from './live'

/**
 * Settings, Integrations, against a real server (see live.ts): the tables, the drawer and the
 * on/off switch, which is thrown on the page and read back from the server. The screenshots
 * are compared with the Figma frames 7:2 (1440), 18:1398 (1728), 8:202 (390) and 12:639.
 */

const WIDTHS = [
  { width: 1440, height: 1000 },
  { width: 1728, height: 1000 },
  { width: 390, height: 844 }
]

/** The integration the switch is tried on; the seed gives it one domain of its own. */
const SWITCHED = 'Postal'
const HELD = 'Bird'

interface LiveIntegration {
  id: string
  name: string
  type: string
  enabled?: boolean
  disabled_reason?: string
}

let token = ''

const integrationsOf = async (request: APIRequestContext): Promise<LiveIntegration[]> => {
  const { workspace } = await api<{ workspace: { integrations?: LiveIntegration[] } }>(
    request,
    `/api/workspaces.get?id=${WORKSPACE}`,
    token
  )
  return workspace.integrations ?? []
}

const switchTo = async (request: APIRequestContext, name: string, enabled: boolean) => {
  const integration = (await integrationsOf(request)).find((one) => one.name === name)!
  if ((integration.enabled !== false) === enabled) return
  await api(request, '/api/workspaces.setIntegrationEnabled', token, {
    workspace_id: WORKSPACE,
    integration_id: integration.id,
    enabled,
    reason: 'QA start'
  })
}

async function open(page: Page) {
  await openConsole(page, token, `/console/workspace/${WORKSPACE}/settings/integrations`)
  await expect(page.getByTestId('email-sending-summary')).toBeVisible()
}

const entry = (page: Page, name: string) =>
  page
    .locator('tr.ant-table-row, [data-testid="email-integration-card"]')
    .filter({ hasText: name })

/** Nothing on the page is an unread fact, a bare dash or an untranslated id. */
async function readsWell(page: Page) {
  const main = page.locator('main').last()
  const text = await main.innerText()
  expect(text).not.toContain('—')
  expect(text).not.toContain('Could not read')
  await expect(page.locator('.ant-spin-spinning')).toHaveCount(0)
  const sizes = await page.evaluate(() => ({
    scroll: document.documentElement.scrollWidth,
    client: document.documentElement.clientWidth
  }))
  expect(sizes.scroll).toBeLessThanOrEqual(sizes.client)
}

test.beforeAll(async ({ playwright, baseURL }) => {
  const request = await playwright.request.newContext({ baseURL })
  token = await signIn(request)
  const key = await createApiKey(request, token)
  await api(request, '/api/senderDomains.update', key, {
    workspace_id: WORKSPACE,
    domain: 'mail.example.org',
    daily_cap: 3000,
    blocklist_status: 'clear',
    state: 'held_gate',
    state_reason: 'Bounce rate 6.2%'
  })
  await deleteApiKey(request, token, key)
  await switchTo(request, SWITCHED, true)
  await request.dispose()
})

for (const viewport of WIDTHS) {
  test.describe(`${viewport.width}px`, () => {
    test.use({ viewport })

    test('lists the sending integrations with their state, limits and switch', async ({ page }) => {
      await open(page)
      await expect(entry(page, HELD)).toContainText('held: bounce gate')
      await expect(entry(page, HELD)).toContainText('0 now · held')
      await expect(entry(page, SWITCHED)).toContainText('active')
      await expect(entry(page, SWITCHED)).toContainText('/day')
      await expect(entry(page, SWITCHED).getByRole('switch')).toBeChecked()
      await expect(page.locator('main').last()).toContainText('Before each send the checks run')
      await readsWell(page)

      if (viewport.width > 768) {
        const table = await page.locator('.ant-table-wrapper').first().boundingBox()
        expect(Math.abs(table!.width - (viewport.width - 500 - 48))).toBeLessThanOrEqual(4)
        // Under the pointer too: antd repaints the cells of a hovered row.
        await page.locator('tr.ant-table-row').first().hover()
        const pinned = await page
          .locator('.ant-table-cell-fix')
          .evaluateAll((cells) => cells.map((cell) => getComputedStyle(cell).backgroundColor))
        expect(pinned.length).toBeGreaterThan(0)
        expect(
          pinned.filter((colour) => /rgba\(.*, 0(\.\d+)?\)|transparent/.test(colour))
        ).toEqual([])
      }
      await page.screenshot({
        path: `test-results/live/integrations-${viewport.width}.png`,
        fullPage: true
      })

      await page.getByRole('tab', { name: /Email validation/ }).click()
      await expect(page.getByText('No validation integration yet')).toBeVisible()
      await page.screenshot({ path: `test-results/live/integrations-validation-${viewport.width}.png` })
    })

    test('the drawer holds what the card held', async ({ page }) => {
      await open(page)
      await entry(page, SWITCHED).getByRole('button', { name: /^Edit/ }).click()
      const drawer = page.locator('.ant-drawer').filter({ hasText: 'Integration' })
      await expect(drawer.getByTestId('drawer-section-sender-state')).toContainText('relay.example.net')
      await expect(drawer.getByTestId('drawer-section-used-for')).toBeVisible()
      await drawer.getByTestId('drawer-section-details').scrollIntoViewIfNeeded()
      await page.waitForTimeout(400)
      await page.screenshot({ path: `test-results/live/integrations-drawer-${viewport.width}.png` })
    })
  })
}

test('switches an integration off and on again, and the server holds both', async ({
  page,
  request
}) => {
  await page.setViewportSize({ width: 1440, height: 1000 })
  await open(page)

  await entry(page, SWITCHED).getByRole('switch').click()
  const confirm = page.getByRole('button', { name: 'Switch off' })
  await expect(confirm).toBeDisabled()
  await page.getByTestId('switch-reason').fill('QA off')
  await page.waitForTimeout(400)
  await page.screenshot({ path: 'test-results/live/integrations-switch-1440.png' })
  await confirm.click()

  await expect(entry(page, SWITCHED)).toContainText('switched off')
  await expect(entry(page, SWITCHED)).toContainText('0 now · switched off')
  await expect(page.getByTestId('email-sending-summary')).toContainText('1 switched off')
  await page.screenshot({ path: 'test-results/live/integrations-off-1440.png' })
  let stored = (await integrationsOf(request)).find((one) => one.name === SWITCHED)
  expect(stored?.enabled).toBe(false)
  expect(stored?.disabled_reason).toBe('QA off')

  // A save of the form, which sends the whole integration back, leaves the switch alone.
  await entry(page, SWITCHED).getByRole('button', { name: /^Edit/ }).click()
  await page.locator('.ant-drawer').getByRole('button', { name: 'Save' }).click()
  await expect(page.locator('.ant-drawer-open')).toHaveCount(0)
  stored = (await integrationsOf(request)).find((one) => one.name === SWITCHED)
  expect(stored?.enabled).toBe(false)

  await entry(page, SWITCHED).getByRole('switch').click()
  await page.getByTestId('switch-reason').fill('QA on')
  await page.getByRole('button', { name: 'Switch on' }).click()
  await expect(entry(page, SWITCHED)).toContainText('active')
  stored = (await integrationsOf(request)).find((one) => one.name === SWITCHED)
  expect(stored?.enabled).not.toBe(false)
})
