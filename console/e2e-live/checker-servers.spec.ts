import { expect, test, type APIRequestContext, type Locator, type Page } from '@playwright/test'
import { WORKSPACE, api, openConsole, signIn } from './live'

/**
 * The checker's servers on its settings form, against a real server (see live.ts): what is saved is read back from the
 * server. The checker's addresses are made up and the probe IPs come from 203.0.113.0/24 (TEST-NET-3), so no mailbox is
 * ever asked and no block list is ever consulted about a real address.
 */

type Server = {
  id?: number
  name?: string
  endpoint_url?: string
  probe_ip?: string
  enabled?: boolean
  checks_per_minute?: number
}
type Settings = { pace_per_minute: number; servers?: Server[] }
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
      mail_lane_per_minute: 4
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
  await expect(drawer.getByTestId('servers-card')).toBeVisible()
  return drawer
}

const save = async (page: Page) => {
  const answer = page.waitForResponse((response) => response.url().includes('/api/workspaces.updateIntegration'))
  await page.getByRole('button', { name: 'Save', exact: true }).click()
  expect((await answer).status()).toBe(200)
}

/** Adds one server through the form: an empty row, its name, its address and its probe IP. */
const addServer = async (drawer: Locator, name: string, host: string, ip: string) => {
  await drawer.getByRole('button', { name: 'Add server' }).click()
  await drawer.getByLabel('Name').fill(name)
  await drawer.getByLabel('Address').fill(host)
  await drawer.getByLabel('Checks from').fill(ip)
}

for (const width of [1440, 390]) {
  test(`two servers added, one changed, one removed, at ${width}`, async ({ page }) => {
    await page.setViewportSize({ width, height: 1200 })
    let drawer = await openForm(page)

    // Two are added; the third row of the list is the first server, the one there always was.
    await addServer(drawer, 'Beta', 'https://checker-b.example.test', '203.0.113.11')
    await addServer(drawer, '', 'https://checker-c.example.test', '203.0.113.12')
    await expect(drawer.getByTestId('servers-foot')).toHaveText(/3 of 3 servers are on: 12 checks a minute together\./)
    await page.screenshot({ path: `test-results/live/checker-servers-add-${width}.png` })
    await save(page)

    const added = await stored()
    expect(added.servers).toHaveLength(3)
    expect(added.servers).toMatchObject([
      { id: 1, endpoint_url: 'https://checker.example.test' },
      { id: 2, name: 'Beta', endpoint_url: 'https://checker-b.example.test', probe_ip: '203.0.113.11', checks_per_minute: 4 },
      { id: 3, endpoint_url: 'https://checker-c.example.test', probe_ip: '203.0.113.12', checks_per_minute: 4 }
    ])

    // Opened again it shows them, in the server's order; one is changed and one is taken out.
    drawer = await openForm(page)
    await expect(drawer.getByTestId('server-row-s2')).toContainText('Beta')
    await expect(drawer.getByTestId('server-row-s3')).toContainText('checker-c.example.test')
    await drawer.getByTestId('server-row-s2').getByRole('button', { name: 'Edit' }).click()
    await drawer.getByLabel('Name').fill('Renamed')
    await drawer.getByLabel('Checks a minute').fill('2')
    await drawer.getByTestId('server-row-s3').getByRole('button', { name: 'Edit' }).click()
    await drawer.getByLabel('Remove server').click()
    await page.getByRole('dialog', { name: /Remove checker-c\.example\.test\?/ }).getByRole('button', { name: 'Remove server' }).click()
    await expect(drawer.getByTestId('server-row-s3')).toContainText('Removed with your next Save')
    await page.screenshot({ path: `test-results/live/checker-servers-remove-${width}.png` })
    await save(page)

    const after = await stored()
    expect(after.servers).toHaveLength(2)
    expect(after.servers).toMatchObject([
      { id: 1, endpoint_url: 'https://checker.example.test' },
      { id: 2, name: 'Renamed', checks_per_minute: 2 }
    ])

    // The way back for the next run: everything but the first server is taken out again.
    drawer = await openForm(page)
    await drawer.getByTestId('server-row-s2').getByRole('button', { name: 'Edit' }).click()
    await drawer.getByLabel('Remove server').click()
    await page.getByRole('dialog', { name: /Remove Renamed\?/ }).getByRole('button', { name: 'Remove server' }).click()
    await save(page)
    expect((await stored()).servers).toHaveLength(1)
  })
}

/** Needs a server that keeps the list a save does not name. */
test('an older open form saving another field keeps the servers', async ({ page, context }) => {
  const older = await openForm(page)

  const other = await context.newPage()
  const newer = await openForm(other)
  await addServer(newer, 'Beta', 'https://checker-b.example.test', '203.0.113.11')
  await save(other)
  expect((await stored()).servers).toHaveLength(2)

  // The older copy still shows one server, and its owner changes the daily cap only
  await expect(older.getByTestId('server-row-s2')).toHaveCount(0)
  await older.getByLabel('Daily cap').fill('500')
  await save(page)
  const held = await stored()
  expect(held.servers).toHaveLength(2)
  expect(held.servers).toMatchObject([{ id: 2, endpoint_url: 'https://checker-b.example.test' }])
})
