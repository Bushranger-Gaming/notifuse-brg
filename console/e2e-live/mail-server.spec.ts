import { expect, test, type APIRequestContext, type Page } from '@playwright/test'
import { WORKSPACE, api, openConsole, signIn } from './live'

/**
 * Microsoft's mail server on the checker's settings form, against a real server (see live.ts): what is saved is read back from the
 * server. The checker's address is made up, so no mailbox is ever asked.
 */

type Settings = { pace_per_minute: number; microsoft_mail_server?: Record<string, unknown> }
type Integration = { id: string; type: string; email_validation_settings?: Settings }

let token = ''
let request: APIRequestContext

async function stored(): Promise<Settings> {
  const { workspace } = await api<{ workspace: { integrations?: Integration[] } }>(request, `/api/workspaces.get?id=${WORKSPACE}`, token)
  return workspace.integrations!.find((integration) => integration.type === 'email_validation')!.email_validation_settings!
}

test.describe.configure({ mode: 'serial' })

test.beforeAll(async ({ playwright, baseURL }) => {
  request = await playwright.request.newContext({ baseURL })
  token = await signIn(request)
  const { workspace } = await api<{ workspace: { integrations?: Integration[] } }>(request, `/api/workspaces.get?id=${WORKSPACE}`, token)
  for (const integration of workspace.integrations ?? []) {
    if (integration.type !== 'email_validation') continue
    await api(request, '/api/workspaces.deleteIntegration', token, { workspace_id: WORKSPACE, integration_id: integration.id })
  }
  await api(request, '/api/workspaces.createIntegration', token, {
    workspace_id: WORKSPACE,
    name: 'Email validation',
    type: 'email_validation',
    email_validation_settings: {
      endpoint_url: 'https://checker.example.test',
      enabled: true,
      pace_per_minute: 6,
      daily_cap: 0,
      unknown_retry_minutes: 30,
      typo_suggestions: true,
      disposable_check: true,
      groups: { microsoft: { method: 'browser' } },
      microsoft_mail_server: { hotmail: false, others: false, special_answer_exists: false, special_answer_text: '', checks_per_minute: 4 }
    }
  })
})

async function openForm(page: Page) {
  await openConsole(page, token, `/console/workspace/${WORKSPACE}/settings/integrations`)
  const edit = page.getByRole('button', { name: /^Edit Email validation$/ }).first()
  await expect(page.getByText('Integrations').first()).toBeVisible()
  if (!(await edit.isVisible())) await page.getByRole('tab', { name: /Email validation/ }).click()
  await (await edit.isVisible() ? edit : page.getByRole('button', { name: /^Edit( Email validation)?$/ }).first()).click()
  const drawer = page.getByRole('dialog', { name: 'Edit email validation integration' })
  await expect(drawer.getByText('How Microsoft is asked')).toBeVisible()
  return drawer
}

const HOTMAIL = 'Check hotmail.com addresses at their mail server'
const OTHERS = 'Check all other Microsoft addresses at their mail server'
const save = (page: Page) => page.getByRole('button', { name: 'Save', exact: true }).click()
const saved = async (page: Page) => {
  const answer = page.waitForResponse((response) => response.url().includes('/api/workspaces.updateIntegration'))
  await save(page)
  expect((await answer).status()).toBe(200)
}

test('opened and saved, the server holds what it held', async ({ page }) => {
  const before = await stored()
  await openForm(page)
  await saved(page)
  expect(await stored()).toEqual(before)
})

for (const width of [1440, 1728, 390]) {
  test(`both switches, the pace and the own words are kept by the server at ${width}`, async ({ page }) => {
    await page.setViewportSize({ width, height: 1200 })
    let drawer = await openForm(page)
    await drawer.getByRole('switch', { name: HOTMAIL }).click()
    await drawer.getByRole('switch', { name: OTHERS }).click()
    await drawer.getByTestId('mail-server-advanced').click()
    await drawer.getByLabel('Checks a minute by the mail server').fill('3')
    await drawer.getByLabel("Microsoft's special reply contains").fill('the words of a test only')
    await page.waitForTimeout(400)
    await page.screenshot({ path: `test-results/live/mail-server-${width}.png` })
    await saved(page)
    expect((await stored()).microsoft_mail_server).toMatchObject({
      hotmail: true, others: true, special_answer_text: 'the words of a test only', checks_per_minute: 3
    })

    drawer = await openForm(page)
    await expect(drawer.getByRole('switch', { name: HOTMAIL })).toBeChecked()
    await expect(drawer.getByRole('switch', { name: OTHERS })).toBeChecked()
    await drawer.getByTestId('mail-server-advanced').click()
    await expect(drawer.getByLabel('Checks a minute by the mail server')).toHaveValue('3')
    await drawer.getByLabel("Microsoft's special reply contains").fill('')
    await saved(page)
    expect((await stored()).microsoft_mail_server).toMatchObject({ special_answer_text: '', checks_per_minute: 3 })

    // With both switches off the numbers are not shown, and what isn't shown is kept.
    drawer = await openForm(page)
    await drawer.getByRole('switch', { name: HOTMAIL }).click()
    await drawer.getByRole('switch', { name: OTHERS }).click()
    await saved(page)
    expect((await stored()).microsoft_mail_server).toMatchObject({ hotmail: false, others: false, checks_per_minute: 3 })
  })
}

test('a pace of 17 is refused in the form, and nothing is saved', async ({ page }) => {
  const before = await stored()
  const drawer = await openForm(page)
  await drawer.getByRole('switch', { name: HOTMAIL }).click()
  await drawer.getByTestId('mail-server-advanced').click()
  await drawer.getByLabel('Checks a minute by the mail server').fill('17')
  await expect(drawer.getByText('Enter a whole number from 1 to 16')).toBeVisible()
  await save(page)
  await page.waitForTimeout(800)
  await expect(drawer).toBeVisible()
  expect(await stored()).toEqual(before)
})
