import { describe, it, expect, vi } from 'vitest'
import { render, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { FilteredEmpty } from './FilteredEmpty'

describe('FilteredEmpty', () => {
  it('says what matched nothing, how to go on, and offers Clear filters', async () => {
    const onClear = vi.fn()
    render(<FilteredEmpty title="No lists match these filters" onClear={onClear} />)

    expect(screen.getByText('No lists match these filters')).toBeInTheDocument()
    expect(screen.getByText('Try changing or clearing the filters.')).toBeInTheDocument()

    await userEvent.click(screen.getByRole('button', { name: 'Clear filters' }))
    expect(onClear).toHaveBeenCalledTimes(1)
  })
})
