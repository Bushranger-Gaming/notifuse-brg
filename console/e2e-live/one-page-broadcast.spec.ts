import { expect, test, type Page } from '@playwright/test'
import { WORKSPACE, api, openConsole, signIn } from './live'

/**
 * A broadcast made on one page, against a real server (see live.ts). Nothing is sent: every broadcast
 * made here stays a draft.
 */

const stamp = Date.now().toString(36)
const LIST = `onepage${stamp}`
const LIST_NAME = `One page ${stamp}`

interface Stored {
  id: string
  name: string
  status: string
  audience: { list: string; exclude_unsubscribed: boolean }
  tags?: string[]
  tracking_mode?: string
  test_settings: { enabled: boolean; variations: { template_id: string }[] }
  utm_parameters?: { medium?: string; campaign?: string }
}

let token = ''

test.beforeAll(async ({ playwright, baseURL }) => {
  const request = await playwright.request.newContext({ baseURL })
  token = await signIn(request)
  await api(request, '/api/lists.create', token, { workspace_id: WORKSPACE, id: LIST, name: LIST_NAME, is_double_optin: false, is_public: false })
})

const stored = async (request: Parameters<typeof api>[0], name: string) => {
  const { broadcasts } = await api<{ broadcasts: Stored[] }>(request, `/api/broadcasts.list?workspace_id=${WORKSPACE}&limit=100`, token)
  return broadcasts.find((broadcast) => broadcast.name === name)
}

async function openForm(page: Page) {
  await openConsole(page, token, `/console/workspace/${WORKSPACE}/broadcasts`)
  await page.getByRole('button', { name: 'Create Broadcast' }).first().click()
  return page.getByRole('dialog').filter({ hasText: 'Create a broadcast' })
}

async function fill(page: Page, form: ReturnType<Page['getByRole']>, name: string) {
  await form.getByPlaceholder('E.g. Weekly Newsletter - May 2023').fill(name)
  await form.getByRole('combobox', { name: 'List' }).click()
  await page.locator('.ant-select-item-option-content').filter({ hasText: LIST_NAME }).click()
}

async function chooseTemplate(page: Page, form: ReturnType<Page['getByRole']>) {
  await form.getByPlaceholder('Select template').first().click()
  await page.locator('.ant-list-item').filter({ hasText: 'Friday free spins' }).getByRole('button', { name: 'Select', exact: true }).click()
}

for (const width of [1440, 1728, 390]) {
  test(`a plain broadcast is a name, a list, a template and Save, at ${width}`, async ({ page, request }) => {
    const name = `Plain ${width} ${stamp}`
    await page.setViewportSize({ width, height: 1000 })
    const form = await openForm(page)
    expect(await page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth)).toBe(0)
    await expect(form.getByRole('button', { name: 'Next' })).toHaveCount(0)
    await page.waitForTimeout(400)
    await page.screenshot({ path: `test-results/live/onepage-empty-${width}.png` })
    await fill(page, form, name)
    await chooseTemplate(page, form)
    await page.waitForTimeout(500)
    await page.screenshot({ path: `test-results/live/onepage-filled-${width}.png` })
    await form.getByRole('button', { name: 'Save' }).click()
    await expect(form).toBeHidden()
    expect(await stored(request, name)).toMatchObject({
      status: 'draft',
      audience: { list: LIST, exclude_unsubscribed: true },
      test_settings: { enabled: false, variations: [{ template_id: 'friday-spins' }] },
      utm_parameters: { medium: 'email', campaign: `plain_${width}_${stamp}` }
    })
  })
}

test('the extra options open, say in one line what is set, and are saved', async ({ page, request }) => {
  const name = `Options ${stamp}`
  await page.setViewportSize({ width: 1440, height: 1000 })
  const form = await openForm(page)
  await fill(page, form, name)
  await chooseTemplate(page, form)
  await form.getByRole('button', { name: /More options/ }).click()
  await form.getByRole('checkbox', { name: /Don't track opens and clicks/ }).check()
  await page.waitForTimeout(500)
  await page.screenshot({ path: 'test-results/live/onepage-options-1440.png' })
  await form.getByRole('button', { name: /More options/ }).click()
  await expect(form.getByRole('button', { name: /More options/ })).toContainText('No tracking')
  await page.waitForTimeout(400)
  await page.screenshot({ path: 'test-results/live/onepage-summary-1440.png' })
  await form.getByRole('button', { name: 'Save' }).click()
  await expect(form).toBeHidden()
  expect(await stored(request, name)).toMatchObject({ status: 'draft', tracking_mode: 'no_tracking' })
})

test('a save that cannot be made goes to the first wrong field', async ({ page }) => {
  await page.setViewportSize({ width: 1440, height: 700 })
  const form = await openForm(page)
  await form.getByRole('button', { name: /More options/ }).click()
  // Down at the end of the page, with the name and the list far above
  await form.getByText('Exclude unsubscribed recipients').scrollIntoViewIfNeeded()
  await form.getByRole('button', { name: 'Save' }).click()
  const nameField = form.getByPlaceholder('E.g. Weekly Newsletter - May 2023')
  await expect(nameField).toBeInViewport()
  await expect(nameField).toBeFocused()
  await expect(form.getByText('Please enter a broadcast name')).toBeVisible()
})
