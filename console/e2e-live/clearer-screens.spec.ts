import { expect, test } from '@playwright/test'
import { WORKSPACE, api, openConsole, signIn } from './live'

/**
 * What a person no longer has to know, against a real server (see live.ts): ids are made from names,
 * pages that are of no use here are not offered, a list is made inside the import, and Deliverability
 * counts the workspace's days.
 */

const WIDTHS = [1440, 1728, 390]
const base = `/console/workspace/${WORKSPACE}`
const stamp = Date.now().toString(36)

let token = ''

test.beforeAll(async ({ playwright, baseURL }) => {
  token = await signIn(await playwright.request.newContext({ baseURL }))
})

for (const width of WIDTHS) {
  test(`a new list is made inside the import, at ${width}`, async ({ page, request }) => {
    const name = `Upload ${width} ${stamp}`
    await page.setViewportSize({ width, height: 1200 })
    await openConsole(page, token, `${base}/contacts/import/new`)
    await page.getByRole('button', { name: 'Make a new list' }).click()
    await page.getByRole('textbox', { name: 'Name of the new list' }).fill(name)
    await page.screenshot({ path: `test-results/live/import-new-list-${width}.png` })
    await page.getByRole('button', { name: 'Make list' }).click()
    await expect(page.getByTestId('list-select')).toContainText(name)
    await page.screenshot({ path: `test-results/live/import-list-made-${width}.png` })

    const { lists } = await api<{ lists: { id: string; name: string; is_public: boolean; is_double_optin: boolean }[] }>(
      request,
      `/api/lists.list?workspace_id=${WORKSPACE}`,
      token
    )
    expect(lists.find((list) => list.name === name)).toMatchObject({ is_public: false, is_double_optin: false })
    const wide = await page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth)
    expect(wide).toBe(0)
  })
}

test('two lists and two templates may carry the same name: nobody is asked for an id', async ({ page, request }) => {
  const name = `Same name ${stamp}`
  await openConsole(page, token, `${base}/lists`)
  for (let i = 0; i < 2; i++) {
    await page.getByRole('button', { name: 'Create List' }).first().click()
    const drawer = page.getByRole('dialog')
    await expect(drawer.getByText('List ID')).toHaveCount(0)
    await drawer.getByPlaceholder('Enter list name').fill(name)
    if (i === 0) await page.screenshot({ path: 'test-results/live/list-form-1440.png' })
    await drawer.getByRole('button', { name: 'Create' }).click()
    await expect(drawer).toBeHidden()
  }
  const { lists } = await api<{ lists: { id: string; name: string }[] }>(
    request,
    `/api/lists.list?workspace_id=${WORKSPACE}`,
    token
  )
  expect(new Set(lists.filter((list) => list.name === name).map((list) => list.id)).size).toBe(2)

  await openConsole(page, token, `${base}/templates`)
  for (let i = 0; i < 2; i++) {
    await page.getByRole('button', { name: 'Create Template' }).first().click()
    await page.getByPlaceholder('i.e: Welcome Email').fill(name)
    await page.getByRole('combobox', { name: /Category/ }).click()
    await page.locator('.ant-select-item-option-content').filter({ hasText: 'Marketing' }).click()
    await page.getByPlaceholder('Templating markup allowed').first().fill('Hello')
    await page.getByPlaceholder('Templating markup allowed').nth(1).fill('A first line')
    if (i === 0) await page.screenshot({ path: 'test-results/live/template-form-1440.png' })
    await page.getByRole('button', { name: 'Next' }).click()
    await page.getByRole('button', { name: 'Save', exact: true }).click()
    await expect(page.getByPlaceholder('i.e: Welcome Email')).toBeHidden()
  }
  const { templates } = await api<{ templates: { id: string; name: string }[] }>(
    request,
    `/api/templates.list?workspace_id=${WORKSPACE}`,
    token
  )
  const ids = templates.filter((template) => template.name === name).map((template) => template.id)
  const [first, second] = ids.sort()
  expect(first).toMatch(/^same-name-[a-z0-9-]+$/)
  expect(second).toBe(`${first}-2`)
})

test('pages that are of no use here are not offered, and old addresses still arrive', async ({ page }) => {
  await openConsole(page, token, `${base}/analytics`)
  await expect(page).toHaveURL(new RegExp(`${base}/?$`))
  await page.goto(`${base}/debug-segment`)
  await expect(page).toHaveURL(new RegExp(`${base}/?$`))

  await page.goto(`${base}/logs`)
  await expect(page.getByRole('tab').first()).toBeVisible()
  await expect(page.getByRole('tab', { name: /audit/i })).toHaveCount(0)
  await page.getByText('Content', { exact: true }).click()
  await expect(page.getByText('Templates', { exact: true }).first()).toBeVisible()
  await expect(page.getByText('File Manager')).toHaveCount(0)

  await page.goto(`${base}/settings/team`)
  await expect(page.getByRole('menuitem', { name: 'Danger Zone' })).toBeVisible()
  await expect(page.getByRole('menuitem', { name: 'Audit logs' })).toHaveCount(0)
  await expect(page.getByRole('menuitem', { name: 'Licence' })).toHaveCount(0)
  // The code stays: the address opens it
  await page.goto(`${base}/settings/licence`)
  await expect(page.getByRole('menuitem', { name: 'Licence' })).toBeVisible()
})

test('Deliverability asks the server for the days of the workspace', async ({ page }) => {
  const asked = page.waitForResponse((response) => response.url().includes('/api/deliverability.dailyStats'))
  await openConsole(page, token, `${base}/deliverability`)
  const answer = await asked
  expect(answer.ok()).toBe(true)
  const query = new URL(answer.url()).searchParams
  expect(query.get('timezone')).toBe('Australia/Brisbane')
  expect(query.get('to')).toBe(new Intl.DateTimeFormat('en-CA', { timeZone: 'Australia/Brisbane' }).format(new Date()))
  await expect(page.getByText('(UTC)')).toHaveCount(0)
})
