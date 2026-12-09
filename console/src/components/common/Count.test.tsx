import { describe, it, expect } from 'vitest'
import { render, screen } from '@testing-library/react'
import { Count } from './Count'

describe('Count', () => {
  it('groups thousands, in tabular digits', () => {
    render(<Count value={12345} />)
    expect(screen.getByText((12345).toLocaleString())).toHaveClass('tabular-nums')
  })

  it('shows the no-data dash, not a crash, for a count that did not arrive', () => {
    const { rerender } = render(<Count value={undefined} />)
    expect(screen.getByText('–')).toBeInTheDocument()
    rerender(<Count value={null} />)
    expect(screen.getByText('–')).toBeInTheDocument()
    rerender(<Count value={NaN} />)
    expect(screen.getByText('–')).toBeInTheDocument()
  })
})
