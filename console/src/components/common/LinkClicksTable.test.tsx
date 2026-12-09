import '../../__tests__/resizeObserverMock'
import { describe, it, expect, vi } from 'vitest'
import { render, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { App } from 'antd'
import { LinkClicksTable } from './LinkClicksTable'
import type { LinkClickStats } from '../../services/api/messages_history'

const stats = (over: Partial<LinkClickStats> = {}): LinkClickStats => ({
  url: 'https://example.com/promo',
  unique_clicks: 1204,
  total_clicks: 3456,
  ...over
})

const renderTable = (linkStats: LinkClickStats[], props: Partial<Parameters<typeof LinkClicksTable>[0]> = {}) =>
  render(
    <App>
      <LinkClicksTable linkStats={linkStats} recipients={10000} emptyText="No link clicks yet" {...props} />
    </App>
  )

describe('LinkClicksTable', () => {
  it('names the copy button for assistive technology, not only by its hover tooltip', async () => {
    const writeText = vi.fn().mockResolvedValue(undefined)
    Object.assign(navigator, { clipboard: { writeText } })
    renderTable([stats()])

    const copy = screen.getByRole('button', { name: 'Copy URL' })
    await userEvent.click(copy)

    expect(writeText).toHaveBeenCalledWith('https://example.com/promo')
  })

  it('groups the thousands of a count and rounds a rate like the tiles do', () => {
    renderTable([stats({ unique_clicks: 1204, total_clicks: 3456 })])

    expect(screen.getByText((1204).toLocaleString())).toHaveClass('tabular-nums')
    expect(screen.getByText((3456).toLocaleString())).toHaveClass('tabular-nums')
    // 1204 / 10000 = 12.04%, whole at 10% and over, as on the tiles
    expect(screen.getByText('12%')).toBeInTheDocument()
  })

  it('shows the no-data dash for a rate over no recipients', () => {
    renderTable([stats()], { recipients: 0 })

    expect(screen.getByText('–')).toBeInTheDocument()
  })

  // The flow drawer's tooltips used to call a step a "variation"
  describe('worded for what the rows belong to', () => {
    const hover = async (label: string) => userEvent.hover(screen.getAllByText(label)[0])

    it('talks about a variation by default, with a colon instead of a dash', async () => {
      renderTable([stats()])

      await hover('Click rate')
      expect(
        await screen.findByText('Unique clicks ÷ recipients of this variation whose clicks were tracked.')
      ).toBeInTheDocument()
    })

    it('talks about a step when the rows belong to an automation step', async () => {
      renderTable([stats()], { subject: 'step' })

      await hover('Click rate')
      expect(
        await screen.findByText('Unique clicks ÷ recipients of this step whose clicks were tracked.')
      ).toBeInTheDocument()
      expect(screen.queryByText(/variation/)).not.toBeInTheDocument()
    })

    it('words the link column hint for a step, and for a variation', async () => {
      const { unmount } = renderTable([stats()], { subject: 'step' })
      await userEvent.hover(document.querySelector('.fa-circle-question') as Element)
      expect(
        await screen.findByText(
          "Unique clicks counts each recipient once per link: someone who clicks several links appears in every row, so these won't add up to this step's total number of clickers."
        )
      ).toBeInTheDocument()
      expect(
        screen.getByText(
          "Only clicks recorded since per-link tracking was enabled appear here; earlier clicks still count toward the step's Clicks total."
        )
      ).toBeInTheDocument()
      unmount()
    })
  })

  it('makes the column hints reachable from the keyboard', () => {
    renderTable([stats()])

    // antd renders the scrolling table's header cells twice; each is reachable
    for (const label of ['Click rate', 'Total clicks']) {
      for (const hint of screen.getAllByText(label)) expect(hint).toHaveAttribute('tabindex', '0')
    }
  })
})
