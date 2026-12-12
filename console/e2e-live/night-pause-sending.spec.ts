import { expect, test, type APIRequestContext } from '@playwright/test'
import { WORKSPACE, api, signIn } from './live'

/**
 * What the night pause does to real emails, asked of a real server, its queue and its Mailpit (see live.ts), with one flow
 * on "never" and nothing else set: by day the emails of a flow and of a broadcast without a setting of their own go out
 * too; at night only the "never" flow sends, and the others go out when the pause ends.
 */

const MAIL = process.env.QA_MAIL_URL

const post = <T = unknown>(request: APIRequestContext, token: string, path: string, body: Record<string, unknown>) =>
  api<T>(request, path, token, { workspace_id: WORKSPACE, ...body })

/** "HH:MM" in Brisbane, `hours` from now. */
const clock = (hours: number) =>
  new Date(Date.now() + hours * 3_600_000).toLocaleTimeString('en-GB', { timeZone: 'Australia/Brisbane', hour: '2-digit', minute: '2-digit' })

async function template(request: APIRequestContext, token: string, id: string, subject: string, sender: string) {
  const source = '<mjml><mj-body><mj-section><mj-column><mj-text>Hi</mj-text></mj-column></mj-section></mj-body></mjml>'
  await post(request, token, '/api/templates.create', {
    id, name: id, channel: 'email', category: 'marketing',
    email: { editor_mode: 'code', mjml_source: source, subject, compiled_preview: source, sender_id: sender }
  })
}

async function flow(request: APIRequestContext, token: string, list: string, id: string, templateId: string) {
  await post(request, token, '/api/automations.create', {
    automation: {
      id, workspace_id: WORKSPACE, name: id, status: 'draft', list_id: list,
      trigger: { event_kind: 'list.subscribed', list_id: list, frequency: 'once' },
      root_node_id: `${id}-t`,
      nodes: [
        { id: `${id}-t`, automation_id: id, type: 'trigger', config: {}, next_node_id: `${id}-e`, position: { x: 0, y: 0 } },
        { id: `${id}-e`, automation_id: id, type: 'email', config: { template_id: templateId }, position: { x: 0, y: 100 } }
      ],
      stats: { enrolled: 0, completed: 0, exited: 0, failed: 0 }
    }
  })
  await post(request, token, '/api/automations.activate', { automation_id: id })
}

const pauseAt = async (request: APIRequestContext, token: string, pause: Record<string, string>) => {
  const { sending_rules: rules } = await api<{ sending_rules: Record<string, unknown> }>(
    request, `/api/workspaces.getSendingRules?workspace_id=${WORKSPACE}`, token
  )
  await post(request, token, '/api/workspaces.updateSendingRules', {
    sending_rules: { ...rules, night_pause: { time_zone: 'Australia/Brisbane', from: '01:00', to: '08:00', ...pause } }
  })
}

/** Two flows and a broadcast to one person, the first flow on "never"; answers which of their emails arrived. */
async function campaigns(request: APIRequestContext, token: string) {
  const run = Date.now().toString(36)
  const list = `qaday${run}`
  const subjects = { never: `QA day never ${run}`, follow: `QA day follow ${run}`, broadcast: `QA day broadcast ${run}` }
  // Only the flow on "never" has a setting of its own, as after the first start: another one hides the fault this is for
  // (a queue that reads "has no setting" as "is held").
  const { items } = await api<{ items: { type: string; id: string }[] }>(request, `/api/nightPause.list?workspace_id=${WORKSPACE}`, token)
  for (const { type, id } of items) await post(request, token, '/api/nightPause.set', { kind: type, id, mode: 'follow' })

  const { workspace } = await api<{ workspace: { id: string; name: string; settings: Record<string, unknown>; integrations: { id: string; type: string; email_provider?: { senders: { id: string }[] } }[] } }>(
    request, `/api/workspaces.get?id=${WORKSPACE}`, token
  )
  const integration = workspace.integrations.find((one) => one.type === 'email')!
  const sender = integration.email_provider!.senders[0].id
  await api(request, '/api/workspaces.update', token, {
    id: workspace.id, name: workspace.name, settings: { ...workspace.settings, marketing_email_provider_id: integration.id }
  })

  await post(request, token, '/api/lists.create', { id: list, name: list, is_double_optin: false, is_public: false })
  for (const [kind, subject] of Object.entries(subjects)) await template(request, token, `qa${kind}${run}`, subject, sender)
  const flows = [`qafnever${run}`, `qaffollow${run}`]
  await flow(request, token, list, flows[0], `qanever${run}`)
  await flow(request, token, list, flows[1], `qafollow${run}`)
  await post(request, token, '/api/nightPause.set', { kind: 'automation', id: flows[0], mode: 'never' })

  // The address check refuses example.test (no mail server). Nothing leaves the test server: its only provider is the Mailpit.
  const taken = await post<{ rejected?: unknown[] }>(request, token, '/api/contacts.import', {
    contacts: [{ email: `qa+day${run}@yahoo.com` }], subscribe_to_lists: [list]
  })
  expect(taken.rejected ?? []).toEqual([])
  const { broadcast } = await post<{ broadcast: { id: string } }>(request, token, '/api/broadcasts.create', {
    name: `QA day ${run}`, audience: { list, exclude_unsubscribed: true },
    test_settings: { enabled: false, variations: [{ template_id: `qabroadcast${run}` }] }
  })
  await post(request, token, '/api/broadcasts.schedule', { id: broadcast.id, send_now: true })

  return {
    all: Object.values(subjects),
    never: [subjects.never],
    arrived: async () => {
      const { messages } = await api<{ messages: { Subject: string }[] }>(request, `${MAIL}/api/v1/messages?limit=200`)
      return Object.values(subjects).filter((subject) => messages.some((message) => message.Subject === subject))
    },
    /** Nothing of this run goes on sending. */
    stop: async () => {
      for (const id of flows) await post(request, token, '/api/automations.pause', { automation_id: id })
    }
  }
}

const ARRIVE = { timeout: 180_000, intervals: [3000] }
let token = ''

test.describe.configure({ mode: 'serial' })
test.beforeAll(async ({ playwright, baseURL }) => {
  const request = await playwright.request.newContext({ baseURL })
  token = await signIn(request)
  await request.dispose()
})

test('by day a flow and a broadcast without a setting of their own send too', async ({ request }) => {
  test.setTimeout(240_000)
  // Six hours away: it is day now, whenever this runs.
  await pauseAt(request, token, { mode: 'hours', from: clock(6), to: clock(7) })
  const sent = await campaigns(request, token)
  await expect.poll(sent.arrived, { ...ARRIVE, message: 'the three emails arrive' }).toEqual(sent.all)
  await sent.stop()
})

test('at night only the flow on never sends; the others go out when the pause ends', async ({ request }) => {
  test.setTimeout(420_000)
  await pauseAt(request, token, { mode: 'hours', from: clock(-2), to: clock(2) })
  const sent = await campaigns(request, token)
  await expect.poll(sent.arrived, { ...ARRIVE, message: 'the email of the flow on never arrives' }).toEqual(sent.never)
  await new Promise((resolve) => setTimeout(resolve, 60_000))
  expect(await sent.arrived(), 'nobody else a minute later').toEqual(sent.never)
  // The pause ends: one that is two hours over.
  await pauseAt(request, token, { mode: 'hours', from: clock(-4), to: clock(-2) })
  await expect.poll(sent.arrived, { ...ARRIVE, message: 'the two that waited arrive' }).toEqual(sent.all)
  await sent.stop()
  await pauseAt(request, token, { mode: 'hours' })
})
