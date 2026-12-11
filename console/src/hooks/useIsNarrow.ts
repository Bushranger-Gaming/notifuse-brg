import { useEffect, useState } from 'react'

/** The width below which the shell swaps its side navigation for a drawer: antd's `md` breakpoint. */
export const NARROW_BREAKPOINT_PX = 768

const NARROW_QUERY = `(max-width: ${NARROW_BREAKPOINT_PX - 0.02}px)`

const matchesNarrow = (): boolean =>
  typeof window !== 'undefined' && typeof window.matchMedia === 'function'
    ? window.matchMedia(NARROW_QUERY).matches
    : false

/**
 * True while the viewport is narrower than 768px.
 *
 * Read from matchMedia on the first render rather than in an effect, so a phone never paints the
 * desktop shell for a frame before the drawer takes its place.
 */
export function useIsNarrow(): boolean {
  const [narrow, setNarrow] = useState<boolean>(matchesNarrow)

  useEffect(() => {
    if (typeof window.matchMedia !== 'function') return
    const query = window.matchMedia(NARROW_QUERY)
    const onChange = () => setNarrow(query.matches)
    onChange()
    query.addEventListener('change', onChange)
    return () => query.removeEventListener('change', onChange)
  }, [])

  return narrow
}
