import { expect, test } from '@playwright/test'
import { WORKSPACE, api, openConsole, signIn } from './live'

/**
 * The question of an upload whose people are mostly in the CRM already, against a real server (see live.ts):
 * the numbers are the server's dry run's. Nothing is started, and no mailbox is asked.
 */

const stamp = Date.now().toString(36)
// iana.org takes mail, which the free rules ask for; nothing is sent to these
const person = (i: number) => `uos-${stamp}-${i}@iana.org`
const file = (from: number, to: number) =>
  Buffer.from(['email', ...Array.from({ length: to - from }, (_, i) => person(from + i))].join('\n'))

let token = ''

test.beforeAll(async ({ playwright, baseURL }) => {
  const request = await playwright.request.newContext({ baseURL })
  token = await signIn(request)
  const { operations } = await api<{ operations: { error?: string }[] }>(request, '/api/contacts.import', token, {
    workspace_id: WORKSPACE,
    contacts: Array.from({ length: 12 }, (_, i) => ({ email: person(i) }))
  })
  expect(operations.filter((operation) => operation.error)).toEqual([])
})

for (const width of [1440, 1728, 390]) {
  test(`12 of 20 are known: the page asks, whatever was clicked before, at ${width}`, async ({ page }) => {
    await page.setViewportSize({ width, height: 1200 })
    const asked: string[] = []
    page.on('request', (request) => {
      if (!request.url().includes('/api/contacts.import')) return
      const body = request.postDataJSON() as { dry_run?: boolean; existing_contacts?: string }
      asked.push(`${body.dry_run ? 'dry run' : 'IMPORT'} ${body.existing_contacts}`)
    })
    await openConsole(page, token, `/console/workspace/${WORKSPACE}/contacts/import/new`)
    await page.getByTestId('existing-update').click()
    await page.locator('input[type=file]').setInputFiles({ name: 'cold.csv', mimeType: 'text/csv', buffer: file(0, 20) })

    const choice = page.getByTestId('existing-contacts')
    await expect(choice.getByRole('heading')).toHaveText('12 of 20 people are already in the CRM. Update them or skip them?')
    await expect(choice.getByTestId('existing-skip-result')).toHaveText('8 people are left to import.')
    await expect(choice.getByRole('radio', { checked: true })).toHaveCount(0)
    await expect(page.getByRole('button', { name: 'Start import' })).toBeDisabled()
    expect(asked[0]).toBe('dry run skip')
    await page.waitForTimeout(400)
    await page.screenshot({ path: `test-results/live/update-or-skip-${width}.png`, fullPage: true })

    // The answer changes what the server counts; the question stays as it was asked
    await choice.getByTestId('existing-update').click()
    await expect.poll(() => asked).toContain('dry run update')
    await expect(choice.getByRole('heading')).toHaveText('12 of 20 people are already in the CRM. Update them or skip them?')
    await expect(choice.getByRole('radio', { checked: true })).toHaveCount(1)
    expect(await page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth)).toBe(0)
    expect(asked.filter((request) => request.startsWith('IMPORT'))).toEqual([])
  })
}

test('with fewer than half known nothing is asked: they are skipped, as the quiet line says', async ({ page }) => {
  await openConsole(page, token, `/console/workspace/${WORKSPACE}/contacts/import/new`)
  await page.locator('input[type=file]').setInputFiles({ name: 'mostly-new.csv', mimeType: 'text/csv', buffer: file(9, 40) })
  await expect(page.getByText('28 people are new.')).toBeVisible()
  const choice = page.getByTestId('existing-contacts')
  await expect(choice.getByRole('heading')).toHaveText('People already in the CRM')
  await expect(choice.getByRole('radio', { checked: true })).toHaveCount(1)
})
