import { describe, it, expect } from 'vitest'
import { render, screen } from '@testing-library/react'
import { ClassificationLine } from './ClassificationLine'

describe('ClassificationLine', () => {
  it('shows the category as one tag with a folder, and each tag as a plain tag of its own', () => {
    render(<ClassificationLine category="Marketing" tags={['vip', 'promo']} />)

    const category = screen.getByTestId('classification-category')
    expect(category).toHaveTextContent('Marketing')
    expect(category.querySelector('.anticon-folder')).not.toBeNull()
    const tags = screen.getAllByTestId('classification-tag')
    expect(tags.map((tag) => tag.textContent)).toEqual(['vip', 'promo'])
    // No colour: a colour on a tag means something on these pages
    for (const chip of [category, ...tags]) {
      expect(chip.className).not.toMatch(/ant-tag-(blue|geekblue|cyan|red|volcano|orange|green)/)
    }
  })

  it('shows only the tags when there is no category, and only the category when there are no tags', () => {
    const { rerender } = render(<ClassificationLine tags={['vip']} />)
    expect(screen.queryByTestId('classification-category')).not.toBeInTheDocument()
    expect(screen.getAllByTestId('classification-tag')).toHaveLength(1)

    rerender(<ClassificationLine category="Marketing" />)
    expect(screen.getByTestId('classification-category')).toBeInTheDocument()
    expect(screen.queryAllByTestId('classification-tag')).toHaveLength(0)
  })

  // The API answers "tags": null, not [], for an item that never had tags
  it('copes with null tags and a null category, as the API sends them', () => {
    const { container, rerender } = render(<ClassificationLine category="Marketing" tags={null} />)
    expect(screen.getByTestId('classification-category')).toHaveTextContent('Marketing')
    expect(screen.queryAllByTestId('classification-tag')).toHaveLength(0)

    rerender(<ClassificationLine category={null} tags={null} />)
    expect(container).toBeEmptyDOMElement()
  })

  it('renders nothing when there is neither', () => {
    const { container } = render(<ClassificationLine category="" tags={[]} />)
    expect(container).toBeEmptyDOMElement()
  })
})
