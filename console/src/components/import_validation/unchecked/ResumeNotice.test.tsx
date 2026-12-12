import { describe, it, expect } from 'vitest'
import { render, screen } from '@testing-library/react'
import { ResumeNotice } from './ResumeNotice'

describe('ResumeNotice', () => {
  it('says nothing for an import that was not resumed from an earlier session', () => {
    const { container } = render(<ResumeNotice gap={null} />)
    expect(container).toBeEmptyDOMElement()
  })

  it('says plainly where the list and the download start, and counts the rows they leave out', () => {
    render(<ResumeNotice gap={{ fromFileRow: 102, unlisted: 15, countsMissing: false }} />)

    const notice = screen.getByTestId('resumed')
    expect(notice).toHaveTextContent('This upload was resumed')
    expect(notice).toHaveTextContent('listed from line 102 of the uploaded file on')
    expect(notice).toHaveTextContent('Not added before that: 15. They are counted, but not in the list or the download.')
    expect(notice).not.toHaveTextContent('no complete counts')
  })

  it('says so too when the counts themselves start at the resume', () => {
    render(<ResumeNotice gap={{ fromFileRow: 1002, unlisted: 0, countsMissing: true }} />)

    const notice = screen.getByTestId('resumed')
    expect(notice).toHaveTextContent('no complete counts, so the counts here also start at line 1,002.')
    expect(notice).not.toHaveTextContent('Not added before that')
  })
})
