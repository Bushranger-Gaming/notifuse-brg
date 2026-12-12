import { expect, test, type APIRequestContext } from '@playwright/test'
import { WORKSPACE, api, openConsole, signIn } from './live'

/**
 * The Health column of Settings, Integrations, against a real server (see live.ts): real
 * transactional emails go to a provider that cannot be reached, and the page says so. The
 * address is made up and nothing can leave: the provider's port is closed.
 */

const BROKEN = 'QA unreachable'
const MAIL = { id: 'qa_health', template: 'qa-health-mail' }

interface LiveWorkspace {
  name: string
  settings: Record<string, unknown>
  integrations: { id: string; name: string }[]
}

let token = ''
const workspaceOf = async (request: APIRequestContext) =>
  (await api<{ workspace: LiveWorkspace }>(request, `/api/workspaces.get?id=${WORKSPACE}`, token)).workspace

const useForTransactional = async (request: APIRequestContext, id: unknown) => {
  const { name, settings } = await workspaceOf(request)
  await api(request, '/api/workspaces.update', token, {
    id: WORKSPACE,
    name,
    settings: { ...settings, transactional_email_provider_id: id }
  })
}

test('says that sends fail, how often and why, and calls nothing OK that has sent nothing', async ({
  page,
  request
}) => {
  token = await signIn(request)
  const auth = { Authorization: `Bearer ${token}` }
  let workspace = await workspaceOf(request)
  if (!workspace.integrations.some((one) => one.name === BROKEN)) {
    await api(request, '/api/workspaces.createIntegration', token, {
      workspace_id: WORKSPACE,
      name: BROKEN,
      type: 'email',
      provider: {
        kind: 'smtp',
        smtp: { host: '127.0.0.1', port: 9, username: '', password: '', use_tls: false },
        rate_limit_per_minute: 60,
        senders: [
          { id: '00000000-0000-4000-8000-00000000beef', email: 'hello@unreachable.example.com', name: 'QA', is_default: true }
        ]
      }
    })
    workspace = await workspaceOf(request)
  }
  const broken = workspace.integrations.find((one) => one.name === BROKEN)!
  // The template and the notification may be there from the run before.
  await request.post('/api/templates.create', {
    headers: auth,
    data: {
      workspace_id: WORKSPACE,
      id: MAIL.template,
      name: 'QA health mail',
      channel: 'email',
      category: 'transactional',
      email: {
        editor_mode: 'code',
        subject: 'QA',
        mjml_source: '<mjml><mj-body><mj-section><mj-column><mj-text>QA</mj-text></mj-column></mj-section></mj-body></mjml>',
        compiled_preview: '<p>QA</p>'
      }
    }
  })
  await request.post('/api/transactional.create', {
    headers: auth,
    data: {
      workspace_id: WORKSPACE,
      notification: { id: MAIL.id, name: 'QA health', channels: { email: { template_id: MAIL.template } } }
    }
  })

  const before = workspace.settings.transactional_email_provider_id
  await useForTransactional(request, broken.id)
  try {
    for (let i = 0; i < 2; i++) {
      const answer = await request.post('/api/transactional.send', {
        headers: auth,
        data: {
          workspace_id: WORKSPACE,
          notification: { id: MAIL.id, contact: { email: 'qa+health@example.test' }, channels: ['email'] }
        }
      })
      expect(answer.ok()).toBe(false)
    }
  } finally {
    await useForTransactional(request, before)
  }

  const { integrations } = await api<{
    integrations: Record<string, { last_sent_at: string | null; errors_last_hour: number | null }>
  }>(request, `/api/workspaces.integrationHealth?workspace_id=${WORKSPACE}`, token)
  expect(integrations[broken.id].errors_last_hour).toBeGreaterThanOrEqual(2)

  await page.setViewportSize({ width: 1440, height: 1100 })
  await openConsole(page, token, `/console/workspace/${WORKSPACE}/settings/integrations`)
  const row = (name: string) => page.locator('tr.ant-table-row').filter({ hasText: name })
  await expect(row(BROKEN).getByTestId('health-errors')).toContainText('Sends are failing')
  await expect(row(BROKEN)).toContainText(`${integrations[broken.id].errors_last_hour} errors in 1 h`)
  await expect(page.getByTestId('email-sending-summary')).toContainText('with an error')

  for (const { id, name } of workspace.integrations) {
    if (integrations[id] && !integrations[id].last_sent_at) {
      await expect(row(name).first()).not.toContainText('last send')
    }
  }
  await page.screenshot({ path: 'test-results/live/health-1440.png' })

  await row(BROKEN).getByRole('button', { name: /^Edit/ }).click()
  const facts = page.getByTestId('drawer-section-sending')
  await expect(facts).toContainText('connection refused')
  await expect(facts).toContainText('Emails waiting')
  await facts.scrollIntoViewIfNeeded()
  await page.waitForTimeout(400)
  await page.screenshot({ path: 'test-results/live/health-drawer-1440.png' })
})
