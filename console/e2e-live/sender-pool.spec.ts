import { expect, test, type APIRequestContext, type Page } from '@playwright/test'
import { WORKSPACE, api, openConsole, signIn } from './live'

/**
 * The Microsoft choice of a sender pool in a flow's email step, against a real server (see
 * live.ts): picked on the page, saved, and read back from the flow the server stores. The flow
 * stays a draft, so nothing is ever sent. The screenshots are compared with the Figma frames
 * 81:3793 and 81:3855.
 */

// A deleted flow keeps its id, so each run makes a flow of its own and deletes it at the end.
const FLOW = `qa-pool-${Date.now()}`
const NAME = `QA sender pool ${FLOW}`
const LIST = 'qapoollist'
const TEMPLATE = 'qa-pool-mail'

interface PoolMember {
  sender_id: string
  weight: number
  only_groups?: string[]
  except_groups?: string[]
}

let token = ''
let senders: string[] = []

const storedPool = async (request: APIRequestContext): Promise<PoolMember[]> => {
  const { automation } = await api<{
    automation: { nodes: { type: string; config: { sender_pool?: { senders: PoolMember[] } } }[] }
  }>(request, `/api/automations.get?workspace_id=${WORKSPACE}&automation_id=${FLOW}`, token)
  return automation.nodes.find((node) => node.type === 'email')!.config.sender_pool!.senders
}

const flowWith = (members: PoolMember[]) => ({
  workspace_id: WORKSPACE,
  automation: {
    id: FLOW,
    workspace_id: WORKSPACE,
    name: NAME,
    status: 'draft',
    list_id: LIST,
    trigger: { event_kind: 'list.subscribed', list_id: LIST, frequency: 'once' },
    root_node_id: 'qa-pool-trigger',
    nodes: [
      {
        id: 'qa-pool-trigger',
        automation_id: FLOW,
        type: 'trigger',
        config: {},
        next_node_id: 'qa-pool-email',
        position: { x: 0, y: 0 }
      },
      {
        id: 'qa-pool-email',
        automation_id: FLOW,
        type: 'email',
        config: { template_id: TEMPLATE, sender_pool: { mode: 'sequential', senders: members } },
        position: { x: 0, y: 140 }
      }
    ],
    stats: { enrolled: 0, completed: 0, exited: 0, failed: 0 }
  }
})

/** Opens the flow and its email step. */
async function openStep(page: Page) {
  await openConsole(page, token, `/console/workspace/${WORKSPACE}/automations`)
  await page
    .locator('tr.ant-table-row')
    .filter({ hasText: NAME })
    .getByRole('button', { name: 'Edit automation' })
    .click()
  await page.locator('.react-flow__node').nth(1).click()
  await expect(page.getByRole('radio', { name: 'Sender pool' })).toBeChecked()
}

const pick = async (page: Page, row: number, option: string) => {
  await page.getByRole('combobox', { name: /^Providers .* sends to$/ }).nth(row).click()
  await page
    .locator('.ant-select-dropdown:visible .ant-select-item-option')
    .filter({ hasText: option })
    .click()
  // The list closes with an animation, and the next one must not be mistaken for it.
  await expect(page.locator('.ant-select-dropdown:visible')).toHaveCount(0)
}

test.beforeAll(async ({ playwright, baseURL }) => {
  const request = await playwright.request.newContext({ baseURL })
  token = await signIn(request)
  const { workspace } = await api<{
    workspace: {
      name: string
      settings: Record<string, unknown>
      integrations: { id: string; email_provider?: { senders: { id: string }[] } }[]
    }
  }>(request, `/api/workspaces.get?id=${WORKSPACE}`, token)
  senders = workspace.integrations.flatMap((one) => one.email_provider?.senders ?? []).map((one) => one.id)
  expect(senders.length).toBeGreaterThanOrEqual(2)

  // A pool needs a marketing provider, which a fresh test workspace does not name.
  if (!workspace.settings.marketing_email_provider_id) {
    const provider = workspace.integrations.find((one) => one.email_provider)!
    await api(request, '/api/workspaces.update', token, {
      id: WORKSPACE,
      name: workspace.name,
      settings: { ...workspace.settings, marketing_email_provider_id: provider.id }
    })
  }

  // The list and the template may be there from the run before.
  const auth = { Authorization: `Bearer ${token}` }
  await request.post('/api/lists.create', {
    headers: auth,
    data: { workspace_id: WORKSPACE, id: LIST, name: 'QA pool', is_double_optin: false, is_public: false }
  })
  await request.post('/api/templates.create', {
    headers: auth,
    data: {
      workspace_id: WORKSPACE,
      id: TEMPLATE,
      name: 'QA pool mail',
      channel: 'email',
      category: 'marketing',
      email: {
        editor_mode: 'code',
        subject: 'QA',
        mjml_source: '<mjml><mj-body><mj-section><mj-column><mj-text>QA</mj-text></mj-column></mj-section></mj-body></mjml>',
        compiled_preview: '<p>QA</p>'
      }
    }
  })
  await api(
    request,
    '/api/automations.create',
    token,
    flowWith([
      { sender_id: senders[0], weight: 50 },
      { sender_id: senders[1], weight: 50, only_groups: ['gmail', 'yahoo'] }
    ])
  )
  await request.dispose()
})

test.afterAll(async ({ playwright, baseURL }) => {
  const request = await playwright.request.newContext({ baseURL })
  await request.post('/api/automations.delete', {
    headers: { Authorization: `Bearer ${token}` },
    data: { workspace_id: WORKSPACE, automation_id: FLOW }
  })
  await request.dispose()
})

test('keeps each sender to Microsoft or away from it, and the server stores it', async ({ page, request }) => {
  await page.setViewportSize({ width: 1440, height: 1100 })
  await openStep(page)
  const choices = page.getByRole('combobox', { name: /^Providers .* sends to$/ })
  await expect(choices).toHaveCount(2)
  const panel = page.locator('.ant-form-item').filter({ has: page.getByRole('radio', { name: 'Sender pool' }) })
  await expect(panel).toContainText('Only Gmail, Yahoo')

  await pick(page, 0, 'Not Microsoft')
  await pick(page, 1, 'Not Microsoft')
  await expect(page.getByTestId('pool-no-microsoft')).toBeVisible()
  await page.waitForTimeout(400)
  await panel.screenshot({ path: 'test-results/live/pool-warning.png' })

  await pick(page, 1, 'Only Microsoft')
  await expect(page.getByTestId('pool-no-microsoft')).toHaveCount(0)
  await page.waitForTimeout(400)
  await panel.screenshot({ path: 'test-results/live/pool-rows.png' })
  await page.screenshot({ path: 'test-results/live/pool-1440.png' })

  await page.getByRole('button', { name: 'Save Changes' }).click()
  await expect(page.getByRole('button', { name: 'Save Changes' })).toBeHidden()
  expect(await storedPool(request)).toEqual([
    { sender_id: senders[0], weight: 50, except_groups: ['microsoft'] },
    { sender_id: senders[1], weight: 50, only_groups: ['microsoft'] }
  ])

  await openStep(page)
  await pick(page, 0, 'All providers')
  await page.getByRole('button', { name: 'Save Changes' }).click()
  await expect(page.getByRole('button', { name: 'Save Changes' })).toBeHidden()
  expect((await storedPool(request))[0]).toEqual({ sender_id: senders[0], weight: 50 })
})
