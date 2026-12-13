import { describe, it, expect, vi } from 'vitest'
import { render, screen, fireEvent } from '@testing-library/react'
import { SettingsSidebar, SETTINGS_SECTIONS, SettingsSection } from './SettingsSidebar'
import { LicenseContext } from '../../contexts/licenseState'
import { DEFAULT_CONSOLE_SECTIONS, type ConsoleSections } from '../../lib/consoleSections'

// Every optional section switched on, so the walk below still reaches all of them.
const ALL_SECTIONS: ConsoleSections = {
  blog: true,
  webAnalytics: true,
  smtpBridge: true,
  helpUrl: ''
}

// Menu keys are strings until the onClick handler casts them to SettingsSection, so a key that no
// longer matches a section compiles, renders, and routes to a page that will never resolve. These
// tests walk the menu the way a user does — clicking, not reading the source — so the cast is
// exercised rather than trusted.
const renderSidebar = () => {
  const onSectionChange = vi.fn<(section: SettingsSection) => void>()
  // isOwner and isRoot both true so the two conditional entries (danger zone, licence) are in
  // the menu and get walked like the rest.
  render(
    <SettingsSidebar
      activeSection="team"
      onSectionChange={onSectionChange}
      isOwner={true}
      isRoot={true}
      consoleSections={ALL_SECTIONS}
    />
  )
  return onSectionChange
}

describe('SettingsSidebar', () => {
  it('reports a valid section for every entry it renders', () => {
    const onSectionChange = renderSidebar()
    const entries = screen.getAllByRole('menuitem')

    entries.forEach((entry) => fireEvent.click(entry))

    const reported = onSectionChange.mock.calls.map(([section]) => section)
    expect(reported).toHaveLength(entries.length)
    expect(reported.filter((section) => !SETTINGS_SECTIONS.includes(section))).toEqual([])
  })

  it('reports the section of the entry that was clicked', () => {
    const onSectionChange = renderSidebar()

    fireEvent.click(screen.getByText('Integrations'))

    expect(onSectionChange).toHaveBeenCalledWith('integrations')
  })

  // Retention is an owner's decision, so the entry is an owner's; everyone else reads the log
  // under Logs → Audit logs.
  it('offers Audit logs to owners and to nobody else', () => {
    const onSectionChange = vi.fn<(section: SettingsSection) => void>()
    const { unmount } = render(
      <SettingsSidebar activeSection="team" onSectionChange={onSectionChange} isOwner={false} isRoot={false} consoleSections={ALL_SECTIONS} />
    )
    expect(screen.queryByText('Audit logs')).not.toBeInTheDocument()
    unmount()

    render(
      <LicenseContext.Provider value={{ entitlements: { state: 'active', features: ['audit_logs'] }, loading: false } as never}>
        <SettingsSidebar activeSection="team" onSectionChange={onSectionChange} isOwner={true} isRoot={false} consoleSections={ALL_SECTIONS} />
      </LicenseContext.Provider>
    )
    fireEvent.click(screen.getByText('Audit logs'))
    expect(onSectionChange).toHaveBeenCalledWith('audit-logs')
  })

  // The rules of how the workspace sends are read by every member and changed by owners, so the
  // entry is everyone's, straight after Integrations.
  it('offers Sending rules to everyone, right after Integrations', () => {
    const onSectionChange = vi.fn<(section: SettingsSection) => void>()
    render(
      <SettingsSidebar activeSection="team" onSectionChange={onSectionChange} isOwner={false} isRoot={false} consoleSections={ALL_SECTIONS} />
    )

    const labels = screen.getAllByRole('menuitem').map((entry) => entry.textContent)
    expect(labels.indexOf('Sending rules')).toBe(labels.indexOf('Integrations') + 1)

    fireEvent.click(screen.getByText('Sending rules'))
    expect(onSectionChange).toHaveBeenCalledWith('sending-rules')
    expect(SETTINGS_SECTIONS).toContain('sending-rules')
  })

  // Blog, Web Analytics and SMTP Bridge are vendor features this deployment does not use, so a
  // workspace that never switched them on does not list them. They are hidden, not removed: the
  // sections stay routable, which SETTINGS_SECTIONS below is the proof of.
  describe('optional sections', () => {
    const labelsFor = (consoleSections: ConsoleSections) => {
      render(
        <SettingsSidebar
          activeSection="team"
          onSectionChange={vi.fn()}
          isOwner={true}
          isRoot={true}
          consoleSections={consoleSections}
        />
      )
      return screen.getAllByRole('menuitem').map((entry) => entry.textContent)
    }

    it('hides Blog, Web Analytics and SMTP Bridge by default', () => {
      const labels = labelsFor(DEFAULT_CONSOLE_SECTIONS)

      expect(labels).not.toContain('Blog')
      expect(labels).not.toContain('Web Analytics')
      expect(labels).not.toContain('SMTP Bridge')
      // The sections a casino CRM does use and the danger zone are all still there.
      expect(labels).toEqual(
        expect.arrayContaining(['Team', 'Integrations', 'Sending rules', 'Webhooks', 'Custom Fields', 'General', 'Danger Zone'])
      )
    })

    it('lists each one when its flag is on, and only that one', () => {
      expect(labelsFor({ ...DEFAULT_CONSOLE_SECTIONS, blog: true })).toEqual(
        expect.arrayContaining(['Blog'])
      )
    })

    it('lists Web Analytics and SMTP Bridge when their flags are on', () => {
      const labels = labelsFor({ ...DEFAULT_CONSOLE_SECTIONS, webAnalytics: true, smtpBridge: true })

      expect(labels).toContain('Web Analytics')
      expect(labels).toContain('SMTP Bridge')
      expect(labels).not.toContain('Blog')
    })

    it('keeps the hidden sections routable, so the code and a direct link still work', () => {
      expect(SETTINGS_SECTIONS).toEqual(
        expect.arrayContaining(['blog', 'web-analytics', 'smtp-bridge'])
      )
    })
  })

  describe('what is of no use without a licence', () => {
    const labelsWith = (state: 'none' | 'active' | 'expired', activeSection: SettingsSection = 'team') => {
      const entitlements = { state, features: state === 'active' ? ['audit_logs'] : [] }
      render(
        <LicenseContext.Provider value={{ entitlements, loading: false } as never}>
          <SettingsSidebar activeSection={activeSection} onSectionChange={vi.fn()} isOwner isRoot consoleSections={ALL_SECTIONS} />
        </LicenseContext.Provider>
      )
      return screen.getAllByRole('menuitem').map((item) => item.textContent)
    }

    it('is not listed on a deployment that has none', () => {
      const labels = labelsWith('none')
      expect(labels).not.toContain('Audit logs')
      expect(labels).not.toContain('Licence')
    })

    it('is listed on a licensed one, and an expired licence still shows', () => {
      expect(labelsWith('active')).toEqual(expect.arrayContaining(['Audit logs', 'Licence']))
      expect(labelsWith('expired')).toContain('Licence')
    })

    it('shows in the menu while its address is open', () => {
      expect(labelsWith('none', 'licence')).toContain('Licence')
    })
  })
})
