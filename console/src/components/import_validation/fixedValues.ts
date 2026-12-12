import type { ContactFieldOption } from '../contacts/useContactFields'
import { normalizeHeader } from './headerNames'

/** What the flows need on every person they email: a flow only emails people with these three values (the labels the workspace gives the fields). */
const FLOW_VALUES = [
  { label: 'selfexcluded', value: 'false' },
  { label: 'marketingallowed', value: 'true' },
  { label: 'accountdisabled', value: 'false' }
]

export interface FixedValue {
  /** The contact field. */
  key: string
  /** The workspace's own label for it. */
  label: string
  /** The text it is set to. */
  value: string
}

/**
 * The values a cold import sets for everybody in the file: those of the three fields the flows read
 * (found by the workspace's own labels, and only text fields) that no column of the file is matched
 * to. A workspace without such a field, or a file that fills it, has nothing to set for it.
 */
export function flowValuesMissing(
  fields: ReadonlyArray<ContactFieldOption>,
  mappings: Record<string, string>
): FixedValue[] {
  const missing: FixedValue[] = []
  for (const wanted of FLOW_VALUES) {
    const field = fields.find((candidate) => candidate.key.startsWith('custom_string_') && normalizeHeader(candidate.label) === wanted.label)
    if (field && !mappings[field.key]) missing.push({ key: field.key, label: field.label, value: wanted.value })
  }
  return missing
}
