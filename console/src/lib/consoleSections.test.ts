import { describe, it, expect } from 'vitest'
import { DEFAULT_CONSOLE_SECTIONS, getConsoleSections } from './consoleSections'

describe('getConsoleSections', () => {
  it('hides every optional section and has no help link for a workspace that never saved the block', () => {
    expect(getConsoleSections(undefined)).toEqual(DEFAULT_CONSOLE_SECTIONS)
    expect(getConsoleSections({})).toEqual({ blog: false, webAnalytics: false, smtpBridge: false, helpUrl: '' })
    expect(getConsoleSections({ console: null })).toEqual(DEFAULT_CONSOLE_SECTIONS)
  })

  it('reads each flag on its own', () => {
    expect(
      getConsoleSections({ console: { show_blog: true, show_web_analytics: false, show_smtp_bridge: false } })
    ).toMatchObject({ blog: true, webAnalytics: false, smtpBridge: false })
    expect(
      getConsoleSections({ console: { show_blog: false, show_web_analytics: true, show_smtp_bridge: true } })
    ).toMatchObject({ blog: false, webAnalytics: true, smtpBridge: true })
  })

  it('treats anything but true as off', () => {
    const odd = { show_blog: 'yes', show_web_analytics: 1, show_smtp_bridge: null } as never
    expect(getConsoleSections({ console: odd })).toMatchObject({ blog: false, webAnalytics: false, smtpBridge: false })
  })

  it('carries the help link, trimmed, and none when it is blank', () => {
    const base = { show_blog: false, show_web_analytics: false, show_smtp_bridge: false }
    expect(getConsoleSections({ console: { ...base, help_url: '  https://wiki.example.invalid/help ' } }).helpUrl).toBe(
      'https://wiki.example.invalid/help'
    )
    expect(getConsoleSections({ console: { ...base, help_url: '   ' } }).helpUrl).toBe('')
    expect(getConsoleSections({ console: base }).helpUrl).toBe('')
  })
})
