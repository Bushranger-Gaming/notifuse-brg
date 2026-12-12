import { describe, it, expect } from 'vitest'
import { render, screen } from '@testing-library/react'
import { CheckListComingNext, ValidationStatusComingNext } from './ComingNext'

describe('the tabs that come next', () => {
  it('says plainly that Check a list is not there yet, and that nothing is lost', () => {
    render(<CheckListComingNext />)
    expect(screen.getByText('Check a list is coming next')).toBeInTheDocument()
    expect(screen.getByText(/an import still checks addresses before they go into a list, except at a provider whose checks are off/)).toBeInTheDocument()
  })

  it('says plainly that Validation status is not there yet, and what the chip already tells', () => {
    render(<ValidationStatusComingNext />)
    expect(screen.getByText('Validation status is coming next')).toBeInTheDocument()
    expect(screen.getByText(/The chip at the top of the page already says whether the validator is on/)).toBeInTheDocument()
  })
})
