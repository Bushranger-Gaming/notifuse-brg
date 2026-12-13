import { expect, test, type APIRequestContext, type Page } from '@playwright/test'
import { WORKSPACE, api, openConsole, signIn } from './live'

/**
 * Microsoft's two ways on the page of a checked list, against a real server (see live.ts). The checker's address is made
 * up, so no mailbox is ever asked; what the card shows is compared with what the server answers.
 */

type Lane = { pending: number; pace_per_minute: number; seconds_between_checks?: number; finish_at?: string }
type Eta = { pending_by_group?: Record<string, number>; microsoft_by_lane?: Record<string, number>; microsoft_lanes?: Record<string, Lane> }
type Integration = { id: string; type: string }

const stamp = Date.now().toString(36)
const people = (domain: string, n: number) => Array.from({ length: n }, (_, i) => `qa-${stamp}-${i}@${domain}`)

let token = ''
let request: APIRequestContext

test.describe.configure({ mode: 'serial' })

async function checker(mail: { hotmail: boolean; others: boolean }) {
  const { workspace } = await api<{ workspace: { integrations?: Integration[] } }>(request, `/api/workspaces.get?id=${WORKSPACE}`, token)
  for (const integration of workspace.integrations ?? []) {
    if (integration.type !== 'email_validation') continue
    await api(request, '/api/workspaces.deleteIntegration', token, { workspace_id: WORKSPACE, integration_id: integration.id })
  }
  await api(request, '/api/workspaces.createIntegration', token, {
    workspace_id: WORKSPACE,
    name: 'Email validation',
    type: 'email_validation',
    email_validation_settings: {
      endpoint_url: 'https://checker.example.test',
      enabled: true,
      pace_per_minute: 4,
      daily_cap: 0,
      unknown_retry_minutes: 30,
      groups: { microsoft: { method: 'browser', pace_per_minute: 1, seconds_between_checks: 180 } },
      microsoft_mail_server: { ...mail, special_answer_exists: mail.others, special_answer_text: '', checks_per_minute: 2 }
    }
  })
}

async function checkList(name: string, emails: string[]): Promise<string> {
  const answer = await api<{ job_id?: string; job?: { id: string } }>(request, '/api/emailValidation.check', token, {
    workspace_id: WORKSPACE,
    name: `${name} ${stamp}`,
    emails
  })
  return (answer.job_id ?? answer.job?.id)!
}

const etaOf = async (id: string) =>
  (await api<{ job: { eta?: Eta } }>(request, `/api/emailValidation.job?workspace_id=${WORKSPACE}&job_id=${id}`, token)).job.eta

test.beforeAll(async ({ playwright, baseURL }) => {
  request = await playwright.request.newContext({ baseURL })
  token = await signIn(request)
})

test.describe('both ways in use', () => {
  let both = ''
  let mailOnly = ''
  test.beforeAll(async () => {
    await checker({ hotmail: true, others: false })
    both = await checkList('two ways', [...people('hotmail.com', 9), ...people('outlook.com', 5), ...people('gmail.com', 4)])
    mailOnly = await checkList('mail server only', people('hotmail.com', 7).map((email) => `m${email}`))
  })

  for (const width of [1440, 390]) {
    test(`two rows with the server's own people at ${width}`, async ({ page }) => {
      await page.setViewportSize({ width, height: 1200 })
      await expect.poll(async () => (await etaOf(both))?.microsoft_by_lane, { timeout: 60_000 }).toEqual({ ms_mail: 9, web: 5 })
      if (!(await etaOf(both))!.microsoft_lanes) {
        // A server that tells only the people of each way: one row with all of them, and no pace that fits only one way.
        await openConsole(page, token, `/console/workspace/${WORKSPACE}/contacts/import/jobs/${both}`)
        await expect(page.getByText('By mail provider')).toBeVisible()
        await expect(page.getByText('Microsoft, at its mail server', { exact: true })).toHaveCount(0)
        await expect(page.getByText('1 every 3 minutes')).toHaveCount(0)
        await page.screenshot({ path: `test-results/live/ways-one-row-${width}.png`, fullPage: true })
        return
      }
      await openConsole(page, token, `/console/workspace/${WORKSPACE}/contacts/import/jobs/${both}`)
      await expect(page.getByText('Microsoft, at its mail server', { exact: true })).toBeVisible()
      await expect(page.getByText('Microsoft, through its web page', { exact: true })).toBeVisible()
      const lanes = (await etaOf(both))!.microsoft_lanes!
      console.log(JSON.stringify(await etaOf(both)))
      expect([lanes.ms_mail.pending, lanes.web.pending]).toEqual([9, 5])
      await page.screenshot({ path: `test-results/live/ways-both-${width}.png`, fullPage: true })
      expect(await page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth)).toBe(0)
    })
  }

  test('people of one way only are one row "Microsoft" without the other way', async ({ page }) => {
    await expect.poll(async () => (await etaOf(mailOnly))?.microsoft_by_lane?.ms_mail, { timeout: 60_000 }).toBe(7)
    console.log(JSON.stringify(await etaOf(mailOnly)))
    await openConsole(page, token, `/console/workspace/${WORKSPACE}/contacts/import/jobs/${mailOnly}`)
    await expect(page.getByText('By mail provider')).toBeVisible()
    await expect(page.getByText('Microsoft, at its mail server', { exact: true })).toHaveCount(0)
    await expect(page.getByText('1 every 3 minutes')).toHaveCount(0)
    await page.screenshot({ path: 'test-results/live/ways-mail-only-1440.png', fullPage: true })
  })
})
