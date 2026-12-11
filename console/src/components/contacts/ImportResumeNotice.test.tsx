import { describe, it, expect } from 'vitest'
import { render, screen } from '@testing-library/react'
import { ImportResumeNotice } from './ImportResumeNotice'

describe('ImportResumeNotice', () => {
  it('says nothing when everything from the first row is held', () => {
    const { container } = render(<ImportResumeNotice gap={null} />)

    expect(container).toBeEmptyDOMElement()
  })

  it('says plainly that the file and the error list start at the resume, and counts the rows left out', () => {
    render(<ImportResumeNotice gap={{ fromFileRow: 102, unlistedRejected: 15, countsMissing: false }} />)

    expect(screen.getByText('This upload was resumed')).toBeInTheDocument()
    expect(
      screen.getByText(/failed-emails file and the error list cover only the rows processed from row 102 of the uploaded file on/)
    ).toBeInTheDocument()
    expect(screen.getByText(/Rows rejected before that: 15\. They are counted above but are not in the file\./)).toBeInTheDocument()
    expect(screen.queryByText(/no complete counts/)).not.toBeInTheDocument()
  })

  it('says so too when the counts themselves start at the resume', () => {
    render(<ImportResumeNotice gap={{ fromFileRow: 1002, unlistedRejected: 0, countsMissing: true }} />)

    expect(screen.getByText(/no complete counts, so the counts above also cover only the rows from row 1,002 on/)).toBeInTheDocument()
    expect(screen.queryByText(/Rows rejected before that/)).not.toBeInTheDocument()
  })
})
