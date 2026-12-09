import { Button, Typography } from 'antd'
import { useLingui } from '@lingui/react/macro'

const { Title, Paragraph } = Typography

interface FilteredEmptyProps {
  /** What was filtered out, e.g. "No lists match these filters". */
  title: string
  /** Puts every filter of the page back to its default. */
  onClear: () => void
}

/**
 * The answer of a list page when its filters match nothing: what happened, and the way
 * out. One component for every list page, so no filtered view ends in a dead end with
 * only a title.
 */
export function FilteredEmpty({ title, onClear }: FilteredEmptyProps) {
  const { t } = useLingui()
  return (
    <div className="text-center py-12" data-testid="filtered-empty">
      <Title level={4} type="secondary">
        {title}
      </Title>
      <Paragraph type="secondary">{t`Try changing or clearing the filters.`}</Paragraph>
      <div className="mt-4">
        <Button onClick={onClear}>{t`Clear filters`}</Button>
      </div>
    </div>
  )
}
