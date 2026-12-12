import { describe, it, expect } from 'vitest'
import { render, screen } from '@testing-library/react'
import { usePlainProblem } from './validatorProblem'
import { ProblemDetails } from './ProblemDetails'

const RAW = 'the probe could not be reached: dial tcp: lookup validator.invalid on 127.0.0.11:53: no such host'

function Plain({ raw, rawIfUnsorted }: { raw: string | undefined; rawIfUnsorted?: boolean }) {
  const plain = usePlainProblem()
  return <p>{plain(raw, rawIfUnsorted)}</p>
}

// The sorting itself is part 1's `classifyValidatorProblem` (tested with `jobDisplay`).
describe('usePlainProblem', () => {
  it('says each kind of problem in the same plain sentence as the start page of an import', () => {
    const { unmount } = render(<Plain raw={RAW} />)
    expect(screen.getByText("The validator's address can't be reached")).toBeInTheDocument()
    unmount()
    const second = render(<Plain raw="Access token rejected" />)
    expect(screen.getByText('The validator refused the access token')).toBeInTheDocument()
    second.unmount()
    render(<Plain raw="something odd" />)
    expect(screen.getByText('The validator did not answer')).toBeInTheDocument()
  })

  it('gives the words back only where the caller asks for them and they fall in no sorted kind', () => {
    const { unmount } = render(<Plain raw="something odd" rawIfUnsorted />)
    expect(screen.getByText('something odd')).toBeInTheDocument()
    unmount()
    const second = render(<Plain raw={RAW} rawIfUnsorted />)
    expect(screen.getByText("The validator's address can't be reached")).toBeInTheDocument()
    second.unmount()
    render(<Plain raw={undefined} rawIfUnsorted />)
    expect(screen.getByText('The validator did not answer')).toBeInTheDocument()
  })
})

describe('ProblemDetails', () => {
  it('holds the server words behind a Details control', () => {
    render(<ProblemDetails raw={RAW} testId="d" />)

    const details = screen.getByTestId('d')
    expect(details.tagName).toBe('DETAILS')
    expect(details).not.toHaveAttribute('open')
    expect(details.querySelector('summary')).toHaveTextContent('Details')
    expect(details.querySelector('code')).toHaveTextContent(RAW)
  })

  it('leaves room above itself where it follows a sentence, and keeps the one look everywhere', () => {
    render(<ProblemDetails raw={RAW} testId="d" className="mt-1" />)

    expect(screen.getByTestId('d')).toHaveClass('mt-1', 'text-xs')
  })

  it('draws nothing when the server said nothing', () => {
    const { container } = render(<ProblemDetails raw="  " />)
    expect(container).toBeEmptyDOMElement()
    const none = render(<ProblemDetails raw={undefined} />)
    expect(none.container).toBeEmptyDOMElement()
  })
})
