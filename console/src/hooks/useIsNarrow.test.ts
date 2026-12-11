import { describe, it, expect, vi, afterEach } from 'vitest'
import { act, renderHook } from '@testing-library/react'
import { NARROW_BREAKPOINT_PX, useIsNarrow } from './useIsNarrow'

// A matchMedia whose answer a test can change, with the listener the hook registers.
const installMatchMedia = (initial: boolean) => {
  let matches = initial
  const listeners = new Set<() => void>()
  const queries: string[] = []
  vi.mocked(window.matchMedia).mockImplementation((query: string) => {
    queries.push(query)
    return {
      get matches() {
        return matches
      },
      media: query,
      onchange: null,
      addListener: vi.fn(),
      removeListener: vi.fn(),
      addEventListener: (_: string, listener: () => void) => listeners.add(listener),
      removeEventListener: (_: string, listener: () => void) => listeners.delete(listener),
      dispatchEvent: vi.fn()
    } as unknown as MediaQueryList
  })
  return {
    queries,
    listenerCount: () => listeners.size,
    set: (next: boolean) => {
      matches = next
      listeners.forEach((listener) => listener())
    }
  }
}

describe('useIsNarrow', () => {
  afterEach(() => installMatchMedia(false))

  it('is true below 768px and false from 768px up', () => {
    const media = installMatchMedia(true)
    const narrow = renderHook(() => useIsNarrow())
    expect(narrow.result.current).toBe(true)
    narrow.unmount()

    installMatchMedia(false)
    expect(renderHook(() => useIsNarrow()).result.current).toBe(false)

    // The query is the 768px breakpoint, not some other number: 767.98 is the last width that
    // still counts as narrow.
    expect(NARROW_BREAKPOINT_PX).toBe(768)
    expect(media.queries.every((query) => query === '(max-width: 767.98px)')).toBe(true)
  })

  it('answers on the first render, so a phone never paints the desktop shell', () => {
    installMatchMedia(true)
    const seen: boolean[] = []
    renderHook(() => {
      const narrow = useIsNarrow()
      seen.push(narrow)
      return narrow
    })

    expect(seen[0]).toBe(true)
  })

  it('follows the viewport as it crosses the breakpoint, and lets go of the listener on unmount', () => {
    const media = installMatchMedia(false)
    const { result, unmount } = renderHook(() => useIsNarrow())
    expect(result.current).toBe(false)

    act(() => media.set(true))
    expect(result.current).toBe(true)

    act(() => media.set(false))
    expect(result.current).toBe(false)

    expect(media.listenerCount()).toBe(1)
    unmount()
    expect(media.listenerCount()).toBe(0)
  })
})
