import path from 'node:path'
import fs from 'node:fs'
import type { Page, Route } from '@playwright/test'
import { test, expect } from '../fixtures/auth'
import { mockUser, mockUserMeResponse, mockWorkspace, mockWorkspaceMembers } from '../fixtures/mock-data'
import { waitForLoading } from '../fixtures/test-utils'
import { poll, feedRows, feedRow } from '../../src/components/import_validation/job/jobFixtures'
import { jobPoll, runningCheck, sampleRows, row } from '../../src/components/import_validation/checkFixtures'

// The checker's seven numbers under Advanced, the two notices of the validator's status, and the time a row that waits is
// asked again. The API is answered by the spec (as everywhere in e2e/); the pictures go to shots/ in the root of the checkout.
const WORKSPACE_ID = 'test-workspace'
const SHOTS = path.resolve(process.cwd(), '..', 'shots')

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
    microsoft_mail_server: {
      hotmail: true,
      others: true,
      special_answer_exists: true,
      special_answer_on_since: '2026-12-10T08:00:00Z',
      ask_again_hours: 16
    }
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

const NOTICES = {
  special_answer: {
    state: 'unconfirmed',
    since: '2026-12-13T07:40:00Z',
    text: "The made-up control at outlook.com got no good answer again after the lane's rest"
  },
  hotmail_answer: {
    state: 'unconfirmed',
    since: '2026-12-13T08:05:00Z',
    text: 'A made-up address at hotmail.com was taken three times in a row'
  }
}

const json = (body: unknown) => ({ status: 200, contentType: 'application/json', body: JSON.stringify(body) })

/** The page with the integration stored, the status answered, and the signed-in user an owner. */
async function arrange(page: Page, status: Record<string, unknown> = STATUS) {
  const workspace = { ...mockWorkspace, integrations: [INTEGRATION] }
  const members = { members: mockWorkspaceMembers.members.map((member) => ({ ...member, user_id: mockUser.id })) }
  await page.route('**/api/workspaces.get*', (route: Route) => route.fulfill(json({ workspace })))
  await page.route('**/api/workspaces.members*', (route: Route) => route.fulfill(json(members)))
  await page.route('**/api/user.me*', (route: Route) => route.fulfill(json({ ...mockUserMeResponse, workspaces: [workspace] })))
  await page.route('**/api/emailValidation.status*', (route: Route) => route.fulfill(json(status)))
}

async function openForm(page: Page) {
  await page.goto(`/console/workspace/${WORKSPACE_ID}/settings/integrations`)
  await waitForLoading(page)
  await page.getByRole('button', { name: /^Edit( Email validation)?$/ }).first().click()
  const drawer = page.getByRole('dialog', { name: 'Edit email validation integration' })
  await expect(drawer).toBeVisible()
  return drawer
}

const VIEWPORTS = [
  { width: 1440, height: 1000 },
  { width: 390, height: 844 }
]

test.describe('Email validation: ask again, two notices, the time of a retry', () => {
  test.beforeAll(() => fs.mkdirSync(SHOTS, { recursive: true }))

  for (const viewport of VIEWPORTS) {
    test(`Advanced open with all the numbers at ${viewport.width}`, async ({ authenticatedPage: page }) => {
      await arrange(page)
      await page.setViewportSize(viewport)
      const drawer = await openForm(page)
      await drawer.getByTestId('mail-server-advanced').click()
      const group = drawer.getByTestId('mail-server-rest')
      await expect(group).toBeVisible()

      // The new number sits right after the second try, one under the other, on the same left edge.
      const labels = [
        'First rest, in hours',
        'Longest rest, in hours',
        'Second try after, in hours',
        'Ask a person again after a "no such mailbox", in hours',
        'Rest after this many refusals in a row',
        'Checks between two tests with an invented address'
      ]
      const boxes = []
      for (const label of labels) boxes.push((await drawer.getByLabel(label).boundingBox())!)
      const drawerBox = (await page.locator('.ant-drawer-body').boundingBox())!
      for (let i = 0; i < boxes.length; i++) {
        expect(boxes[i].x).toBeCloseTo(boxes[0].x, 0)
        expect(boxes[i].x + boxes[i].width).toBeLessThanOrEqual(drawerBox.x + drawerBox.width)
        if (i > 0) expect(boxes[i].y).toBeGreaterThan(boxes[i - 1].y + boxes[i - 1].height)
      }
      await expect(drawer.getByLabel('Ask a person again after a "no such mailbox", in hours')).toHaveValue('16')
      await expect(
        drawer.getByText('Nobody is left out after one such answer. They are asked once more after this time.')
      ).toBeVisible()

      const overflow = await page.evaluate(() => {
        const body = document.querySelector('.ant-drawer-body') as HTMLElement
        return document.documentElement.scrollWidth - document.documentElement.clientWidth + (body.scrollWidth - body.clientWidth)
      })
      expect(overflow).toBeLessThanOrEqual(0)

      await group.scrollIntoViewIfNeeded()
      await drawer.getByTestId('microsoft-mail-server').screenshot({ path: path.join(SHOTS, `advanced-all-numbers-${viewport.width}.png`) })
    })

    test(`both notices at once at ${viewport.width}`, async ({ authenticatedPage: page }) => {
      await arrange(page, { ...STATUS, ...NOTICES })
      await page.setViewportSize(viewport)
      const drawer = await openForm(page)

      const special = drawer.getByTestId('mail-server-special-unconfirmed')
      const hotmail = drawer.getByTestId('mail-server-hotmail-unconfirmed')
      await expect(special).toBeVisible()
      await expect(hotmail).toBeVisible()
      await expect(special).toContainText("Microsoft's special reply doesn't count for now")
      await expect(hotmail).toContainText('A yes from hotmail.com is not certain for now')
      // The server's words for developers never reach the screen.
      await expect(drawer.getByText('made-up', { exact: false })).toHaveCount(0)
      await drawer.getByTestId('microsoft-mail-server').scrollIntoViewIfNeeded()
      await drawer.getByTestId('microsoft-mail-server').screenshot({ path: path.join(SHOTS, `both-notices-${viewport.width}.png`) })
    })

    test(`a retry row says when it is asked again at ${viewport.width}`, async ({ authenticatedPage: page }) => {
      await arrange(page)
      await page.setViewportSize(viewport)
      const askedAgainAt = new Date(Date.now() + 3 * 60 * 60 * 1000).toISOString()
      const retry = feedRow({
        id: 11,
        email: 'qa+retry1@example.test',
        state: 'retry',
        outcome: 'pending',
        result: undefined,
        checked_at: new Date(Date.now() - 20 * 60 * 1000).toISOString(),
        attempts: 1,
        asked_again_at: askedAgainAt
      })
      await page.route('**/api/emailValidation.job?*', (route: Route) => route.fulfill(json(poll())))
      await page.route('**/api/emailValidation.feed*', (route: Route) => route.fulfill(json({ feed: [retry, ...feedRows()] })))
      await page.goto(`/console/workspace/${WORKSPACE_ID}/contacts/import/jobs/job-1`)
      const feed = page.getByTestId('live-feed')
      await expect(feed).toBeVisible()
      await expect(feed.getByText(/Asked again about /)).toBeVisible()
      await feed.scrollIntoViewIfNeeded()
      await page.screenshot({ path: path.join(SHOTS, `retry-row-feed-${viewport.width}.png`) })

      // The rows of a check say the same under their reason.
      const waiting = row({ id: 8, row: 8, email: 'qa+retry0008@example.test', state: 'retry', outcome: 'pending', result: undefined, attempts: 1, asked_again_at: askedAgainAt })
      await page.route('**/api/emailValidation.job?*', (route: Route) => route.fulfill(json(jobPoll({}, runningCheck()))))
      await page.route('**/api/emailValidation.jobRows*', (route: Route) =>
        route.fulfill(json({ rows: [...sampleRows().slice(0, 3), waiting], next_after_id: 8 }))
      )
      await page.goto(`/console/workspace/${WORKSPACE_ID}/contacts/import/check?job=check-run`)
      await page.getByTestId('show-results').click()
      await expect(page.getByText(/Asked again about /)).toBeVisible()
      await page.getByTestId('check-results').scrollIntoViewIfNeeded()
      await page.screenshot({ path: path.join(SHOTS, `retry-row-check-${viewport.width}.png`) })
    })
  }
})
