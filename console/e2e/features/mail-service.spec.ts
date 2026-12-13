import { test, expect } from '../fixtures/auth'
import { mockWorkspace, mockUserMeResponse } from '../fixtures/mock-data'
import type { Locator, Page } from '@playwright/test'
import { mkdirSync } from 'node:fs'
import { resolve } from 'node:path'

// Settings, Integrations: the mail service of an SMTP integration, and the question that comes
// when a switched-on integration changes it. Screenshots go to SHOTS_DIR (the worktree's shots/
// by default), one per state and width.
const SHOTS = resolve(process.env.SHOTS_DIR ?? '../shots')
const WORKSPACE_ID = 'test-workspace'
const WIDTHS = [1440, 390]

const smtp = (id: string, name: string, provider: Record<string, unknown> = {}) => ({
  id,
  name,
  type: 'email',
  email_provider: {
    kind: 'smtp',
    smtp: { host: 'smtp.relay.example.com', port: 587, use_tls: true, auth_type: 'basic' },
    senders: [{ id: `${id}-s`, email: 'news@example.com', name: 'Acme news', is_default: true }],
    rate_limit_per_minute: 25,
    ...provider
  },
  created_at: '2026-08-01T10:00:00Z',
  updated_at: '2026-08-01T10:00:00Z'
})

const integrations = [
  smtp('int_none', 'Newsletter relay'),
  smtp('int_unione', 'UniOne relay', { platform: 'unione', provider_tracking: 'off' }),
  smtp('int_maileroo', 'Maileroo relay', { platform: 'maileroo' }),
  smtp('int_postal', 'Postal relay', { platform: 'postal' })
]

// Nothing may be wider than the screen: not the page, not the drawer, not the question.
async function expectNoOverflow(page: Page, width: number) {
  const overflow = await page.evaluate((viewport) => {
    const wide: string[] = []
    if (document.documentElement.scrollWidth > viewport) wide.push('page')
    for (const selector of ['.ant-drawer-body', '.ant-drawer-content', '.ant-modal-confirm']) {
      for (const element of Array.from(document.querySelectorAll<HTMLElement>(selector))) {
        if (element.scrollWidth > element.clientWidth + 1) wide.push(`${selector} scrolls sideways`)
        if (element.getBoundingClientRect().right > viewport + 1) wide.push(`${selector} leaves the screen`)
      }
    }
    // Every piece of text of the open drawer and question stays inside the screen.
    for (const element of Array.from(
      document.querySelectorAll<HTMLElement>('.ant-drawer-body *, .ant-modal-confirm *')
    )) {
      const box = element.getBoundingClientRect()
      if (box.width > 0 && (box.right > viewport + 1 || box.left < -1)) {
        wide.push(`${element.tagName}.${element.className} ${Math.round(box.left)}..${Math.round(box.right)}`)
        break
      }
    }
    return wide
  }, width)
  expect(overflow).toEqual([])
}

const formItem = (page: Page, label: string): Locator =>
  page.locator('.ant-drawer .ant-form-item').filter({ has: page.locator(`label[title="${label}"]`) })

async function choose(page: Page, label: string, option: string) {
  await formItem(page, label).locator('.ant-select').click()
  await page.locator('.ant-select-item-option').filter({ hasText: new RegExp(`^${option}$`) }).click()
}

// The Mail service field first, then what follows it, in one view.
async function scrollToMailService(page: Page) {
  await formItem(page, 'Mail service').scrollIntoViewIfNeeded()
  await page.locator('.ant-drawer-body').evaluate((body) => {
    const field = Array.from(body.querySelectorAll('label')).find((l) => l.textContent === 'Mail service')
    if (field) body.scrollTop = (field as HTMLElement).offsetTop - 120
  })
}

for (const width of WIDTHS) {
  test.describe(`Mail service at ${width}px`, () => {
    test.use({ viewport: { width, height: 900 } })

    test.beforeAll(() => mkdirSync(SHOTS, { recursive: true }))

    // The page the mocks answer for: this workspace has the four SMTP integrations. Anything
    // that goes to a mail service would show here as a request to somewhere else.
    async function openIntegration(page: Page, name: string) {
      const updates: unknown[] = []
      const outside: string[] = []
      page.on('request', (request) => {
        if (/unione|maileroo|postal/i.test(new URL(request.url()).hostname)) outside.push(request.url())
      })
      // The shared fixture still sets window.API_URL, which the console no longer reads: without
      // API_ENDPOINT every request would go to the dev server itself and the page would sign out.
      await page.route('**/config.js*', (route) =>
        route.fulfill({
          status: 200,
          contentType: 'application/javascript',
          body: `window.API_ENDPOINT = "https://localapi.notifuse.com:4000"; window.ROOT_EMAIL = "test@example.com"; window.IS_INSTALLED = true;`
        })
      )
      // The signed-in user's workspaces and the workspace read both carry the integrations.
      const workspace = { ...mockWorkspace, integrations }
      const json = (body: unknown) => ({
        status: 200,
        contentType: 'application/json',
        body: JSON.stringify(body)
      })
      await page.route('**/api/user.me*', (route) =>
        route.fulfill(json({ ...mockUserMeResponse, workspaces: [workspace] }))
      )
      // The sends read is not what this is about: a server without the route says so.
      await page.route('**/api/workspaces.integrationHealth*', (route) =>
        route.fulfill({
          status: 404,
          contentType: 'application/json',
          body: JSON.stringify({ error: 'Not found' })
        })
      )
      await page.route(/\/api\/workspaces?\.get/, (route) => route.fulfill(json({ workspace })))
      await page.route('**/api/workspaces.updateIntegration*', (route) => {
        updates.push(route.request().postDataJSON())
        return route.fulfill({
          status: 200,
          contentType: 'application/json',
          body: JSON.stringify({ status: 'success' })
        })
      })
      await page.goto(`/console/workspace/${WORKSPACE_ID}/settings/integrations`)
      // A wide screen has a table with an icon button per row, a narrow one a card per integration.
      if (width >= 768) await page.getByRole('button', { name: `Edit ${name}` }).click()
      else await page.getByRole('region', { name }).getByRole('button', { name: 'Edit', exact: true }).click()
      await expect(page.locator('.ant-drawer')).toBeVisible()
      await expect(formItem(page, 'Mail service')).toBeVisible()
      await scrollToMailService(page)
      return { updates, outside }
    }

    for (const [shot, name, label] of [
      ['form-unione', 'UniOne relay', 'UniOne'],
      ['form-maileroo', 'Maileroo relay', 'Maileroo'],
      ['form-postal', 'Postal relay', 'Postal']
    ]) {
      test(`the form with ${label}`, async ({ authenticatedPage: page }) => {
        const { outside } = await openIntegration(page, name)

        await expect(formItem(page, 'Mail service').locator('.ant-select-content')).toHaveText(label)
        const tracking = formItem(page, 'Links and opens tracked by the mail service')
        if (label === 'Postal') await expect(tracking).toHaveCount(0)
        else await expect(tracking).toBeVisible()
        // The sentence about UniOne's support is there with UniOne and only then.
        await expect(page.getByText("This only works after UniOne's support has allowed it")).toHaveCount(
          label === 'UniOne' ? 1 : 0
        )

        await expectNoOverflow(page, width)
        await page.screenshot({ path: `${SHOTS}/${shot}-${width}.png` })
        expect(outside).toEqual([])
      })
    }

    for (const [shot, to, sentence] of [
      ['question-unione', 'UniOne', 'carry our message id in a header'],
      ['question-maileroo', 'Maileroo', 'Nothing starts by itself']
    ]) {
      test(`the question to ${to}`, async ({ authenticatedPage: page }) => {
        const { updates, outside } = await openIntegration(page, 'Newsletter relay')

        await choose(page, 'Mail service', to)
        await page.locator('.ant-drawer-footer').getByRole('button', { name: 'Save' }).click()

        const question = page.locator('.ant-modal-confirm')
        await expect(question.locator('.ant-modal-confirm-title')).toHaveText('Change the mail service?')
        await expect(question.getByText('Newsletter relay', { exact: false })).toBeVisible()
        await expect(question.getByText(sentence, { exact: false })).toBeVisible()
        expect(updates).toEqual([])

        // The question zooms in and the dropdown fades out: shoot when both are done.
        await expect(page.locator('.ant-select-dropdown:not(.ant-select-dropdown-hidden)')).toHaveCount(0)
        await page.waitForFunction(
          () => !document.querySelector('.ant-modal-confirm')?.closest('.ant-modal')?.className.includes('zoom')
        )
        await page.waitForTimeout(500)
        await expectNoOverflow(page, width)
        await page.screenshot({ path: `${SHOTS}/${shot}-${width}.png` })

        // Cancel sends nothing, and the focus goes back to the form.
        await question.getByRole('button', { name: 'Cancel' }).click()
        await expect(question).toHaveCount(0)
        expect(updates).toEqual([])
        await expect(formItem(page, 'Mail service').locator('.ant-select-content')).toHaveText(to)
        await expect
          .poll(() => page.evaluate(() => !!document.activeElement?.closest('.ant-drawer-body form')))
          .toBe(true)

        // Saving after the question sends the request once.
        await page.locator('.ant-drawer-footer').getByRole('button', { name: 'Save' }).click()
        await page.locator('.ant-modal-confirm').getByRole('button', { name: 'Change and save' }).click()
        await expect.poll(() => updates.length).toBe(1)
        expect((updates[0] as { provider: Record<string, unknown> }).provider).toMatchObject({
          platform: to.toLowerCase(),
          provider_tracking: ''
        })
        expect(outside).toEqual([])
      })
    }

    test('while "Change and save" runs the question cannot be closed, then it is saved once', async ({
      authenticatedPage: page
    }) => {
      const { updates } = await openIntegration(page, 'Newsletter relay')
      // The server answers when the test says so. This route is added after the one that answers
      // at once, so it is the one that is asked.
      let answer: () => void = () => {}
      const answered = new Promise<void>((resolve) => (answer = resolve))
      let asked = 0
      await page.route('**/api/workspaces.updateIntegration*', async (route) => {
        asked++
        updates.push(route.request().postDataJSON())
        await answered
        await route.fulfill({
          status: 200,
          contentType: 'application/json',
          body: JSON.stringify({ status: 'success' })
        })
      })

      await choose(page, 'Mail service', 'UniOne')
      await page.locator('.ant-drawer-footer').getByRole('button', { name: 'Save' }).click()
      const question = page.locator('.ant-modal-confirm')
      await question.getByRole('button', { name: 'Change and save' }).click()
      await expect.poll(() => asked).toBe(1)

      // A real browser: the button is disabled, Escape and a click beside the question do nothing.
      await expect(question.getByRole('button', { name: 'Cancel' })).toBeDisabled()
      await expect(question.getByRole('button', { name: 'Close' })).toBeDisabled()
      await page.keyboard.press('Escape')
      await page.mouse.click(5, 5)
      await page.waitForTimeout(600)
      await expect(question).toHaveCount(1)
      expect(asked).toBe(1)

      answer()
      await expect(question).toHaveCount(0)
      expect(asked).toBe(1)
      expect(updates).toHaveLength(1)
    })
  })
}
