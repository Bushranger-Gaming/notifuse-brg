import { expect, test, type APIRequestContext, type Page } from '@playwright/test'
import { WORKSPACE, api, openConsole, signIn } from './live'

/**
 * The checks a minute of each provider group, against a real server (see live.ts): what is saved
 * is read back from the server. The checker's address is made up, so no mailbox is ever asked.
 */

type GroupSettings = { pace_per_minute?: number; method?: string; paused?: boolean }
type Settings = {
  mail_lane_per_minute?: number
  pace_per_minute: number
  daily_cap?: number
  groups?: Record<string, GroupSettings>
  microsoft_mail_server?: Record<string, unknown>
}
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
      groups: {
        gmail: { method: 'smtp', pace_per_minute: 2 },
        apple: { method: 'smtp', pace_per_minute: 3 },
        microsoft: { method: 'browser' }
      },
      microsoft_mail_server: { hotmail: true, others: false, special_answer_exists: false, special_answer_text: '', checks_per_minute: 2 }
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
  await expect(drawer.getByTestId('provider-pace')).toBeVisible()
  return drawer
}

const save = async (page: Page) => {
  const answer = page.waitForResponse((response) => response.url().includes('/api/workspaces.updateIntegration'))
  await page.getByRole('button', { name: 'Save', exact: true }).click()
  expect((await answer).status()).toBe(200)
}

for (const width of [1440, 390]) {
  test(`Gmail 2 to 4 and back, kept by the server and shown again at ${width}`, async ({ page }) => {
    await page.setViewportSize({ width, height: 1200 })
    let drawer = await openForm(page)

    // The stored numbers show, the other groups' among them.
    await expect(drawer.getByLabel('Gmail')).toHaveValue('2')
    await expect(drawer.getByLabel('Apple')).toHaveValue('3')
    await expect(drawer.getByLabel('Other providers')).toHaveValue('2')

    await drawer.getByLabel('Gmail').scrollIntoViewIfNeeded()
    await drawer.getByLabel('Gmail').fill('4')
    await save(page)

    // Read back from the server: Gmail 4, everything else as it was.
    const held = await stored()
    expect(held.groups).toMatchObject({ gmail: { pace_per_minute: 4 }, apple: { pace_per_minute: 3 } })

    // Opened again it shows them, and back to 2 is a save of its own.
    drawer = await openForm(page)
    await expect(drawer.getByLabel('Gmail')).toHaveValue('4')
    await expect(drawer.getByLabel('Apple')).toHaveValue('3')
    await expect(drawer.getByLabel('Other providers')).toHaveValue('2')

    await drawer.getByLabel('Gmail').scrollIntoViewIfNeeded()
    await page.waitForTimeout(400)
    await page.screenshot({ path: `test-results/live/provider-pace-${width}.png` })

    await drawer.getByLabel('Gmail').fill('2')
    await save(page)
    expect(await stored()).toMatchObject({ groups: { gmail: { pace_per_minute: 2 } } })
  })
}

test('an older open form that saves something else does not put Gmail back', async ({ page, context }) => {
  // This form is opened while Gmail is 2.
  const older = await openForm(page)
  await expect(older.getByLabel('Gmail')).toHaveValue('2')

  // Another form sets Gmail to 4 and saves.
  const other = await context.newPage()
  const newer = await openForm(other)
  await newer.getByLabel('Gmail').fill('4')
  await save(other)
  expect(await stored()).toMatchObject({ groups: { gmail: { pace_per_minute: 4 } } })

  // The older form still shows 2, but its owner changes a number of the form only; the save
  // leaves Gmail alone, so the server keeps 4.
  await expect(older.getByLabel('Gmail')).toHaveValue('2')
  await older.getByLabel('Daily cap').fill('700')
  await save(page)
  const after = await stored()
  expect(after.groups).toMatchObject({ gmail: { pace_per_minute: 4 } })
  expect(after.daily_cap).toBe(700)
})
