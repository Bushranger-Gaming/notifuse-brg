import { expect, type APIRequestContext, type Page } from '@playwright/test'

/**
 * The harness of the live screen checks: a real Notifuse server with its real database and a
 * Mailpit, never a mocked route. Run against a throwaway test server only, seeded with
 * example.com addresses:
 *
 *   QA_BASE_URL=http://host:18060 QA_MAIL_URL=http://host:18061 \
 *     npx playwright test -c playwright.live.config.ts
 */

export const WORKSPACE = process.env.QA_WORKSPACE ?? 'qademo'
const ROOT_EMAIL = process.env.QA_ROOT_EMAIL ?? 'qa+root@example.test'

export async function api<T = unknown>(
  request: APIRequestContext,
  path: string,
  bearer?: string,
  body?: unknown
): Promise<T> {
  const options = {
    headers: bearer ? { Authorization: `Bearer ${bearer}` } : undefined,
    ...(body === undefined ? {} : { data: body })
  }
  const response =
    body === undefined ? await request.get(path, options) : await request.post(path, options)
  expect(response.ok(), `${path}: HTTP ${response.status()} ${await response.text()}`).toBe(true)
  return (await response.json()) as T
}

/** Signs in as the server's root user, with the code the server mailed to its Mailpit. */
export async function signIn(request: APIRequestContext): Promise<string> {
  const mail = process.env.QA_MAIL_URL
  if (!mail) throw new Error('QA_MAIL_URL is the Mailpit of the test server')
  const askedAt = Date.now()
  const { code: answered } = await api<{ code?: string }>(request, '/api/user.signin', undefined, {
    email: ROOT_EMAIL
  })
  let code = answered
  await expect
    .poll(
      async () => {
        if (code) return true
        const { messages } = await api<{ messages: { ID: string; Created: string }[] }>(
          request,
          `${mail}/api/v1/messages`
        )
        // A code of an earlier sign-in is no longer valid, so only a mail sent since counts.
        const latest = messages?.find((m) => new Date(m.Created).getTime() >= askedAt - 2000)
        if (!latest) return false
        const { Text, Subject } = await api<{ Text: string; Subject: string }>(
          request,
          `${mail}/api/v1/message/${latest.ID}`
        )
        code = /\b(\d{3}[- ]?\d{3})\b/.exec(`${Text} ${Subject}`)?.[1].replace(/\D/g, '')
        return Boolean(code)
      },
      { timeout: 20_000 }
    )
    .toBe(true)
  const { token } = await api<{ token: string }>(request, '/api/user.verify', undefined, {
    email: ROOT_EMAIL,
    code
  })
  return token
}

/** An API key of the workspace: the caller the controllers' own fields are written as. */
export async function createApiKey(request: APIRequestContext, token: string): Promise<string> {
  const { token: key } = await api<{ token: string }>(
    request,
    '/api/workspaces.createAPIKey',
    token,
    { workspace_id: WORKSPACE, email_prefix: `qa-live-${Date.now()}` }
  )
  return key
}

/** Takes a key of createApiKey away again, so runs leave none behind. */
export async function deleteApiKey(
  request: APIRequestContext,
  token: string,
  key: string
): Promise<void> {
  const claims = JSON.parse(Buffer.from(key.split('.')[1], 'base64url').toString()) as {
    user_id: string
  }
  await api(request, '/api/workspaces.removeMember', token, {
    workspace_id: WORKSPACE,
    user_id: claims.user_id
  })
}

/** Opens a console page signed in, in English. */
export async function openConsole(page: Page, token: string, path: string): Promise<void> {
  await page.addInitScript((value) => {
    localStorage.setItem('auth_token', value)
    localStorage.setItem('locale', 'en')
  }, token)
  await page.goto(path)
}
