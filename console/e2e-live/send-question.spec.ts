import { expect, test } from '@playwright/test'
import { WORKSPACE, api, openConsole, signIn } from './live'

/**
 * The question before a broadcast is sent, against a real server (see live.ts): the number is the
 * audience's, the sender is the one the send would use, and nothing is sent by looking at it.
 */

const SENDER = 'hello@mail.example.com'
const stamp = Date.now().toString(36)
const list = `sendq${stamp}`
const NAME = `Send question ${stamp}`

let token = ''

interface Workspace {
  integrations?: { id: string; email_provider?: { senders?: { id: string; email: string }[] } }[]
  settings: Record<string, unknown>
}

test.beforeAll(async ({ playwright, baseURL }) => {
  const request = await playwright.request.newContext({ baseURL })
  token = await signIn(request)
  const { workspace } = await api<{ workspace: Workspace }>(request, `/api/workspaces.get?id=${WORKSPACE}`, token)
  const integration = workspace.integrations?.find((i) => i.email_provider?.senders?.some((s) => s.email === SENDER))
  const sender = integration?.email_provider?.senders?.find((s) => s.email === SENDER)
  if (!integration || !sender) throw new Error(`the test workspace needs an email integration with the sender ${SENDER}`)
  await api(request, '/api/workspaces.update', token, {
    id: WORKSPACE,
    name: 'QA demo',
    settings: { ...workspace.settings, marketing_email_provider_id: integration.id }
  })
  await api(request, '/api/senderDomains.update', token, { workspace_id: WORKSPACE, domain: 'mail.example.com', daily_cap: 10 })
  await api(request, '/api/lists.create', token, { workspace_id: WORKSPACE, id: list, name: `VIP ${stamp}`, is_double_optin: false, is_public: false })
  // The server refuses a domain that takes no mail, as example.com. Nothing is sent to these: the
  // broadcast stays a draft, and the test server hands its mail to a Mailpit.
  const { operations } = await api<{ operations: { error?: string }[] }>(request, '/api/contacts.import', token, {
    workspace_id: WORKSPACE,
    contacts: Array.from({ length: 35 }, (_, i) => ({ email: `sendq-${stamp}-${i}@iana.org` })),
    subscribe_to_lists: [list]
  })
  expect(operations.filter((operation) => operation.error)).toEqual([])
  const { templates } = await api<{ templates: { id: string }[] }>(request, `/api/templates.list?workspace_id=${WORKSPACE}&category=marketing`, token)
  await api(request, '/api/broadcasts.create', token, {
    workspace_id: WORKSPACE,
    name: NAME,
    audience: { list, segments: [], exclude_unsubscribed: true },
    schedule: { is_scheduled: false },
    test_settings: { enabled: false, sample_percentage: 50, variations: [{ variation_name: 'A', template_id: templates[0].id, sender_id: sender.id }] }
  })
})

for (const width of [1440, 1728, 390]) {
  test(`says who gets it, from whom and when it is done, at ${width}`, async ({ page }) => {
    await page.setViewportSize({ width, height: 1000 })
    await openConsole(page, token, `/console/workspace/${WORKSPACE}/broadcasts`)
    await page.locator('.ant-card').filter({ hasText: NAME }).getByRole('button', { name: 'Send or Schedule' }).click()

    const dialog = page.getByRole('dialog')
    await expect(dialog.getByTestId('send-people')).toHaveText('35 people')
    await expect(dialog.getByText(SENDER)).toBeVisible()
    // 35 people at 10 a day, less what went out today
    await expect(dialog.getByTestId('send-done')).toHaveText(/^Probably on \w+day \d+ \w+$/)
    await expect(dialog.getByText(/spread over [45] sending days/)).toBeVisible()
    await expect(dialog.getByRole('button', { name: 'Send to 35 people' })).toBeEnabled()
    await page.waitForTimeout(400)
    await page.screenshot({ path: `test-results/live/send-question-${width}.png` })

    await dialog.getByRole('switch').click()
    await expect(dialog.getByText('Choose a date and a time first')).toBeVisible()
    await page.waitForTimeout(400)
    await page.screenshot({ path: `test-results/live/send-question-later-${width}.png` })
    await dialog.getByRole('button', { name: 'Cancel' }).click()
  })
}

test('names a stopped sender, and sends nothing by being read', async ({ page, request }) => {
  await api(request, '/api/senderDomains.update', token, { workspace_id: WORKSPACE, domain: 'mail.example.com', state: 'held_manual', state_reason: 'QA: stopped for the test' })
  try {
    await openConsole(page, token, `/console/workspace/${WORKSPACE}/broadcasts`)
    await page.locator('.ant-card').filter({ hasText: NAME }).getByRole('button', { name: 'Send or Schedule' }).click()
    const dialog = page.getByRole('dialog')
    await expect(dialog.getByText('mail.example.com is not sending now. The emails wait until it sends again.')).toBeVisible()
    await page.waitForTimeout(400)
    await page.screenshot({ path: 'test-results/live/send-question-stopped-1440.png' })
  } finally {
    await api(request, '/api/senderDomains.update', token, { workspace_id: WORKSPACE, domain: 'mail.example.com', state: 'active', state_reason: 'QA: test over' })
  }
  const { broadcasts } = await api<{ broadcasts: { name: string; status: string }[] }>(request, `/api/broadcasts.list?workspace_id=${WORKSPACE}&limit=100`, token)
  expect(broadcasts.find((broadcast) => broadcast.name === NAME)?.status).toBe('draft')
})

test('names no day while all marketing is paused', async ({ page, request }) => {
  await api(request, '/api/marketingPause.set', token, { workspace_id: WORKSPACE, on: true, reason: 'QA: the question' })
  try {
    await openConsole(page, token, `/console/workspace/${WORKSPACE}/broadcasts`)
    await page.locator('.ant-card').filter({ hasText: NAME }).getByRole('button', { name: 'Send or Schedule' }).click()
    const dialog = page.getByRole('dialog')
    await expect(dialog.getByTestId('send-done')).toHaveText('Not before marketing is resumed')
    await page.waitForTimeout(400)
    await page.screenshot({ path: 'test-results/live/send-question-paused-1440.png' })
  } finally {
    await api(request, '/api/marketingPause.set', token, { workspace_id: WORKSPACE, on: false })
  }
})
