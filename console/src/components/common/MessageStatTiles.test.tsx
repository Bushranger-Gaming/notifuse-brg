import '../../__tests__/resizeObserverMock'
import { describe, it, expect, vi } from 'vitest'
import userEvent from '@testing-library/user-event'
import { render, screen, within } from '@testing-library/react'
import { MessageStatTiles } from './MessageStatTiles'
import type { MessageHistoryStatusSum } from '../../services/api/messages_history'

const sum = (over: Partial<MessageHistoryStatusSum> = {}): MessageHistoryStatusSum => ({
  total_sent: 10,
  total_delivered: 8,
  total_bounced: 0,
  total_complained: 0,
  total_failed: 0,
  total_opened: 0,
  total_clicked: 0,
  total_unsubscribed: 0,
  total_opens_tracked: 10,
  total_clicks_tracked: 10,
  ...over
})

const renderTiles = (props: Partial<Parameters<typeof MessageStatTiles>[0]> = {}) =>
  render(<MessageStatTiles stats={sum()} {...props} />)

// One stat tile by its label, so a table column sharing the name cannot confuse it.
const tileStatistic = (name: string) => {
  const label = screen
    .getAllByText(name)
    .find((el) => el.closest('.ant-statistic')) as HTMLElement
  return label.closest('.ant-statistic') as HTMLElement
}

const hoverTile = async (name: string) => {
  await userEvent.hover(tileStatistic(name))
}

// Without a drill-down the tile is a readout: it must not promise "Click to view
// details" for a click that does nothing.
describe('MessageStatTiles inert tooltips', () => {
  it('does not offer a drill-down when the tile is not clickable', async () => {
    renderTiles()

    await hoverTile('Sent')
    expect(await screen.findByText('10 total emails sent')).toBeInTheDocument()
    expect(screen.queryByText(/Click to view details/)).not.toBeInTheDocument()
  })

  it('keeps the drill-down hint when the tile is clickable', async () => {
    renderTiles({ onFilterClick: vi.fn() })

    await hoverTile('Sent')
    expect(await screen.findByText(/Click to view details/)).toBeInTheDocument()
  })
})

// Flows decide feedback availability per metric from their own data; the broadcast
// view keeps the all-or-nothing SMTP gate.
describe('MessageStatTiles per-metric feedback', () => {
  it('gates only the metrics the data and provider leave unavailable', async () => {
    renderTiles({ feedbackUnavailable: { delivered: true, bounced: false, complained: true } })

    expect(within(tileStatistic('Delivered')).getByText('-')).toBeInTheDocument()
    expect(within(tileStatistic('Bounced')).getByText('0%')).toBeInTheDocument()
    expect(within(tileStatistic('Complaints')).getByText('-')).toBeInTheDocument()

    // The unavailable tile explains itself without blaming SMTP, which may not be
    // the reason a flow lacks feedback.
    await hoverTile('Delivered')
    expect(
      await screen.findByText(/No delivery feedback yet/)
    ).toBeInTheDocument()
  })
})
