import { expect, test, type APIRequestContext, type Page } from '@playwright/test'
import { WORKSPACE, api, openConsole, signIn } from './live'

/**
 * The checker's numbers on its settings form, against a real server (see live.ts): what is saved is read back from the
 * server. The checker's address is made up, so no mailbox is ever asked.
 */

type Settings = { servers?: { checks_per_minute?: number }[]; mail_lane_per_minute?: number; pace_per_minute: number; microsoft_mail_server?: Record<string, unknown> }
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
  await drawer.getByTestId('mail-server-advanced').click()
  await expect(drawer.getByTestId('mail-server-rest')).toBeVisible()
  return drawer
}

const save = async (page: Page) => {
  const answer = page.waitForResponse((response) => response.url().includes('/api/workspaces.updateIntegration'))
  await page.getByRole('button', { name: 'Save', exact: true }).click()
  expect((await answer).status()).toBe(200)
}

test('opened and saved, the server holds what it held', async ({ page }) => {
  const before = await stored()
  await openForm(page)
  await save(page)
  expect(await stored()).toEqual(before)
})

for (const width of [1440, 1728, 390]) {
  test(`every number is kept by the server and shown again at ${width}`, async ({ page }) => {
    await page.setViewportSize({ width, height: 1200 })
    let drawer = await openForm(page)
    // With a list of checker servers the checks a minute in all are the first server's own number, in its row.
    const total = async () => {
      if (await drawer.getByTestId('servers-card').count()) {
        const row = drawer.getByTestId('server-row-s1')
        if (await row.getByRole('button', { name: 'Edit' }).count()) await row.getByRole('button', { name: 'Edit' }).click()
        return row.getByLabel('Checks a minute', { exact: true })
      }
      return drawer.getByLabel('Checks a minute in all')
    }
    const fill = async (n: number[]) => {
      await (await total()).fill(String(n[0]))
      await drawer.getByLabel('First rest, in hours').fill(String(n[1]))
      await drawer.getByLabel('Longest rest, in hours').fill(String(n[2]))
      await drawer.getByLabel('Second try after, in hours').fill(String(n[3]))
      await drawer.getByLabel('Ask a person again after a "no such mailbox", in hours').fill(String(n[4]))
      await drawer.getByLabel('Rest after this many refusals in a row').fill(String(n[5]))
      await drawer.getByLabel('Checks between two tests with an invented address').fill(String(n[6]))
    }
    await fill([2, 6, 100, 4, 17, 9, 30])
    await drawer.getByLabel('Add them without a check').click()
    await expect(drawer.getByText('All mail servers together get at most 2 checks a minute, Gmail included.')).toBeVisible()
    await expect(drawer.getByText('Some of these addresses may bounce.')).toBeVisible()
    await save(page)
    const held = await stored()
    expect(held.servers ? held.servers[0].checks_per_minute : held.mail_lane_per_minute).toBe(2)
    expect(held.pace_per_minute).toBe(6)
    expect(held.microsoft_mail_server).toMatchObject({
      hotmail: true, checks_per_minute: 2, first_rest_hours: 6, longest_rest_hours: 100, second_try_hours: 4, ask_again_hours: 17,
      refusals_in_a_row: 9, control_every: 30, unconfirmed: 'add_unchecked'
    })

    // Opened again it shows them, and back to the defaults is a save of its own
    drawer = await openForm(page)
    await expect(await total()).toHaveValue('2')
    await expect(drawer.getByLabel('Longest rest, in hours')).toHaveValue('100')
    await expect(drawer.getByLabel('Ask a person again after a "no such mailbox", in hours')).toHaveValue('17')
    await expect(drawer.getByRole('radio', { name: 'Add them without a check' })).toBeChecked()
    await drawer.getByTestId('mail-server-rest').scrollIntoViewIfNeeded()
    await page.waitForTimeout(400)
    await page.screenshot({ path: `test-results/live/checker-numbers-${width}.png` })
    await fill([4, 12, 48, 12, 12, 6, 50])
    await drawer.getByLabel('Leave them out').click()
    await save(page)
    const back = await stored()
    expect(back.servers ? back.servers[0].checks_per_minute : back.mail_lane_per_minute).toBe(4)
    expect(back.microsoft_mail_server).toMatchObject({
      first_rest_hours: 12, longest_rest_hours: 48, second_try_hours: 12, ask_again_hours: 12, refusals_in_a_row: 6, control_every: 50, unconfirmed: 'leave_out'
    })
  })
}

test('a longest rest below the first rest is refused in the form, and nothing is saved', async ({ page }) => {
  const before = await stored()
  const drawer = await openForm(page)
  await drawer.getByLabel('First rest, in hours').fill('30')
  await drawer.getByLabel('Longest rest, in hours').fill('20')
  await expect(drawer.getByText('Enter a whole number from 30 to 168')).toBeVisible()
  await page.getByRole('button', { name: 'Save', exact: true }).click()
  await expect(drawer.getByLabel('Longest rest, in hours')).toBeFocused()
  expect(await stored()).toEqual(before)
})

/** Needs a server that keeps the switches a save leaves out. */
test('a switch another owner changed stays as it is when an older copy of the form is saved', async ({ page, context }) => {
  const older = await openForm(page)

  const other = await context.newPage()
  const newer = await openForm(other)
  await newer.getByRole('switch', { name: 'Check all other Microsoft addresses at their mail server' }).click()
  await newer.getByRole('switch', { name: 'Check hotmail.com addresses at their mail server' }).click()
  await newer.getByRole('switch', { name: 'Enabled' }).click()
  await save(other)
  const switched = { hotmail: false, others: true, special_answer_exists: true }
  expect(await stored()).toMatchObject({ enabled: false, microsoft_mail_server: switched })

  // The older copy still shows the switches as they were, and its owner changes a number only
  await expect(older.getByRole('switch', { name: 'Check hotmail.com addresses at their mail server' })).toBeChecked()
  await older.getByLabel('First rest, in hours').fill('7')
  await save(page)
  expect(await stored()).toMatchObject({ enabled: false, microsoft_mail_server: { ...switched, first_rest_hours: 7 } })
})
