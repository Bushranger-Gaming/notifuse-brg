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

    expect(within(tileStatistic('Delivered')).getByText('Not reported')).toBeInTheDocument()
    expect(within(tileStatistic('Bounced')).getByText('0%')).toBeInTheDocument()
    expect(within(tileStatistic('Complaints')).getByText('Not reported')).toBeInTheDocument()

    // The unavailable tile explains itself without blaming SMTP, which may not be
    // the reason a flow lacks feedback.
    await hoverTile('Delivered')
    expect(
      await screen.findByText(/The sending service reported no deliveries for these emails/)
    ).toBeInTheDocument()
  })
})

// The flow stats drawer is 712px wide: eight tiles across leave about 60px for a label,
// which "Complaints" does not fit. Compact is two rows of four.
// A payload that lacks a counter (a partial answer, a rolling deploy) used to throw from the
// tooltip text and blank the whole page
describe('MessageStatTiles with counters that did not arrive', () => {
  it('renders, with the no-data dash where a figure is missing', () => {
    expect(() => renderTiles({ stats: {} as MessageHistoryStatusSum })).not.toThrow()

    expect(screen.getAllByText('–').length).toBeGreaterThan(0)
  })

  it('names the missing count in the tooltip as no data, not "undefined"', async () => {
    renderTiles({ stats: {} as MessageHistoryStatusSum })

    await hoverTile('Sent')
    expect(await screen.findByText('– total emails sent')).toBeInTheDocument()
    expect(document.body).not.toHaveTextContent('undefined')
    expect(document.body).not.toHaveTextContent('NaN')
  })
})

describe('MessageStatTiles layout', () => {
  it('shows eight across without wrapping by default (the broadcast view)', () => {
    const { container } = renderTiles()

    const row = container.querySelector('.ant-row') as HTMLElement
    expect(row).toHaveClass('flex-nowrap')
    const columns = container.querySelectorAll('.ant-row > .ant-col')
    expect(columns).toHaveLength(8)
    columns.forEach((column) => expect(column).toHaveClass('ant-col-3'))
  })

  it('shows two rows of four when compact', () => {
    const { container } = renderTiles({ compact: true })

    const row = container.querySelector('.ant-row') as HTMLElement
    expect(row).not.toHaveClass('flex-nowrap')
    const columns = container.querySelectorAll('.ant-row > .ant-col')
    expect(columns).toHaveLength(8)
    columns.forEach((column) => expect(column).toHaveClass('ant-col-6'))
  })

  // Space makes a text node its own item with its own 8px gap, so a stray {' '} between
  // the icon and the label widened every title by a third item.
  // The count lives in the tooltip: keyboard and touch users reach it by focusing the tile
  it('lets a tile that only reads out be focused, so its tooltip is not for the mouse alone', () => {
    const { container, rerender } = renderTiles()
    const tiles = () => Array.from(container.querySelectorAll('.ant-statistic')).map((s) => s.parentElement)
    for (const tile of tiles()) expect(tile).toHaveAttribute('tabindex', '0')

    rerender(<MessageStatTiles stats={sum()} onFilterClick={vi.fn()} />)
    // A clickable tile is the control itself; only the dimmed ones carry a tab stop (none here)
    for (const tile of tiles()) expect(tile).not.toHaveAttribute('tabindex')
  })

  it('puts only the icon and the label in a tile title', () => {
    const { container } = renderTiles()

    const titles = container.querySelectorAll('.ant-statistic-title .ant-space')
    expect(titles).toHaveLength(8)
    titles.forEach((title) => {
      expect(title.querySelectorAll(':scope > .ant-space-item')).toHaveLength(2)
    })
  })
})
