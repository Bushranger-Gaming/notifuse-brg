import { formatCount } from '../../lib/format'

/** A count in a table cell: thousands separators, and digits of equal width so a column of
 * them lines up. */
export function Count({ value }: { value: number | null | undefined }) {
  return <span className="tabular-nums">{formatCount(value)}</span>
}
