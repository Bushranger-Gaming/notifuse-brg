import { expect, test, type APIRequestContext } from '@playwright/test'
import { WORKSPACE, api, openConsole, signIn } from './live'

/**
 * A change the real server took while the reading afterwards fails (only that one answer is broken, on its way back to
 * the page): the page says it was saved, closes the form and asks for a reload, so nobody saves it a second time.
 */

const NAME = 'Postal'
const RENAMED = 'Postal renamed'
let token = ''

const names = async (request: APIRequestContext) => {
  const { workspace } = await api<{ workspace: { integrations: { id: string; name: string; email_provider?: unknown }[] } }>(
    request,
    `/api/workspaces.get?id=${WORKSPACE}`,
    token
  )
  return workspace.integrations
}

test.beforeAll(async ({ playwright, baseURL }) => {
  const request = await playwright.request.newContext({ baseURL })
  token = await signIn(request)
  await request.dispose()
})

for (const width of [1440, 390]) {
  test(`${width}px: saved, not read again`, async ({ page, request }) => {
    await page.setViewportSize({ width, height: 900 })
    await openConsole(page, token, `/console/workspace/${WORKSPACE}/settings/integrations`)
    await page
      .locator('tr.ant-table-row, [data-testid="email-integration-card"]')
      .filter({ hasText: NAME })
      .getByRole('button', { name: /^Edit/ })
      .first()
      .click()
    const name = page.getByLabel('Integration Name', { exact: true })
    await name.fill(RENAMED)
    let sent = 0
    page.on('request', (one) => {
      if (one.url().includes('/api/workspaces.updateIntegration')) sent++
    })
    await page.route('**/api/workspaces.get?*', (route) => route.abort())
    await page.getByRole('button', { name: 'Save', exact: true }).click()

    await expect(page.getByText("Saved, but the page couldn't be refreshed. Reload it to see the change.")).toBeVisible()
    await page.screenshot({ path: `test-results/live/saved-unread-${width}.png` })
    await expect(page.getByText('Failed to save integration')).toBeHidden()
    await expect(name).toBeHidden()
    expect(sent).toBe(1)
    const stored = (await names(request)).find((one) => one.name === RENAMED)!
    expect(stored).toBeTruthy()

    await api(request, '/api/workspaces.updateIntegration', token, {
      workspace_id: WORKSPACE,
      integration_id: stored.id,
      name: NAME,
      provider: stored.email_provider
    })
  })
}
