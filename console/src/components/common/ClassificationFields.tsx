import { useEffect, useRef, useState } from 'react'
import { AutoComplete, Input, Select } from 'antd'
import { useLingui } from '@lingui/react/macro'
import { plural } from '@lingui/core/macro'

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

function sameTags(a: string[], b: string[] | null): boolean {
  return b !== null && a.length === b.length && a.every((tag, index) => tag === b[index])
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
      // Clearing the field hands back undefined; a category that is cleared is an empty one
      onChange={(next: string | undefined) => onChange?.(next ?? '')}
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
  // The over-long tags that were just refused, so the person can see what was dropped
  const [refusedTags, setRefusedTags] = useState<string[]>([])
  const tags = value ?? []
  // What this field last handed to its parent. A value with other tags came from outside (another
  // record opened in a drawer that stayed mounted): the warning about the old one goes. Compared by
  // the tags, not by the array: a parent that normalises or copies what it was given hands back a
  // new array of the same tags, and that must not clear the warning the person has not read yet.
  const lastEmitted = useRef<string[] | null>(null)
  useEffect(() => {
    if (!sameTags(value ?? [], lastEmitted.current)) setRefusedTags([])
  }, [value])

  const handleChange = (next: string[]) => {
    const normalized = normalizeTags(next)
    const kept = normalized.filter((tag) => Array.from(tag).length <= MAX_TAG_LENGTH)
    setRefusedTags(normalized.filter((tag) => Array.from(tag).length > MAX_TAG_LENGTH))
    lastEmitted.current = kept
    onChange?.(kept)
  }

  const full = tags.length >= MAX_TAGS
  // The one tag that was refused, when it was one, named in the hint
  const refused = refusedTags[0] ?? ''

  const hint =
    refusedTags.length === 1
      ? t`A tag can have at most ${MAX_TAG_LENGTH} characters, so "${refused}" was not added.`
      : refusedTags.length > 1
        ? t`${plural(refusedTags.length, {
            one: '# tag was not added: a tag can have at most 32 characters.',
            other: '# tags were not added: a tag can have at most 32 characters.'
          })}`
        : full
          ? t`Up to ${MAX_TAGS} tags: remove one to add another.`
          : t`Press Enter, comma or space to add a tag. Tags are saved in lowercase.`

  return (
    <div>
      <Select
        id={id}
        mode="tags"
        value={tags}
        onChange={handleChange}
        onBlur={() => setRefusedTags([])}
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
        className={`text-xs mt-1 ${refusedTags.length > 0 ? 'text-red-600' : 'text-gray-500'}`}
        data-testid="tags-hint"
      >
        {hint}
      </div>
    </div>
  )
}
