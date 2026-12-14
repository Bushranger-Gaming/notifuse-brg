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
type Settings = { pace_per_minute: number; daily_cap?: number; unknown_retry_minutes?: number; servers?: Server[] }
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
      mail_lane_per_minute: 4,
      probe_ip: '203.0.113.10'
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

/** The one row whose fields are open, and one of its fields. */
const openRow = (drawer: Locator) => drawer.locator('[data-testid^="server-"][data-testid$="-edit"]')
const field = (drawer: Locator, label: string) => openRow(drawer).getByLabel(label, { exact: true })
const rowOf = (drawer: Locator, id: number) => drawer.getByTestId(`server-row-s${id}`)
const hostOf = (server: Server) => new URL(server.endpoint_url!).host

/** Adds one server through the form: an empty row, its name, its address and its probe IP. */
const addServer = async (drawer: Locator, name: string, address: string, ip: string) => {
  await drawer.getByRole('button', { name: 'Add server' }).click()
  await field(drawer, 'Name').fill(name)
  await field(drawer, 'Address').fill(address)
  await field(drawer, 'Checks from').fill(ip)
}

const removeServer = async (page: Page, drawer: Locator, id: number, name: string) => {
  await rowOf(drawer, id).getByRole('button', { name: 'Edit' }).click()
  await openRow(drawer).getByRole('button', { name: 'Remove server' }).click()
  await page.getByRole('dialog', { name: `Remove ${name}?` }).getByRole('button', { name: 'Remove server' }).click()
  await expect(rowOf(drawer, id)).toContainText('Removed with your next Save')
}

const noSideways = async (page: Page) =>
  expect(await page.evaluate(() => document.documentElement.scrollWidth - window.innerWidth)).toBeLessThanOrEqual(0)

for (const width of [1440, 390]) {
  test(`two servers added, one changed, one removed, at ${width}`, async ({ page }) => {
    await page.setViewportSize({ width, height: 1200 })
    let drawer = await openForm(page)

    await addServer(drawer, 'Beta', 'https://checker-b.example.test', '203.0.113.11')
    await addServer(drawer, '', 'https://checker-c.example.test', '203.0.113.12')
    await expect(drawer.getByTestId('servers-foot')).toHaveText('3 of 3 servers are on: 12 checks a minute together.')
    await expect(drawer.getByTestId('servers-notice')).toContainText('Gmail: 2 a minute on each, 6 in all.')
    await drawer.getByTestId('servers-card').scrollIntoViewIfNeeded()
    await page.screenshot({ path: `test-results/live/checker-servers-add-${width}.png` })
    await save(page)

    // An id is never given twice, so the second run of this test sees others than the first.
    const added = (await stored()).servers!
    expect(added).toHaveLength(3)
    expect(added[0]).toMatchObject({ id: 1, endpoint_url: 'https://checker.example.test' })
    expect(added[1]).toMatchObject({ name: 'Beta', endpoint_url: 'https://checker-b.example.test', probe_ip: '203.0.113.11', checks_per_minute: 4 })
    expect(added[2]).toMatchObject({ endpoint_url: 'https://checker-c.example.test', probe_ip: '203.0.113.12', checks_per_minute: 4 })
    const [beta, third] = [added[1].id!, added[2].id!]

    // Opened again it shows them, in the server's order; one is changed and one is taken out.
    drawer = await openForm(page)
    await expect(rowOf(drawer, beta)).toContainText('Beta')
    await expect(rowOf(drawer, third)).toContainText(hostOf(added[2]))
    await rowOf(drawer, beta).getByRole('button', { name: 'Edit' }).click()
    await field(drawer, 'Name').fill('Renamed')
    await field(drawer, 'Checks a minute').fill('2')
    await removeServer(page, drawer, third, hostOf(added[2]))
    await drawer.getByTestId('servers-card').scrollIntoViewIfNeeded()
    await noSideways(page)
    await page.screenshot({ path: `test-results/live/checker-servers-remove-${width}.png` })
    await save(page)

    const after = (await stored()).servers!
    expect(after).toHaveLength(2)
    expect(after[1]).toMatchObject({ id: beta, name: 'Renamed', endpoint_url: 'https://checker-b.example.test', checks_per_minute: 2 })

    // The figures under the table name every server, and their sum.
    await openConsole(page, token, `/console/workspace/${WORKSPACE}/settings/integrations`)
    await page.getByRole('tab', { name: /Email validation/ }).click()
    await expect(page.getByTestId(`server-today-${beta}`)).toContainText('Renamed')
    await expect(page.getByTestId('server-today-all')).toContainText('6 checks a minute')
    await page.getByTestId('checker-servers-today').scrollIntoViewIfNeeded()
    await noSideways(page)
    await page.screenshot({ path: `test-results/live/checker-servers-today-${width}.png` })

    // The way back for the next run: everything but the first server is taken out again.
    drawer = await openForm(page)
    await removeServer(page, drawer, beta, 'Renamed')
    await save(page)
    expect((await stored()).servers).toHaveLength(1)
  })
}

test('the last server that is on stays on, and more than one means at most 4 each', async ({ page }) => {
  const drawer = await openForm(page)
  await rowOf(drawer, 1).getByRole('switch').click()
  await expect(drawer.getByTestId('servers-list-message')).toContainText('At least one server must stay on.')
  await expect(rowOf(drawer, 1).getByRole('switch')).toBeChecked()

  await rowOf(drawer, 1).getByRole('button', { name: 'Edit' }).click()
  await field(drawer, 'Checks a minute').fill('8')
  await addServer(drawer, 'Beta', 'https://checker-b.example.test', '203.0.113.11')
  await page.getByRole('button', { name: 'Save', exact: true }).click()
  await expect(drawer.getByTestId('server-s1-checks-error')).toContainText('Enter a whole number from 1 to 4')
  expect((await stored()).servers).toHaveLength(1)
})

/** Needs a server that keeps what a save does not name. */
test('an older open form that saves another field keeps the servers, their address and the cap', async ({ page, context }) => {
  const older = await openForm(page)

  const other = await context.newPage()
  const newer = await openForm(other)
  await rowOf(newer, 1).getByRole('button', { name: 'Edit' }).click()
  await field(newer, 'Address').fill('https://checker-moved.example.test')
  await addServer(newer, 'Beta', 'https://checker-b.example.test', '203.0.113.11')
  await newer.getByLabel('Daily cap').fill('700')
  await save(other)

  // The older copy still shows one server at its old address, and its owner changes the retry delay only.
  await expect(older.getByTestId('servers-foot')).toContainText('1 of 1')
  await older.getByLabel('Retry delay for unknown results, in minutes').fill('45')
  await save(page)
  const held = await stored()
  expect(held.servers).toMatchObject([
    { id: 1, endpoint_url: 'https://checker-moved.example.test' },
    { name: 'Beta', endpoint_url: 'https://checker-b.example.test' }
  ])
  expect(held.daily_cap).toBe(700)
  expect(held.unknown_retry_minutes).toBe(45)
})
