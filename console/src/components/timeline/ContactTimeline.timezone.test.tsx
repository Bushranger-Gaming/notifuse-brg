import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'
import { render, screen, fireEvent, cleanup } from '@testing-library/react'
import { ContactTimeline } from './ContactTimeline'
import { browserIsIn } from '../../__tests__/browserTimezone'
import type { ContactTimelineEntry } from '../../services/api/contact_timeline'
import type { Workspace } from '../../services/api/types'

// A contact's timeline says when each thing happened. The "browser" is in Malta and the
// workspace in Brisbane: the times are the workspace's.
browserIsIn('Europe/Malta')

// 20:00 UTC on 11 December 2026: 21:00 in Malta, 06:00 on Saturday the 12th in Brisbane
const entry = {
  id: '11111111-1111-1111-1111-111111111111',
  email: 'reader@example.com',
  operation: 'insert',
  entity_type: 'web_session',
  kind: 'web.session',
  entity_id: 'sess-1',
  changes: { pageview_count: { new: 4 } },
  created_at: '2026-12-11T20:00:00Z',
  db_created_at: '2026-12-11T20:00:00Z'
} as unknown as ContactTimelineEntry

const workspaceIn = (timezone: string | undefined) =>
  ({ id: 'ws1', name: 'Test', settings: { timezone } }) as unknown as Workspace

async function hoverEntryTime() {
  fireEvent.mouseEnter(screen.getByText('5 minutes ago'))
  return screen.findByRole('tooltip')
}

describe('ContactTimeline times', () => {
  beforeEach(() => {
    vi.useFakeTimers({ toFake: ['Date'] })
    vi.setSystemTime(new Date('2026-12-11T20:05:00Z'))
  })

  afterEach(() => {
    cleanup()
    vi.useRealTimers()
  })

  it("shows an entry's time on the workspace's clock", async () => {
    render(<ContactTimeline entries={[entry]} workspace={workspaceIn('Australia/Brisbane')} />)

    const tooltip = await hoverEntryTime()

    expect(tooltip).toHaveTextContent('Saturday, December 12, 2026 6:00 AM in Australia/Brisbane')
    expect(tooltip).not.toHaveTextContent('9:00 PM')
  })

  it("falls back to the browser's zone for a workspace with none, and says so", async () => {
    render(<ContactTimeline entries={[entry]} workspace={workspaceIn(undefined)} />)

    const tooltip = await hoverEntryTime()

    expect(tooltip).toHaveTextContent('Friday, December 11, 2026 9:00 PM in Europe/Malta')
  })

  it('shows the zone it is given over the workspace one', async () => {
    render(
      <ContactTimeline
        entries={[entry]}
        workspace={workspaceIn('Australia/Brisbane')}
        timezone="Asia/Tokyo"
      />
    )

    const tooltip = await hoverEntryTime()

    expect(tooltip).toHaveTextContent('Saturday, December 12, 2026 5:00 AM in Asia/Tokyo')
  })
})
