import { describe, expect, it, vi } from 'vitest'
import { render, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { ExistingContactsChoice } from './ExistingContactsChoice'

const ASKED = { count: 1240, total: 1500, left: 260 }

describe('ExistingContactsChoice', () => {
  it('keeps the quiet default, with Skip recommended and preselected, when no question is asked', () => {
    render(<ExistingContactsChoice value="skip" onChange={() => {}} />)

    expect(screen.getByRole('heading', { name: 'People already in the CRM' })).toBeInTheDocument()
    expect(screen.getByRole('radio', { name: /Skip them \(recommended\)/ })).toBeChecked()
    expect(screen.getByRole('radiogroup')).not.toHaveAttribute('aria-required')
    expect(screen.queryByTestId('existing-skip-result')).not.toBeInTheDocument()
  })

  it('turns into a required question with the numbers in its title and nothing chosen', () => {
    render(<ExistingContactsChoice value={null} onChange={() => {}} asked={ASKED} />)

    expect(screen.getByRole('heading', { name: '1,240 of 1,500 people are already in the CRM. Update them or skip them?' })).toBeInTheDocument()
    expect(screen.getByRole('radiogroup', { name: /already in the CRM/ })).toHaveAttribute('aria-required', 'true')
    expect(screen.getByRole('radio', { name: /Skip them/ })).not.toBeChecked()
    expect(screen.getByRole('radio', { name: /Update them/ })).not.toBeChecked()
    expect(screen.queryByText(/recommended/)).not.toBeInTheDocument()
    expect(screen.getByTestId('existing-skip-result')).toHaveTextContent('260 people are left to import.')
  })

  it('says the result of skipping in the singular, and when nobody is left', () => {
    const { rerender } = render(<ExistingContactsChoice value={null} onChange={() => {}} asked={{ count: 1, total: 2, left: 1 }} />)
    expect(screen.getByRole('heading', { name: '1 of 2 people is already in the CRM. Update or skip that person?' })).toBeInTheDocument()
    expect(screen.getByTestId('existing-skip-result')).toHaveTextContent('1 person is left to import.')

    rerender(<ExistingContactsChoice value={null} onChange={() => {}} asked={{ count: 3, total: 3, left: 0 }} />)
    expect(screen.getByTestId('existing-skip-result')).toHaveTextContent('Nobody is left to import.')
  })

  it('reads "1 of 1 person" when the file is one person, in the question and in the quiet line', () => {
    const { rerender } = render(<ExistingContactsChoice value={null} onChange={() => {}} asked={{ count: 1, total: 1, left: 0 }} />)
    expect(screen.getByRole('heading', { name: '1 of 1 person is already in the CRM. Update or skip that person?' })).toBeInTheDocument()

    rerender(<ExistingContactsChoice value="skip" onChange={() => {}} skipped={{ count: 1, total: 1, listName: 'VIP' }} />)
    expect(screen.getByTestId('existing-skipped-quiet')).toHaveTextContent("1 of 1 person is already in the CRM. That person is skipped and won't get into VIP.")
  })

  it('announces the question politely while it is unanswered, and nothing once it is answered', () => {
    const { rerender } = render(<ExistingContactsChoice value="skip" onChange={() => {}} />)
    const region = screen.getByRole('status')
    expect(region).toHaveAttribute('aria-live', 'polite')
    expect(region).toBeEmptyDOMElement()

    // The same element, so that a reader announces the text coming into it.
    rerender(<ExistingContactsChoice value={null} onChange={() => {}} asked={ASKED} />)
    expect(screen.getByRole('status')).toBe(region)
    expect(region).toHaveTextContent('1,240 of 1,500 people are already in the CRM. Update them or skip them?')

    rerender(<ExistingContactsChoice value="update" onChange={() => {}} asked={ASKED} />)
    expect(region).toBeEmptyDOMElement()
  })

  it('reports the answer pressed, with the keyboard too', async () => {
    const onChange = vi.fn()
    const user = userEvent.setup()
    render(<ExistingContactsChoice value={null} onChange={onChange} asked={ASKED} />)

    await user.tab()
    expect(screen.getByRole('radio', { name: /Skip them/ })).toHaveFocus()
    await user.keyboard(' ')
    expect(onChange).toHaveBeenLastCalledWith('skip')

    await user.click(screen.getByRole('radio', { name: /Update them/ }))
    expect(onChange).toHaveBeenLastCalledWith('update')
  })

  it('shows the question instead of the quiet line', () => {
    render(
      <ExistingContactsChoice value={null} onChange={() => {}} asked={ASKED} skipped={{ count: 1240, total: 1500, listName: 'VIP' }} />
    )

    expect(screen.queryByTestId('existing-skipped')).not.toBeInTheDocument()
    expect(screen.queryByTestId('existing-skipped-quiet')).not.toBeInTheDocument()
  })

  it('shows no result line while the number is not there', () => {
    render(<ExistingContactsChoice value={null} onChange={() => {}} asked={{ ...ASKED, left: null }} />)

    expect(screen.getByRole('heading', { name: /1,240 of 1,500 people are already in the CRM/ })).toBeInTheDocument()
    expect(screen.queryByTestId('existing-skip-result')).not.toBeInTheDocument()
  })

  it('keeps the quiet line with its button, even when most of the people are already in the CRM', async () => {
    const onChange = vi.fn()
    const user = userEvent.setup()
    render(<ExistingContactsChoice value="skip" onChange={onChange} skipped={{ count: 8, total: 10, listName: 'VIP' }} />)

    expect(screen.getByTestId('existing-skipped-quiet')).toHaveTextContent("8 of 10 people are already in the CRM. They are skipped and won't get into VIP.")
    await user.click(screen.getByRole('button', { name: 'Update them' }))
    expect(onChange).toHaveBeenCalledWith('update')
  })
})
