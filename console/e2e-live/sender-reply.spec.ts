import { expect, test, type APIRequestContext, type Page } from '@playwright/test'
import { WORKSPACE, api, openConsole, signIn } from './live'

/**
 * The reply address of a sender against a real server (see live.ts): set in the sender's form, read
 * back from the server, shown again, kept when only the name is changed, and cleared. No email is sent.
 */

const NAME = 'Postal'
const ADDRESS = 'support@example.com'
interface StoredSender {
  id: string
  name: string
  email: string
  reply_to?: string
}
interface Stored {
  id: string
  name: string
  email_provider?: Record<string, unknown> & { senders?: StoredSender[] }
}
let token = ''
// The senders as the server had them before the run, without a reply address: names and addresses are put back, the reply address is cleared.
let original: StoredSender[] = []

const stored = async (request: APIRequestContext): Promise<Stored> => {
  const { workspace } = await api<{ workspace: { integrations: Stored[] } }>(
    request,
    `/api/workspaces.get?id=${WORKSPACE}`,
    token
  )
  return workspace.integrations.find((one) => one.name === NAME)!
}

const firstSender = async (request: APIRequestContext): Promise<StoredSender> =>
  (await stored(request)).email_provider!.senders![0]

// "" clears the reply address of every sender, and gives each its stored name back.
const reset = async (request: APIRequestContext) => {
  const one = await stored(request)
  await api(request, '/api/workspaces.updateIntegration', token, {
    workspace_id: WORKSPACE,
    integration_id: one.id,
    name: one.name,
    provider: {
      ...one.email_provider,
      senders: original.map((sender) => ({ ...sender, reply_to: '' }))
    }
  })
}

const drawer = (page: Page) => page.locator('.ant-drawer-open')
const modal = (page: Page) => page.locator('.ant-modal:visible')
const firstRow = (page: Page) => drawer(page).locator('tr.ant-table-row').first()

async function openForm(page: Page) {
  await openConsole(page, token, `/console/workspace/${WORKSPACE}/settings/integrations`)
  await page
    .locator('tr.ant-table-row, [data-testid="email-integration-card"]')
    .filter({ hasText: NAME })
    .getByRole('button', { name: /^Edit/ })
    .first()
    .click()
  await expect(firstRow(page)).toBeVisible()
}

async function openFirstSender(page: Page) {
  await firstRow(page).locator('button:has([data-icon="pen-to-square"])').click()
  await expect(modal(page).getByLabel('Replies go to', { exact: true })).toBeVisible()
}

const saveSender = async (page: Page) => {
  await modal(page).getByRole('button', { name: 'Save', exact: true }).click()
  await expect(modal(page)).toBeHidden()
}
const saveIntegration = (page: Page) =>
  page.locator('.ant-drawer-footer').getByRole('button', { name: 'Save', exact: true }).click()

test.beforeAll(async ({ playwright, baseURL }) => {
  const request = await playwright.request.newContext({ baseURL })
  token = await signIn(request)
  original = (await stored(request)).email_provider!.senders!.map((sender) => ({
    ...sender,
    reply_to: undefined
  }))
  await request.dispose()
})
test.beforeEach(({ request }) => reset(request))
test.afterAll(async ({ playwright, baseURL }) => {
  const request = await playwright.request.newContext({ baseURL })
  await reset(request)
  await request.dispose()
})

for (const width of [1440, 390]) {
  test(`${width}px: set, read back, shown again, name changed and the address kept, cleared`, async ({
    page,
    request
  }) => {
    await page.setViewportSize({ width, height: 900 })
    await openForm(page)

    // Set: typed with spaces around, stored trimmed.
    await openFirstSender(page)
    await modal(page).getByLabel('Replies go to', { exact: true }).fill(` ${ADDRESS} `)
    await expect(modal(page).getByPlaceholder('support@example.com')).toBeVisible()
    await page.waitForTimeout(400)
    expect(
      await page.evaluate(() => document.documentElement.scrollWidth - window.innerWidth)
    ).toBeLessThanOrEqual(0)
    await page.screenshot({ path: `test-results/live/sender-reply-${width}.png` })
    await saveSender(page)
    await expect(firstRow(page)).toContainText(`Replies go to: ${ADDRESS}`)
    await saveIntegration(page)
    await expect.poll(async () => (await firstSender(request)).reply_to).toBe(ADDRESS)

    // Shown again after a reload, in the table and in the form.
    await openForm(page)
    await expect(firstRow(page)).toContainText(`Replies go to: ${ADDRESS}`)
    await openFirstSender(page)
    await expect(modal(page).getByLabel('Replies go to', { exact: true })).toHaveValue(ADDRESS)

    // Only the name changed: the table keeps the address, and the server keeps it too.
    const before = await firstSender(request)
    await modal(page).getByPlaceholder('Sender Name').fill(`${before.name} renamed`)
    await saveSender(page)
    await expect(firstRow(page)).toContainText(`Replies go to: ${ADDRESS}`)
    await saveIntegration(page)
    await expect
      .poll(async () => (await firstSender(request)).name)
      .toBe(`${before.name} renamed`)
    expect((await firstSender(request)).reply_to).toBe(ADDRESS)

    // Cleared: the line goes, and the server has none.
    await openForm(page)
    await openFirstSender(page)
    await modal(page).getByLabel('Replies go to', { exact: true }).fill('')
    await saveSender(page)
    await expect(firstRow(page)).not.toContainText('Replies go to')
    await saveIntegration(page)
    await expect.poll(async () => (await firstSender(request)).reply_to ?? '').toBe('')
  })
}

test('a wrong address is stopped in the form, before the server is asked', async ({ page, request }) => {
  let asked = 0
  await page.route('**/api/workspaces.updateIntegration', (route) => {
    asked++
    return route.continue()
  })
  await openForm(page)
  await openFirstSender(page)
  await modal(page).getByLabel('Replies go to', { exact: true }).fill('Support <support@example.com>')
  await modal(page).getByRole('button', { name: 'Save', exact: true }).click()
  await expect(modal(page)).toContainText('Enter one email address, like support@example.com')
  expect(asked).toBe(0)
  expect((await firstSender(request)).reply_to ?? '').toBe('')
})
