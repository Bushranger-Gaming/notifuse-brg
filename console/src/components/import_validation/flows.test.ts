import { describe, it, expect } from 'vitest'
import { flowsForImport, startsLiveFlows } from './flows'
import { flow } from './fixtures'

const COLD = 'list-cold'
const CROSS = 'list-cross'
const OTHER = 'list-other'
const names = (flows: { name: string }[]) => flows.map((f) => f.name)

describe('flowsForImport', () => {
  it('starts a live flow whose trigger is joining a chosen list', () => {
    const result = flowsForImport([flow('Cold campaign', 'live', { event_kind: 'list.subscribed', list_id: COLD })], [COLD], { updatesExisting: false })
    expect(names(result.starts)).toEqual(['Cold campaign'])
    expect(result.starts[0]).toMatchObject({ trigger: 'joins_list', listId: COLD, status: 'live' })
    expect(startsLiveFlows(result)).toBe(true)
  })

  it('says a paused flow on a chosen list will not get the people added now', () => {
    const result = flowsForImport([flow('Cross-sell', 'paused', { event_kind: 'list.subscribed', list_id: CROSS })], [CROSS], { updatesExisting: false })
    expect(names(result.paused)).toEqual(['Cross-sell'])
    expect(result.starts).toEqual([])
    expect(startsLiveFlows(result)).toBe(false)
  })

  it('says a draft starts nobody', () => {
    const result = flowsForImport([flow('Welcome', 'draft', { event_kind: 'list.subscribed', list_id: COLD })], [COLD], { updatesExisting: false })
    expect(names(result.drafts)).toEqual(['Welcome'])
    expect(result.starts).toEqual([])
  })

  it('sorts a flow on only one of several chosen lists in, and a flow on a list that was not chosen out', () => {
    const result = flowsForImport(
      [
        flow('On cold', 'live', { event_kind: 'list.subscribed', list_id: COLD }),
        flow('On cross', 'paused', { event_kind: 'list.subscribed', list_id: CROSS }),
        flow('On other', 'live', { event_kind: 'list.subscribed', list_id: OTHER })
      ],
      [COLD, CROSS],
      { updatesExisting: false }
    )
    expect(names(result.starts)).toEqual(['On cold'])
    expect(names(result.paused)).toEqual(['On cross'])
    expect([...names(result.mayStart), ...names(result.drafts)]).toEqual([])
  })

  it('starts a live flow triggered by a contact being created, whatever the lists, and names a paused one', () => {
    const automations = [
      flow('Welcome everyone', 'live', { event_kind: 'contact.created' }),
      flow('Paused on create', 'paused', { event_kind: 'contact.created' })
    ]
    const result = flowsForImport(automations, [], { updatesExisting: false })
    expect(names(result.starts)).toEqual(['Welcome everyone'])
    expect(result.starts[0].trigger).toBe('contact_created')
    expect(names(result.paused)).toEqual(['Paused on create'])
  })

  it('says a live flow triggered by joining a segment may start, and a paused one is not named', () => {
    const result = flowsForImport(
      [
        flow('Segment flow', 'live', { event_kind: 'segment.joined', segment_id: 's1' }),
        flow('Paused segment flow', 'paused', { event_kind: 'segment.joined', segment_id: 's2' })
      ],
      [COLD],
      { updatesExisting: false }
    )
    expect(names(result.mayStart)).toEqual(['Segment flow'])
    expect(result.starts).toEqual([])
    expect(result.paused).toEqual([])
    // It still counts as a flow that can send email because of the import.
    expect(startsLiveFlows(result)).toBe(true)
  })

  it('says a live flow on rejoining or confirming a chosen list may start, for people who left or had not confirmed', () => {
    const result = flowsForImport(
      [
        flow('Win back', 'live', { event_kind: 'list.resubscribed', list_id: COLD }),
        flow('Confirmed', 'live', { event_kind: 'list.confirmed', list_id: COLD }),
        flow('Win back elsewhere', 'live', { event_kind: 'list.resubscribed', list_id: OTHER })
      ],
      [COLD],
      { updatesExisting: false }
    )
    expect(names(result.mayStart)).toEqual(['Confirmed', 'Win back'])
  })

  it('counts a contact-updated flow only when the import writes to people already in the CRM', () => {
    const automations = [flow('On update', 'live', { event_kind: 'contact.updated' })]
    expect(flowsForImport(automations, [COLD], { updatesExisting: false }).mayStart).toEqual([])
    expect(names(flowsForImport(automations, [COLD], { updatesExisting: true }).mayStart)).toEqual(['On update'])
  })

  it('ignores triggers an import never fires, flows with no trigger and deleted flows', () => {
    const result = flowsForImport(
      [
        flow('Opened', 'live', { event_kind: 'email.opened' }),
        flow('Custom', 'live', { event_kind: 'custom_event' }),
        flow('Left', 'live', { event_kind: 'list.unsubscribed', list_id: COLD }),
        flow('Deleted', 'live', { event_kind: 'list.subscribed', list_id: COLD }, { deleted_at: '2026-12-02T00:00:00Z' }),
        flow('No trigger', 'live', { event_kind: 'contact.created' }, { trigger: undefined })
      ],
      [COLD],
      { updatesExisting: false }
    )
    expect(result).toEqual({ starts: [], mayStart: [], paused: [], drafts: [] })
    expect(startsLiveFlows(result)).toBe(false)
    expect(startsLiveFlows(null)).toBe(false)
  })

  it('reads no flows as nothing to say, with every bucket empty', () => {
    expect(flowsForImport([], [COLD, CROSS], { updatesExisting: false })).toEqual({ starts: [], mayStart: [], paused: [], drafts: [] })
  })
})
