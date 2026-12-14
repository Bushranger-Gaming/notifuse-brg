import path from 'node:path'
import fs from 'node:fs'
import type { Page, Route } from '@playwright/test'
import { test, expect } from '../fixtures/auth'
import { mockUserMeResponse, mockWorkspace } from '../fixtures/mock-data'
import { waitForLoading } from '../fixtures/test-utils'

// The checker's numbers on the settings form of the email validation integration: the checks a minute in all, and the
// group "When Microsoft stops answering" under Advanced of the Microsoft mail server part. The API is answered by the
// spec (as everywhere in e2e/); the pictures go to .shots/ in the root of the checkout.
const WORKSPACE_ID = 'test-workspace'
const SHOTS = path.resolve(process.cwd(), '..', '.shots')

const INTEGRATION = {
  id: 'int_ev_1',
  name: 'Email validation',
  type: 'email_validation',
  email_validation_settings: {
    provider: 'reacher',
    endpoint_url: 'https://validator.example.test',
    enabled: true,
    pace_per_minute: 4,
    daily_cap: 5000,
    unknown_retry_minutes: 30,
    typo_suggestions: true,
    disposable_check: true,
    groups: { microsoft: { method: 'browser' } },
    microsoft_mail_server: { hotmail: true, others: true, special_answer_exists: true }
  },
  created_at: '2026-12-01T10:00:00Z',
  updated_at: '2026-12-01T10:00:00Z'
}

const STATUS = {
  configured: true,
  on: true,
  dnsbl: [],
  probes_today: 0,
  daily_capacity: 5000,
  pace_per_minute: 4,
  daily_cap: null,
  timezone: 'UTC',
  waiting_by_group: { microsoft: 12 },
  microsoft_lane: { stopped: false }
}

const json = (body: unknown) => ({ status: 200, contentType: 'application/json', body: JSON.stringify(body) })

/** The page with the integration stored, the status answered, and every save of it kept. */
async function arrange(page: Page, integration: typeof INTEGRATION = INTEGRATION) {
  const saves: Record<string, unknown>[] = []
  const workspace = { ...mockWorkspace, integrations: [integration] }
  await page.route('**/api/workspace.get*', (route: Route) => route.fulfill(json({ workspace })))
  await page.route('**/api/user.me*', (route: Route) => route.fulfill(json({ ...mockUserMeResponse, workspaces: [workspace] })))
  await page.route('**/api/emailValidation.status*', (route: Route) => route.fulfill(json(STATUS)))
  await page.route('**/api/workspaces.updateIntegration*', async (route: Route) => {
    saves.push(route.request().postDataJSON() as Record<string, unknown>)
    await route.fulfill(json({ integration }))
  })
  return saves
}

/** The settings page, the drawer of the integration open, and the Advanced of the mail server part open. */
async function openAdvanced(page: Page) {
  await page.goto(`/console/workspace/${WORKSPACE_ID}/settings/integrations`)
  await waitForLoading(page)
  // The table has an icon button named after the integration; on a phone each integration is a card with an Edit button.
  await page.getByRole('button', { name: /^Edit( Email validation)?$/ }).first().click()
  const drawer = page.getByRole('dialog', { name: 'Edit email validation integration' })
  await expect(drawer).toBeVisible()
  const advanced = drawer.getByTestId('mail-server-advanced')
  await expect(advanced).toBeVisible()
  await advanced.click()
  await expect(drawer.getByTestId('mail-server-rest')).toBeVisible()
  return drawer
}

const sentSettings = (saves: Record<string, unknown>[]) =>
  saves[saves.length - 1]?.email_validation_settings as Record<string, unknown> | undefined

test.describe('Email validation: the checker numbers', () => {
  test.beforeAll(() => fs.mkdirSync(SHOTS, { recursive: true }))

  for (const viewport of [
    { width: 1440, height: 1000 },
    { width: 390, height: 844 }
  ]) {
    test(`the form with Advanced open at ${viewport.width}`, async ({ authenticatedPage: page }) => {
      await arrange(page)
      await page.setViewportSize(viewport)
      const drawer = await openAdvanced(page)

      // The new field is where the old pace was, with the words of its design.
      await expect(drawer.getByLabel('Checks a minute in all')).toHaveValue('4')
      await expect(drawer.getByLabel('Pace per minute')).toHaveCount(0)
      await expect(
        drawer.getByText("All providers together, Gmail included. 4 for each checker server; with more than one, 4 times their number. Microsoft's web page has its own pace. 1 to 16")
      ).toBeVisible()
      await expect(drawer.getByText('All mail servers together get at most 4 checks a minute, Gmail included.')).toBeVisible()
      const group = drawer.getByRole('group', { name: 'When Microsoft stops answering' })
      await expect(group).toBeVisible()

      // Nothing overflows sideways, in the page or in the drawer.
      const overflow = await page.evaluate(() => {
        const body = document.querySelector('.ant-drawer-body') as HTMLElement
        return {
          page: document.documentElement.scrollWidth - document.documentElement.clientWidth,
          drawer: body.scrollWidth - body.clientWidth
        }
      })
      expect(overflow.page).toBeLessThanOrEqual(0)
      expect(overflow.drawer).toBeLessThanOrEqual(0)

      // The fields stack: one under the other, on the same left edge, each inside the drawer.
      const labels = [
        'First rest, in hours',
        'Longest rest, in hours',
        'Second try after, in hours',
        'Ask a person again after a "no such mailbox", in hours',
        'Rest after this many refusals in a row',
        'Checks between two tests with an invented address'
      ]
      const boxes = []
      for (const label of labels) {
        const box = await drawer.getByLabel(label).boundingBox()
        expect(box).not.toBeNull()
        boxes.push(box!)
      }
      const drawerBox = (await page.locator('.ant-drawer-body').boundingBox())!
      for (let i = 0; i < boxes.length; i++) {
        expect(boxes[i].x).toBeCloseTo(boxes[0].x, 0)
        expect(boxes[i].x + boxes[i].width).toBeLessThanOrEqual(drawerBox.x + drawerBox.width)
        if (i > 0) expect(boxes[i].y).toBeGreaterThan(boxes[i - 1].y + boxes[i - 1].height)
      }

      // 8 px between a label and its field, as the Daily cap above has it.
      const gap = (label: string) =>
        page.evaluate((text) => {
          const element = Array.from(document.querySelectorAll('.ant-drawer-body label')).find((l) => l.textContent === text)!
          const input = document.getElementById(element.getAttribute('for')!)!
          const wrapper = input.closest('.ant-input-number') as HTMLElement
          return Math.round(wrapper.getBoundingClientRect().top - element.getBoundingClientRect().bottom)
        }, label)
      expect(await gap('First rest, in hours')).toBe(8)
      expect(await gap('Checks between two tests with an invented address')).toBe(8)
      expect(await gap('Daily cap')).toBe(8)

      await group.scrollIntoViewIfNeeded()
      await page.screenshot({ path: path.join(SHOTS, `check-numbers-${viewport.width}-form.png`) })
      await drawer.getByTestId('microsoft-mail-server').screenshot({
        path: path.join(SHOTS, `check-numbers-${viewport.width}-part.png`)
      })
    })
  }

  test('a wrong number stops Save, opens Advanced on its field and gives it the focus', async ({ authenticatedPage: page }) => {
    const saves = await arrange(page)
    await page.setViewportSize({ width: 1440, height: 1000 })
    const drawer = await openAdvanced(page)

    // Longest rest below the first rest: the longest is the one in error, at once.
    await drawer.getByLabel('First rest, in hours').fill('30')
    await drawer.getByLabel('Longest rest, in hours').fill('20')
    await expect(drawer.getByText('Enter a whole number from 30 to 168')).toBeVisible()
    await page.screenshot({ path: path.join(SHOTS, 'check-numbers-1440-error.png') })

    // Closed again, a refused Save opens it on the field.
    await drawer.getByTestId('mail-server-advanced').click()
    await expect(drawer.getByTestId('mail-server-rest')).toBeHidden()
    await page.getByRole('button', { name: 'Save' }).click()
    await expect(drawer.getByTestId('mail-server-advanced')).toHaveAttribute('aria-expanded', 'true')
    await expect(drawer.getByLabel('Longest rest, in hours')).toBeFocused()
    expect(saves).toHaveLength(0)
  })

  test('sends only what changed: one number and the five whole, nothing at all when opened and saved', async ({
    authenticatedPage: page
  }) => {
    const saves = await arrange(page)
    await page.setViewportSize({ width: 1440, height: 1000 })
    let drawer = await openAdvanced(page)

    await page.getByRole('button', { name: 'Save' }).click()
    await expect.poll(() => saves.length).toBe(1)
    const untouched = sentSettings(saves)!
    for (const key of ['mail_lane_per_minute', 'microsoft_mail_server']) expect(untouched).not.toHaveProperty(key)
    expect(untouched.pace_per_minute).toBe(4)

    drawer = await openAdvanced(page)
    await drawer.getByLabel('Rest after this many refusals in a row').fill('8')
    await drawer.getByLabel('Checks a minute in all').fill('2')
    await page.getByRole('button', { name: 'Save' }).click()
    await expect.poll(() => saves.length).toBe(2)
    const changed = sentSettings(saves)!
    expect(changed.mail_lane_per_minute).toBe(2)
    expect(changed.microsoft_mail_server).toEqual({
      hotmail: true,
      others: true,
      special_answer_exists: true,
      special_answer_text: '',
      checks_per_minute: 2,
      refusals_in_a_row: 8
    })
  })
})
