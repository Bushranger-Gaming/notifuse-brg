import { vi } from 'vitest'
import type { ReactNode } from 'react'

/**
 * What the tests of the job page share: the typed answers the page is rendered with, and the
 * stand-ins of the one thing a test cannot have, the router. The services are replaced by each
 * test file (a mock factory has to sit in the file that uses it), with the functions below.
 */
export const calls = {
  getJob: vi.fn(),
  getFeed: vi.fn(),
  act: vi.fn(),
  downloadReport: vi.fn(),
  testConnection: vi.fn(),
  downloadBlob: vi.fn(),
  restart: vi.fn(),
  getMembers: vi.fn()
}

/** `jobId` is the import the router says the page is on: a test moves it to go from one import to another. */
export const env = {
  narrow: false,
  jobId: 'job-1',
  /** The signed-in user; a test of the owner's button changes it. */
  user: { id: 'user-owner', email: 'owner@example.test' } as { id: string; email: string } | undefined
}

export function resetKit() {
  env.narrow = false
  env.jobId = 'job-1'
  env.user = { id: 'user-owner', email: 'owner@example.test' }
  for (const fn of Object.values(calls)) fn.mockReset()
  // 11 Dec, 19:46 UTC: 05:46 on 12 Dec in the workspace's zone (Brisbane), whatever the browser's.
  vi.useFakeTimers({ toFake: ['Date'] })
  vi.setSystemTime(new Date('2026-12-11T19:46:00Z'))
}

/** The router's Link as a plain anchor that shows where it leads. */
export function routerLink({
  children,
  to,
  params,
  search,
  ...rest
}: {
  children: ReactNode
  to: string
  params: Record<string, string>
  search?: Record<string, string>
} & Record<string, unknown>) {
  let href = to.replace('$workspaceId', params.workspaceId).replace('$section', params.section ?? '')
  if (search) href += `?${new URLSearchParams(search)}`
  return (
    <a href={href} className={rest.className as string} data-testid={rest['data-testid'] as string}>
      {children}
    </a>
  )
}

export const workspaces = [
  {
    id: 'ws1',
    settings: { timezone: 'Australia/Brisbane' },
    integrations: [{ id: 'int1', type: 'email_validation' }]
  }
]

export const lists = [
  { id: 'list-cold', name: 'Kanga cold – Dec' },
  { id: 'list-players', name: 'Kanga players' }
]

/** The sign-in module as a page of one import needs it: the platform admin of the tests is an owner of every workspace. */
export const authApiMock = { isRootUser: (email?: string) => email === 'root@example.test' }

/** The workspace service as the owner check needs it: the members list of the workspace. */
export const workspaceApiMock = { workspaceService: { getMembers: (...args: unknown[]) => calls.getMembers(...args) } }
