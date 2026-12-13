import { expect, test } from '@playwright/test'
import { WORKSPACE, api, openConsole, signIn } from './live'

/**
 * Pause all marketing, against a real server (see live.ts): switched on and off on the page, read back
 * from the server, and the red line on every page in between. The workspace is left running.
 */

const base = `/console/workspace/${WORKSPACE}`
const PAGES = ['', '/contacts', '/contacts/import', '/lists', '/broadcasts', '/automations', '/templates', '/logs', '/deliverability', '/settings/team']

let token = ''

const read = (request: Parameters<typeof api>[0]) =>
  api<{ on: boolean; reason: string; by: string }>(request, `/api/marketingPause.get?workspace_id=${WORKSPACE}`, token)

test.describe.configure({ mode: 'serial' })

test.beforeAll(async ({ playwright, baseURL }) => {
  const request = await playwright.request.newContext({ baseURL })
  token = await signIn(request)
  await api(request, '/api/marketingPause.set', token, { workspace_id: WORKSPACE, on: false })
})

test.afterAll(async ({ playwright, baseURL }) => {
  const request = await playwright.request.newContext({ baseURL })
  if (token) await api(request, '/api/marketingPause.set', token, { workspace_id: WORKSPACE, on: false })
})

test('an owner pauses everything, and the server has it', async ({ page, request }) => {
  await page.setViewportSize({ width: 1440, height: 1000 })
  await openConsole(page, token, `${base}/settings/sending-rules`)
  await expect(page.getByTestId('marketing-pause-bar')).toHaveCount(0)
  await page.getByTestId('card-pause-all').getByRole('button', { name: 'Pause all marketing' }).click()
  const dialog = page.getByRole('dialog')
  await dialog.getByRole('textbox').fill('QA: wrong price')
  await page.waitForTimeout(400)
  await page.screenshot({ path: 'test-results/live/pause-ask-1440.png' })
  expect((await read(request)).on).toBe(false)

  await dialog.getByRole('button', { name: 'Pause all marketing' }).click()
  await expect(page.getByTestId('marketing-pause-bar')).toContainText('All marketing is paused.')
  await expect(dialog).toBeHidden()
  await page.screenshot({ path: 'test-results/live/pause-on-rules-1440.png' })
  expect(await read(request)).toMatchObject({ on: true, reason: 'QA: wrong price' })
})

for (const width of [1440, 1728, 390]) {
  test(`the red line stands on every page, at ${width}`, async ({ page }) => {
    test.setTimeout(120_000)
    await page.setViewportSize({ width, height: 900 })
    for (const path of PAGES) {
      await openConsole(page, token, base + path)
      const bar = page.getByTestId('marketing-pause-bar')
      await expect(bar, path).toBeVisible()
      await expect(bar, path).toContainText('QA: wrong price')
      // Right below the fixed header, and still there after scrolling down
      await page.waitForTimeout(600)
      const box = await bar.boundingBox()
      expect(box?.y, path).toBe(64)
      // As wide as the page beside the navigation: it lies above the page, not next to it
      expect(box?.width, path).toBe(width === 390 ? 390 : width - 250)
      // Broadcasts is 12 pixels too wide on a phone with or without the line
      if (path !== '/broadcasts' || width !== 390) expect(await page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth), `${path}, sideways`).toBe(0)
      await page.evaluate(() => window.scrollTo(0, 400))
      expect((await bar.boundingBox())?.y, `${path}, scrolled`).toBe(64)
      await page.evaluate(() => window.scrollTo(0, 0))
      const name = path.replace(/\W+/g, '-') || '-dashboard'
      await page.screenshot({ path: `test-results/live/pause-line${name}-${width}.png` })
    }
  })
}

test('a page that was open already learns of it, and an owner resumes from the line', async ({ page, request }) => {
  await api(request, '/api/marketingPause.set', token, { workspace_id: WORKSPACE, on: false })
  await page.clock.install()
  await openConsole(page, token, `${base}/lists`)
  await expect(page.getByText('Newsletter').first()).toBeVisible()
  await expect(page.getByTestId('marketing-pause-bar')).toHaveCount(0)

  await api(request, '/api/marketingPause.set', token, { workspace_id: WORKSPACE, on: true, reason: 'from elsewhere' })
  await page.clock.fastForward(61_000)
  const bar = page.getByTestId('marketing-pause-bar')
  await expect(bar).toContainText('from elsewhere')

  await bar.getByRole('button', { name: 'Resume' }).click()
  const dialog = page.getByRole('dialog')
  await expect(dialog.getByTestId('pause-all-waiting')).toBeVisible()
  await page.screenshot({ path: 'test-results/live/pause-resume.png' })
  await dialog.getByRole('button', { name: 'Resume marketing' }).click()
  await expect(bar).toHaveCount(0)
  expect((await read(request)).on).toBe(false)
})
