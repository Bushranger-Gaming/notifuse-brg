import '../../__tests__/resizeObserverMock'
import { describe, it, expect, vi } from 'vitest'
import { useState } from 'react'
import { render, screen, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { Form } from 'antd'
import {
  CategoryInput,
  MAX_CATEGORY_LENGTH,
  MAX_TAGS,
  MAX_TAG_LENGTH,
  TagsSelect,
  normalizeTags
} from './ClassificationFields'

// The server's limits (internal/domain/classification.go): the fields must hold to them,
// or a form submits what the server refuses.
describe('limits', () => {
  it('match the server: 64-character category, 20 tags of 32 characters', () => {
    expect(MAX_CATEGORY_LENGTH).toBe(64)
    expect(MAX_TAGS).toBe(20)
    expect(MAX_TAG_LENGTH).toBe(32)
  })
})

describe('normalizeTags', () => {
  it('trims, lowercases, drops empties and duplicates, and keeps the order', () => {
    expect(normalizeTags([' VIP ', 'vip', '', '  ', 'High Roller', 'promo', 'PROMO'])).toEqual([
      'vip',
      'high roller',
      'promo'
    ])
  })
})

// A controlled wrapper, so a change the field reports is what it shows next
function ControlledTags({
  initial = [],
  suggestions,
  onChange
}: {
  initial?: string[]
  suggestions?: string[]
  onChange?: (tags: string[]) => void
}) {
  const [tags, setTags] = useState<string[]>(initial)
  return (
    <TagsSelect
      value={tags}
      suggestions={suggestions}
      onChange={(next) => {
        setTags(next)
        onChange?.(next)
      }}
    />
  )
}

describe('TagsSelect', () => {
  it('says how tags are added and that they are saved in lowercase', () => {
    render(<ControlledTags />)

    expect(screen.getByTestId('tags-hint')).toHaveTextContent(
      'Press Enter, comma or space to add a tag. Tags are saved in lowercase.'
    )
  })

  it('lowercases a tag as it is added, so the chip shows what is saved', async () => {
    const onChange = vi.fn()
    render(<ControlledTags onChange={onChange} />)

    await userEvent.type(screen.getByRole('combobox'), 'High-Roller{enter}')

    expect(onChange).toHaveBeenLastCalledWith(['high-roller'])
    const chips = Array.from(document.querySelectorAll('.ant-select-selection-item')).map(
      (chip) => chip.textContent
    )
    expect(chips).toEqual(['high-roller'])
  })

  it('does not keep the same tag twice under two cases', async () => {
    const onChange = vi.fn()
    render(<ControlledTags initial={['vip']} onChange={onChange} />)

    await userEvent.type(screen.getByRole('combobox'), 'VIP{enter}')

    expect(onChange.mock.calls.at(-1)?.[0]).toEqual(['vip'])
  })

  it('adds a tag on comma', async () => {
    const onChange = vi.fn()
    render(<ControlledTags onChange={onChange} />)

    await userEvent.type(screen.getByRole('combobox'), 'promo,')

    expect(onChange).toHaveBeenLastCalledWith(['promo'])
  })

  it('does not add a tag longer than the server allows, and says which one', async () => {
    const onChange = vi.fn()
    const tooLong = 'a'.repeat(MAX_TAG_LENGTH + 1)
    render(<ControlledTags initial={['ok']} onChange={onChange} />)

    await userEvent.type(screen.getByRole('combobox'), `${tooLong}{enter}`)

    expect(onChange.mock.calls.at(-1)?.[0]).toEqual(['ok'])
    expect(screen.getByTestId('tags-hint')).toHaveTextContent(
      `A tag can have at most 32 characters, so "${tooLong}" was not added.`
    )
    expect(screen.getByTestId('tags-hint')).toHaveClass('text-red-600')
  })

  it('reports every over-long tag it drops, not just the first', async () => {
    const onChange = vi.fn()
    const long1 = 'a'.repeat(MAX_TAG_LENGTH + 1)
    const long2 = 'b'.repeat(MAX_TAG_LENGTH + 5)
    render(<ControlledTags initial={['ok']} onChange={onChange} />)

    // Pasted in one go: several tags arrive in a single change
    await userEvent.click(screen.getByRole('combobox'))
    await userEvent.paste(`${long1},${long2},fine`)

    expect(onChange.mock.calls.at(-1)?.[0]).toEqual(['ok', 'fine'])
    expect(screen.getByTestId('tags-hint')).toHaveTextContent('2 tags were not added')
    expect(screen.getByTestId('tags-hint')).toHaveClass('text-red-600')
  })

  // A drawer that stays mounted while closed keeps the warning of the last record, which would
  // greet the next one
  it('forgets the warning when the field loses focus', async () => {
    const tooLong = 'a'.repeat(MAX_TAG_LENGTH + 1)
    render(<ControlledTags />)
    await userEvent.type(screen.getByRole('combobox'), `${tooLong}{enter}`)
    expect(screen.getByTestId('tags-hint')).toHaveClass('text-red-600')

    await userEvent.tab()

    expect(screen.getByTestId('tags-hint')).not.toHaveClass('text-red-600')
    expect(screen.getByTestId('tags-hint')).toHaveTextContent('Press Enter, comma or space to add a tag.')
  })

  it('forgets the warning when another record puts its own tags in the field', async () => {
    const tooLong = 'a'.repeat(MAX_TAG_LENGTH + 1)
    const { rerender } = render(<TagsSelect value={['first']} onChange={() => {}} />)
    await userEvent.type(screen.getByRole('combobox'), `${tooLong}{enter}`)
    expect(screen.getByTestId('tags-hint')).toHaveClass('text-red-600')

    rerender(<TagsSelect value={['second']} onChange={() => {}} />)

    expect(screen.getByTestId('tags-hint')).not.toHaveClass('text-red-600')
  })

  // The automation editor hands the field back a normalised copy of what it emitted: a new array of the
  // same tags, which must not read as another record's tags
  it('keeps the warning when the parent hands back a new array of the same tags', async () => {
    const tooLong = 'a'.repeat(MAX_TAG_LENGTH + 1)
    function CopyingParent() {
      const [tags, setTags] = useState<string[]>(['ok'])
      return <TagsSelect value={tags} onChange={(next) => setTags([...next])} />
    }
    render(<CopyingParent />)

    await userEvent.type(screen.getByRole('combobox'), `${tooLong}{enter}`)

    expect(screen.getByTestId('tags-hint')).toHaveClass('text-red-600')
    expect(screen.getByTestId('tags-hint')).toHaveTextContent('was not added')
  })

  it('accepts a tag of exactly the limit', async () => {
    const onChange = vi.fn()
    const exact = 'b'.repeat(MAX_TAG_LENGTH)
    render(<ControlledTags onChange={onChange} />)

    await userEvent.type(screen.getByRole('combobox'), `${exact}{enter}`)

    expect(onChange).toHaveBeenLastCalledWith([exact])
    expect(screen.getByTestId('tags-hint')).not.toHaveClass('text-red-600')
  })

  it('stops at 20 tags and says so', async () => {
    const twenty = Array.from({ length: MAX_TAGS }, (_, i) => `tag${i}`)
    const onChange = vi.fn()
    render(<ControlledTags initial={twenty} onChange={onChange} />)

    expect(screen.getByTestId('tags-hint')).toHaveTextContent('Up to 20 tags: remove one to add another.')
    await userEvent.type(screen.getByRole('combobox'), 'one-more{enter}')

    expect(onChange).not.toHaveBeenCalled()
  })

  it('offers the existing tags, leaving out the ones already on the item', async () => {
    render(<ControlledTags initial={['vip']} suggestions={['vip', 'promo', 'welcome']} />)

    await userEvent.click(screen.getByRole('combobox'))

    const options = await screen.findAllByRole('option')
    expect(options.map((option) => option.textContent)).toEqual(['promo', 'welcome'])
  })

  it('works inside a Form.Item by name, as the drawers use it', async () => {
    const onFinish = vi.fn()
    render(
      <Form onFinish={onFinish} initialValues={{ tags: [] }}>
        <Form.Item name="tags" label="Tags">
          <TagsSelect />
        </Form.Item>
        <button type="submit">save</button>
      </Form>
    )

    await userEvent.type(screen.getByRole('combobox'), 'Welcome{enter}')
    await userEvent.click(screen.getByRole('button', { name: 'save' }))

    await vi.waitFor(() => expect(onFinish).toHaveBeenCalledWith({ tags: ['welcome'] }))
  })
})

describe('CategoryInput', () => {
  it('stops the person at the server limit, and carries no placeholder that repeats its label', () => {
    render(
      <Form>
        <Form.Item name="category" label="Category">
          <CategoryInput />
        </Form.Item>
      </Form>
    )

    const input = screen.getByRole('combobox')
    expect(input).toHaveAttribute('maxlength', String(MAX_CATEGORY_LENGTH))
    expect(input).not.toHaveAttribute('placeholder')
  })

  // The clear icon hands back undefined; the editors trim the category on save, and an
  // undefined one would throw there
  it('hands back an empty string, never undefined, when the field is cleared', async () => {
    const onChange = vi.fn()
    render(<CategoryInput value="promo" onChange={onChange} />)

    await userEvent.click(document.querySelector('.ant-select-clear') as HTMLElement)

    expect(onChange).toHaveBeenLastCalledWith('')
  })

  it('offers the categories already in use as the person types', async () => {
    render(
      <Form>
        <Form.Item name="category" label="Category">
          <CategoryInput suggestions={['Marketing', 'Welcome']} />
        </Form.Item>
      </Form>
    )

    await userEvent.type(screen.getByRole('combobox'), 'Mar')

    const options = await screen.findAllByRole('option')
    expect(within(options[0]).getByText('Marketing')).toBeInTheDocument()
  })
})
