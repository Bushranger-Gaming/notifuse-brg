import { expect, test } from '@playwright/test'
import { WORKSPACE, api, openConsole, signIn } from './live'

/** A warm-up held by hand, against a real server: the sender's drawer says that the limit stays. */

const DOMAIN = 'off.example.com'
interface Held {
  domain: string
  tomorrows_cap_if_clean: number
  tomorrows_cap_if_bad: number
  tomorrows_cap_without_hold?: number
}
let token = ''

test.beforeAll(async ({ playwright, baseURL }) => {
  const request = await playwright.request.newContext({ baseURL })
  token = await signIn(request)
  await request.dispose()
})

for (const width of [1440, 390]) {
  for (const hold of [true, false]) {
    test(`${width}px, ${hold ? 'held' : 'not held'}: the drawer says what the server answers`, async ({ page, request }) => {
      await api(request, '/api/senderDomains.update', token, {
        workspace_id: WORKSPACE,
        domain: DOMAIN,
        daily_cap: 2000,
        warmup_enabled: true,
        warmup_start_cap: 1625,
        warmup_hold: hold
      })
      const { sender_domains: all } = await api<{ sender_domains: Held[] }>(
        request,
        `/api/senderDomains.list?workspace_id=${WORKSPACE}`,
        token
      )
      const view = all.find((one) => one.domain === DOMAIN)!
      const n = (value: number) => value.toLocaleString('en-US')
      await page.setViewportSize({ width, height: 1600 })
      await openConsole(page, token, `/console/workspace/${WORKSPACE}/settings/sender-domains`)
      await page
        .locator('tr.ant-table-row, [data-testid="sender-domain-card"]')
        .filter({ hasText: DOMAIN })
        .getByRole('button', { name: /^Edit/ })
        .click()
      const note = page.getByTestId('tomorrow-note')
      if (hold) {
        expect(view.tomorrows_cap_if_clean).toBe(1625)
        expect(view.tomorrows_cap_without_hold).toBeGreaterThan(1625)
        await expect(note).toHaveText(
          `Tomorrow: stays at 1,625, because the warm-up is held by hand. Without the hold it would grow to ${n(view.tomorrows_cap_without_hold!)} if today goes well. After a bad day: ${n(view.tomorrows_cap_if_bad)}.`
        )
        await expect(page.getByTestId('warmup-held-by-hand')).toBeVisible()
      } else {
        expect(view.tomorrows_cap_without_hold).toBeUndefined()
        await expect(note).toHaveText(
          `Tomorrow: ${n(view.tomorrows_cap_if_clean)} if today goes well, ${n(view.tomorrows_cap_if_bad)} after a bad day.`
        )
        await expect(page.getByTestId('warmup-held-by-hand')).toBeHidden()
      }
      const panel = page.getByTestId('warmup-panel')
      expect(await panel.evaluate((el) => el.scrollWidth - el.clientWidth)).toBeLessThanOrEqual(0)
      await page.waitForTimeout(400)
      await page.screenshot({ path: `test-results/live/${hold ? 'held' : 'free'}-${width}.png` })
    })
  }
}
