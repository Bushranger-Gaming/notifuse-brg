import { useState } from 'react'
import { AutoComplete, Input, Select } from 'antd'
import { useLingui } from '@lingui/react/macro'

// What the server accepts (internal/domain/classification.go): one category of up to 64
// characters, and up to 20 tags of up to 32 characters each, stored lowercase, trimmed and
// without duplicates. The fields below enforce the same limits, so a form never submits
// what the server would refuse.
export const MAX_CATEGORY_LENGTH = 64
export const MAX_TAGS = 20
export const MAX_TAG_LENGTH = 32

/** Tags as they are stored: trimmed, lowercase, no empty entries, no duplicates, in order. */
export function normalizeTags(tags: string[]): string[] {
  const seen = new Set<string>()
  const normalized: string[] = []
  for (const tag of tags) {
    const clean = tag.trim().toLowerCase()
    if (clean === '' || seen.has(clean)) continue
    seen.add(clean)
    normalized.push(clean)
  }
  return normalized
}

interface CategoryInputProps {
  value?: string
  onChange?: (value: string) => void
  /** The categories that already exist, offered as the person types. */
  suggestions?: string[]
  id?: string
  disabled?: boolean
}

/**
 * A category field: free text up to the server's limit, with the categories already in
 * use offered as suggestions. Put it in a Form.Item (or pass value and onChange); its
 * label comes from the Form.Item, so it carries no placeholder that repeats it.
 */
export function CategoryInput({ value, onChange, suggestions = [], id, disabled }: CategoryInputProps) {
  return (
    <AutoComplete
      id={id}
      value={value}
      onChange={onChange}
      disabled={disabled}
      allowClear
      options={suggestions.map((suggestion) => ({ value: suggestion }))}
    >
      <Input maxLength={MAX_CATEGORY_LENGTH} />
    </AutoComplete>
  )
}

interface TagsSelectProps {
  value?: string[]
  onChange?: (value: string[]) => void
  /** The tags that already exist, offered as the person types. */
  suggestions?: string[]
  id?: string
  disabled?: boolean
}

/**
 * A tags field that says how it works and keeps to the server's rules: Enter, comma or
 * space adds a tag, tags are lowercased as they are added (so what the chip shows is what
 * is saved), at most 20, each at most 32 characters. A tag that is too long is not added,
 * and the line under the field says so. Put it in a Form.Item (or pass value and onChange).
 */
export function TagsSelect({ value, onChange, suggestions = [], id, disabled }: TagsSelectProps) {
  const { t } = useLingui()
  // The over-long tag that was just refused, named so the person can see what was dropped
  const [refused, setRefused] = useState<string | null>(null)
  const tags = value ?? []

  const handleChange = (next: string[]) => {
    const normalized = normalizeTags(next)
    const tooLong = normalized.find((tag) => Array.from(tag).length > MAX_TAG_LENGTH)
    setRefused(tooLong ?? null)
    onChange?.(normalized.filter((tag) => Array.from(tag).length <= MAX_TAG_LENGTH))
  }

  const full = tags.length >= MAX_TAGS

  return (
    <div>
      <Select
        id={id}
        mode="tags"
        value={tags}
        onChange={handleChange}
        disabled={disabled}
        maxCount={MAX_TAGS}
        open={suggestions.length > 0 ? undefined : false}
        tokenSeparators={[',', ' ']}
        options={suggestions
          .filter((tag) => !tags.includes(tag))
          .map((tag) => ({ value: tag, label: tag }))}
        style={{ width: '100%' }}
      />
      <div
        className={`text-xs mt-1 ${refused !== null ? 'text-red-600' : 'text-gray-500'}`}
        data-testid="tags-hint"
      >
        {refused !== null
          ? t`A tag can have at most ${MAX_TAG_LENGTH} characters, so "${refused}" was not added.`
          : full
            ? t`Up to ${MAX_TAGS} tags: remove one to add another.`
            : t`Press Enter, comma or space to add a tag. Tags are saved in lowercase.`}
      </div>
    </div>
  )
}
