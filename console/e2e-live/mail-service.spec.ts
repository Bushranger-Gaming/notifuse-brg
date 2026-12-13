import { expect, test, type APIRequestContext, type Page } from '@playwright/test'
import { WORKSPACE, api, openConsole, signIn } from './live'

/**
 * The mail service of an SMTP integration against a real server (see live.ts): set on the page, read
 * back from the server, and the server's own refusal shown. No mail service is ever contacted.
 */

const NAME = 'Postal'
interface Stored {
  id: string
  name: string
  enabled?: boolean
  email_provider?: Record<string, unknown> & { platform?: string; provider_tracking?: string }
}
let token = ''

const stored = async (request: APIRequestContext, name = NAME): Promise<Stored> => {
  const { workspace } = await api<{ workspace: { integrations: Stored[] } }>(
    request,
    `/api/workspaces.get?id=${WORKSPACE}`,
    token
  )
  return workspace.integrations.find((one) => one.name === name)!
}

const words = async (request: APIRequestContext) => {
  const { email_provider: p } = await stored(request)
  return [p?.platform ?? '', p?.provider_tracking ?? '']
}

const put = async (request: APIRequestContext, platform: string, tracking: string) => {
  const one = await stored(request)
  await api(request, '/api/workspaces.updateIntegration', token, {
    workspace_id: WORKSPACE,
    integration_id: one.id,
    name: one.name,
    provider: { ...one.email_provider, platform, provider_tracking: tracking }
  })
}

const SERVICE = 'Mail service'
const TRACKING = 'Links and opens tracked by the mail service'

async function openForm(page: Page) {
  await openConsole(page, token, `/console/workspace/${WORKSPACE}/settings/integrations`)
  await page
    .locator('tr.ant-table-row, [data-testid="email-integration-card"]')
    .filter({ hasText: NAME })
    .getByRole('button', { name: /^Edit/ })
    .first()
    .click()
  await expect(page.getByLabel(SERVICE, { exact: true })).toBeVisible()
}

const choose = async (page: Page, field: string, option: string) => {
  await page.getByLabel(field, { exact: true }).click()
  await page.locator('.ant-select-dropdown:visible').getByTitle(option, { exact: true }).click()
}
const save = (page: Page) => page.getByRole('button', { name: 'Save', exact: true }).click()
const question = (page: Page) => page.getByRole('dialog').filter({ hasText: 'Change the mail service?' })

const shot = async (page: Page, name: string) => {
  await page.waitForTimeout(400)
  expect(await page.evaluate(() => document.documentElement.scrollWidth - window.innerWidth)).toBeLessThanOrEqual(0)
  await page.screenshot({ path: `test-results/live/${name}.png` })
}

test.beforeAll(async ({ playwright, baseURL }) => {
  const request = await playwright.request.newContext({ baseURL })
  token = await signIn(request)
  await request.dispose()
})
test.beforeEach(({ request }) => put(request, '', ''))

test('every step on the page is what the server stores', async ({ page, request }) => {
  await openForm(page)
  await choose(page, SERVICE, 'UniOne')
  await choose(page, TRACKING, 'Off')
  await save(page)
  await expect(question(page)).toContainText('carry our message id in a header')
  // Cancel saves nothing, and the form keeps what was chosen.
  await question(page).getByRole('button', { name: 'Cancel' }).click()
  expect(await words(request)).toEqual(['', ''])
  await save(page)
  await question(page).getByRole('button', { name: 'Change and save' }).click()
  await expect.poll(() => words(request)).toEqual(['unione', 'off'])

  // UniOne to Maileroo: the tracking choice starts over, and the question says so.
  await openForm(page)
  await choose(page, SERVICE, 'Maileroo')
  await save(page)
  await expect(question(page)).toContainText('is no longer switched off')
  await question(page).getByRole('button', { name: 'Change and save' }).click()
  await expect.poll(() => words(request)).toEqual(['maileroo', ''])

  // Only the tracking: saved without a question.
  await openForm(page)
  await choose(page, TRACKING, 'Off')
  await save(page)
  await expect.poll(() => words(request)).toEqual(['maileroo', 'off'])
  await expect(question(page)).toBeHidden()

  // To Postal while tracking is off: the server would refuse "off" here, so "" travels with it.
  await openForm(page)
  await choose(page, SERVICE, 'Postal')
  await expect(page.getByLabel(TRACKING, { exact: true })).toBeHidden()
  await save(page)
  await question(page).getByRole('button', { name: 'Change and save' }).click()
  await expect.poll(() => words(request)).toEqual(['postal', ''])

  await openForm(page)
  await choose(page, SERVICE, 'None')
  await save(page)
  await question(page).getByRole('button', { name: 'Change and save' }).click()
  await expect.poll(() => words(request)).toEqual(['', ''])
})

test("the server's own sentence is shown when it refuses", async ({ page, request }) => {
  await put(request, 'maileroo', '')
  await openForm(page)
  // The page never sends such a pair itself, so it is put into the request on its way to the real server.
  await page.route('**/api/workspaces.updateIntegration', async (route) => {
    const body = route.request().postDataJSON()
    body.provider.platform = 'postal'
    body.provider.provider_tracking = 'off'
    await route.continue({ postData: JSON.stringify(body) })
  })
  await choose(page, TRACKING, 'Off')
  await save(page)
  const said = page.locator('.ant-message-notice, .ant-message')
  await expect(said.first()).toContainText('provider_tracking')
  await expect(said.first()).not.toContainText('invalid provider configuration')
  await expect(page.getByLabel(SERVICE, { exact: true })).toBeVisible()
  expect(await words(request)).toEqual(['maileroo', ''])
})

test('a form opened before somebody else set UniOne does not undo it when only the name is saved', async ({
  page,
  request
}) => {
  const renamed = `${NAME} renamed`
  await openForm(page)
  // Somebody else sets UniOne with the tracking off while the form is open.
  await put(request, 'unione', 'off')
  try {
    await page.getByLabel('Integration Name', { exact: true }).fill(renamed)
    await save(page)
    await expect.poll(async () => (await stored(request, renamed))?.name).toBe(renamed)
    // Nothing about the mail service was changed on the page, so nothing is asked and nothing cleared.
    await expect(question(page)).toBeHidden()
    const { email_provider: p } = await stored(request, renamed)
    expect([p?.platform ?? '', p?.provider_tracking ?? '']).toEqual(['unione', 'off'])
  } finally {
    const one = (await stored(request, renamed)) ?? (await stored(request))
    await api(request, '/api/workspaces.updateIntegration', token, {
      workspace_id: WORKSPACE,
      integration_id: one.id,
      name: NAME,
      provider: one.email_provider
    })
  }
})

test('while the change is saved the question cannot be closed, and it is saved once', async ({
  page,
  request
}) => {
  let sent = 0
  await openForm(page)
  // The server answers late, so there is time to try everything.
  await page.route('**/api/workspaces.updateIntegration', async (route) => {
    sent++
    await new Promise((resolve) => setTimeout(resolve, 2000))
    await route.continue()
  })
  await choose(page, SERVICE, 'UniOne')
  await save(page)
  await question(page).getByRole('button', { name: 'Change and save' }).click()

  await expect(question(page).getByRole('button', { name: 'Cancel' })).toBeDisabled()
  await page.keyboard.press('Escape')
  await page.waitForTimeout(500)
  await expect(question(page)).toBeVisible()
  expect(sent).toBe(1)

  await expect(question(page)).toBeHidden()
  await expect.poll(() => words(request)).toEqual(['unione', ''])
  expect(sent).toBe(1)
})

for (const width of [1440, 390]) {
  test(`${width}px: the form and the question`, async ({ page }) => {
    await page.setViewportSize({ width, height: 900 })
    await openForm(page)
    await choose(page, SERVICE, 'Postal')
    await page.getByLabel(SERVICE, { exact: true }).scrollIntoViewIfNeeded()
    await shot(page, `postal-${width}`)
    await choose(page, SERVICE, 'Maileroo')
    await shot(page, `maileroo-${width}`)
    await save(page)
    await expect(question(page)).toBeVisible()
    await shot(page, `ask-maileroo-${width}`)
    await question(page).getByRole('button', { name: 'Cancel' }).click()
    await expect(question(page)).toBeHidden()
    await choose(page, SERVICE, 'UniOne')
    await choose(page, TRACKING, 'Off')
    await shot(page, `unione-${width}`)
    await save(page)
    await expect(question(page)).toBeVisible()
    await shot(page, `ask-unione-${width}`)
  })
}
