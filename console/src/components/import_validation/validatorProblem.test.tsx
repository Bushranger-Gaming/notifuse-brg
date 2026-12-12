import { describe, it, expect } from 'vitest'
import { render, screen } from '@testing-library/react'
import { classifyValidatorProblem, usePlainProblem } from './validatorProblem'
import { ProblemDetails } from './ProblemDetails'

const RAW = 'the probe could not be reached: dial tcp: lookup validator.invalid on 127.0.0.11:53: no such host'

describe('classifyValidatorProblem', () => {
  it('reads a resolver or connection failure as an address that cannot be reached', () => {
    expect(classifyValidatorProblem(RAW)).toBe('unreachable')
    expect(classifyValidatorProblem('Unreachable')).toBe('unreachable')
    expect(classifyValidatorProblem('context deadline exceeded')).toBe('unreachable')
  })

  it('reads a refused token as a refusal, before anything else in the same words', () => {
    expect(classifyValidatorProblem('Access token rejected')).toBe('refused')
    expect(classifyValidatorProblem('the endpoint answered 403 Forbidden')).toBe('refused')
  })

  it('leaves what it does not know as other', () => {
    expect(classifyValidatorProblem('something odd')).toBe('other')
    expect(classifyValidatorProblem(undefined)).toBe('other')
  })
})

function Plain({ raw }: { raw: string | undefined }) {
  const plain = usePlainProblem()
  return <p>{plain(raw)}</p>
}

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

  it('draws nothing when the server said nothing', () => {
    const { container } = render(<ProblemDetails raw="  " />)
    expect(container).toBeEmptyDOMElement()
    const none = render(<ProblemDetails raw={undefined} />)
    expect(none.container).toBeEmptyDOMElement()
  })
})
