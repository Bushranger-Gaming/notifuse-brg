import { expect, test, type APIRequestContext, type Page } from '@playwright/test'
import { WORKSPACE, api, openConsole, signIn } from './live'

/**
 * The night pause on its four pages, against a real server (see live.ts): the workspace's on
 * Sending rules, a sender's in its drawer, a flow's in the list of flows and a broadcast's in its
 * form. Each change is made on the page, saved, and read back from the server. The screenshots
 * are compared with the Figma frames 99:4015 to 99:4304.
 */

const SENDER = 'off.example.com'
const FLOW = { id: 'qa-night-welcome', name: 'Welcome series' }
const CAMPAIGN = 'Christmas countdown'
const TEMPLATE = 'qa-night-template'
const WIDTHS = [1440, 1728, 390]
const PAGES = `/console/workspace/${WORKSPACE}`

interface Pause {
  mode: string
  from?: string
  to?: string
}
interface Answer {
  workspace: { rule: Pause & { time_zone: string } }
  items: { type: string; id: string; name: string; night_pause: Pause }[]
}

let token = ''
let broadcastId = ''

const stored = (request: APIRequestContext) =>
  api<Answer>(request, `/api/nightPause.list?workspace_id=${WORKSPACE}`, token)
const ownOf = async (request: APIRequestContext, id: string) =>
  (await stored(request)).items.find((item) => item.id === id)?.night_pause
const set = (request: APIRequestContext, kind: string, id: string, pause: Pause) =>
  api(request, '/api/nightPause.set', token, { workspace_id: WORKSPACE, kind, id, ...pause })

/** Creates what is not there yet from an earlier run. */
const ensure = async (request: APIRequestContext, path: string, body: unknown) => {
  const response = await request.post(path, { headers: { Authorization: `Bearer ${token}` }, data: body })
  return response.ok() ? response.json() : null
}

const setTime = async (page: Page, label: string, time: string) => {
  const field = page.getByRole('textbox', { name: label })
  await field.click()
  await field.fill(time)
  await field.press('Enter')
  await expect(field).toHaveValue(time)
}

const look = async (page: Page, name: string) => {
  await page.waitForTimeout(500)
  await page.screenshot({ path: `test-results/live/${name}.png` })
  const tooWide = await page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth)
  expect(tooWide, `${name}: the page scrolls sideways`).toBeLessThanOrEqual(0)
}

test.beforeAll(async ({ playwright, baseURL }) => {
  const request = await playwright.request.newContext({ baseURL })
  token = await signIn(request)
  const source = '<mjml><mj-body><mj-section><mj-column><mj-text>Hi</mj-text></mj-column></mj-section></mj-body></mjml>'
  await ensure(request, '/api/lists.create', {
    workspace_id: WORKSPACE, id: 'qanight', name: 'QA night', is_double_optin: false, is_public: false
  })
  await ensure(request, '/api/templates.create', {
    workspace_id: WORKSPACE, id: TEMPLATE, name: 'QA night', channel: 'email', category: 'marketing',
    email: { editor_mode: 'code', mjml_source: source, subject: 'Hi', compiled_preview: source }
  })
  await ensure(request, '/api/automations.create', {
    workspace_id: WORKSPACE,
    automation: {
      id: FLOW.id, workspace_id: WORKSPACE, name: FLOW.name, status: 'draft',
      trigger: { event_kind: 'contact.created', frequency: 'once' }, nodes: [], stats: {}
    }
  })
  const { broadcasts } = await api<{ broadcasts: { id: string; name: string }[] }>(
    request, `/api/broadcasts.list?workspace_id=${WORKSPACE}`, token
  )
  broadcastId = broadcasts?.find((one) => one.name === CAMPAIGN)?.id ?? ''
  if (!broadcastId) {
    const { broadcast } = await api<{ broadcast: { id: string } }>(request, '/api/broadcasts.create', token, {
      workspace_id: WORKSPACE, name: CAMPAIGN,
      audience: { list: 'qanight', exclude_unsubscribed: true },
      test_settings: { enabled: false, variations: [{ template_id: TEMPLATE }] }
    })
    broadcastId = broadcast.id
  }
  for (const [kind, id] of [['automation', FLOW.id], ['broadcast', broadcastId], ['sender', SENDER]]) {
    await set(request, kind, id, { mode: 'follow' })
  }
  const { sending_rules: rules } = await api<{ sending_rules: Record<string, unknown> }>(
    request, `/api/workspaces.getSendingRules?workspace_id=${WORKSPACE}`, token
  )
  await api(request, '/api/workspaces.updateSendingRules', token, {
    workspace_id: WORKSPACE,
    sending_rules: { ...rules, night_pause: { mode: 'hours', from: '01:00', to: '08:00', time_zone: 'Australia/Brisbane' } }
  })
  await request.dispose()
})

const openRules = async (page: Page) => {
  await openConsole(page, token, `${PAGES}/settings/sending-rules`)
  const card = page.getByTestId('card-night-pause')
  await expect(card.getByTestId('night-pause-effect')).toBeVisible()
  return card
}

const openSender = async (page: Page) => {
  await openConsole(page, token, `${PAGES}/settings/sender-domains`)
  await page
    .locator('tr.ant-table-row, [data-testid="sender-domain-card"]')
    .filter({ hasText: SENDER })
    .getByRole('button', { name: /^Edit/ })
    .click()
  const card = page.getByTestId('sender-night-pause')
  await card.scrollIntoViewIfNeeded()
  return card
}

const openFlow = async (page: Page) => {
  await openConsole(page, token, `${PAGES}/automations?view=table`)
  await page.locator('tr.ant-table-row').filter({ hasText: FLOW.name }).getByRole('button', { name: 'Night pause' }).click()
  const drawer = page.getByTestId('night-pause-drawer')
  await expect(drawer).toBeVisible()
  return drawer
}

// The button keeps its spinner's name for a while after a save: "loading Save".
const save = (page: Page) => page.getByRole('button', { name: /^(loading )?Save$/ }).click()

test('the workspace: its hours and never, saved and read back', async ({ page, request }) => {
  const card = await openRules(page)
  await expect(card).toContainText('Pauses 01:00 to 08:00 Brisbane time (15:00 to 22:00 UTC).')
  await setTime(page, 'Pause starts at', '00:30')
  await expect(card).toContainText('After saving')
  await save(page)
  await expect(card).toContainText('In force now')
  expect((await stored(request)).workspace.rule).toMatchObject({ mode: 'hours', from: '00:30', to: '08:00', time_zone: 'Australia/Brisbane' })
  await card.getByRole('radio', { name: 'Never pause' }).click()
  await save(page)
  await expect(card).toContainText('In force now')
  expect((await stored(request)).workspace.rule.mode).toBe('never')
  // Back to what the other tests start from: the hours are still there.
  await card.getByRole('radio', { name: 'Pause from' }).click()
  await setTime(page, 'Pause starts at', '01:00')
  await save(page)
  await expect(card).toContainText('In force now')
  expect((await stored(request)).workspace.rule).toMatchObject({ mode: 'hours', from: '01:00', to: '08:00' })
})

test('a sender: its own hours, and back to Sending rules', async ({ page, request }) => {
  const card = await openSender(page)
  await card.getByRole('radio', { name: 'Pause from' }).click()
  await setTime(page, 'Pause starts at', '00:00')
  await setTime(page, 'Pause ends at', '07:00')
  await save(page)
  await expect(card).toBeHidden()
  expect(await ownOf(request, SENDER)).toEqual({ mode: 'hours', from: '00:00', to: '07:00' })
  const again = await openSender(page)
  await expect(again).toContainText('Pauses 00:00 to 07:00, set on this sender.')
  await again.getByRole('radio', { name: 'Follow Sending rules' }).click()
  await save(page)
  await expect(again).toBeHidden()
  expect(await ownOf(request, SENDER)).toBeUndefined()
})

test('a flow: never, read back on its page and in Sending rules', async ({ page, request }) => {
  const drawer = await openFlow(page)
  await drawer.getByRole('radio', { name: 'Never pause' }).click()
  await save(page)
  await expect(drawer).toBeHidden()
  expect(await ownOf(request, FLOW.id)).toEqual({ mode: 'never' })
  await expect(await openFlow(page)).toContainText('Never pauses, set on this flow.')
  await expect((await openRules(page)).getByTestId('night-pause-own')).toContainText('Welcome series')
})

test('a broadcast: its own hours are saved with it, and an edit of something else keeps them', async ({ page, request }) => {
  const edit = async () => {
    await openConsole(page, token, `${PAGES}/broadcasts`)
    await page.getByText(CAMPAIGN).first().waitFor()
    await page.locator('.ant-card').filter({ hasText: CAMPAIGN }).locator('button:has(svg[data-icon="pen-to-square"])').first().click()
    await page.getByRole('tab', { name: /Web Analytics$/ }).click()
    const block = page.getByTestId('broadcast-night-pause')
    await block.scrollIntoViewIfNeeded()
    return block
  }
  const saveIt = async () => {
    await page.getByRole('tab', { name: /Content$/ }).click()
    await save(page)
    await expect(page.getByTestId('broadcast-night-pause')).toBeHidden()
  }
  const block = await edit()
  await block.getByRole('radio', { name: 'Pause from' }).click()
  await setTime(page, 'Pause starts at', '22:00')
  await setTime(page, 'Pause ends at', '09:00')
  await saveIt()
  await expect.poll(() => ownOf(request, broadcastId)).toEqual({ mode: 'hours', from: '22:00', to: '09:00' })
  const again = await edit()
  await expect(again).toContainText('Pauses 22:00 to 09:00, set on this broadcast.')
  await look(page, 'pause-broadcast-1440')
  await page.getByRole('textbox', { name: 'utm_campaign' }).fill('christmas')
  await saveIt()
  expect(await ownOf(request, broadcastId)).toEqual({ mode: 'hours', from: '22:00', to: '09:00' })
})

for (const width of WIDTHS) {
  test(`${width}px: every page, nothing cut off`, async ({ page, request }) => {
    await page.setViewportSize({ width, height: 1100 })
    await set(request, 'sender', SENDER, { mode: 'hours', from: '00:00', to: '07:00' })
    await set(request, 'automation', FLOW.id, { mode: 'never' })
    await set(request, 'broadcast', broadcastId, { mode: 'hours', from: '22:00', to: '09:00' })
    await (await openRules(page)).getByText('These do something else').waitFor()
    await look(page, `pause-rules-${width}`)
    await openSender(page)
    await look(page, `pause-sender-${width}`)
    await openFlow(page)
    await look(page, `pause-flow-${width}`)
  })
}
