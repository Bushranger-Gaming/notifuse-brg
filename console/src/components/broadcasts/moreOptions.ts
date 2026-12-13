import { t, plural } from '@lingui/core/macro'
import { samePause } from '../night_pause/nightPause'
import type { NightPauseSetting } from '../../services/api/nightPause'

/**
 * The utm_campaign a broadcast gets from its name: lowercase, every character that is not a
 * letter, a digit or a space turned into an underscore, spaces turned into underscores, runs of
 * underscores folded into one.
 */
export function utmCampaignFromName(name: string): string {
  return name
    .toLowerCase()
    .replace(/[^\w\s]/g, '_') // Replace special characters with underscore
    .replace(/\s+/g, '_') // Replace spaces with underscore
    .replace(/_+/g, '_') // Replace multiple underscores with a single one
}

/** What the "More options" section holds, as far as the one line of its header needs it. */
export interface MoreOptionsState {
  name?: string
  testEnabled?: boolean
  category?: string
  tags?: string[]
  trackingMode?: string
  utm?: { source?: string; medium?: string; campaign?: string }
  /** The utm_source a new broadcast starts with: the TLD of the workspace's website. */
  defaultUtmSource?: string
  /** How many of the two data feeds are switched on. */
  feedsOn: number
  nightPause?: NightPauseSetting
  excludeUnsubscribed?: boolean
}

/**
 * What is set in "More options" and differs from a new broadcast, one short phrase each, in the
 * order of the groups. Empty when nothing is set.
 */
export function moreOptionsSummary(state: MoreOptionsState): string[] {
  const parts: string[] = []

  if (state.testEnabled) parts.push(t`A/B test on`)

  const category = state.category?.trim()
  if (category) parts.push(t`Category: ${category}`)
  const tagCount = state.tags?.length ?? 0
  if (tagCount > 0) parts.push(t`${plural(tagCount, { one: '# tag', other: '# tags' })}`)

  if (state.trackingMode === 'no_tracking') parts.push(t`no tracking`)
  // A field left empty is not set; one that is filled counts when it is not what a new broadcast
  // gets: the website's TLD, "email", and the name of the broadcast turned into a campaign.
  const { source = '', medium = '', campaign = '' } = state.utm ?? {}
  const ownSource = source !== '' && source !== (state.defaultUtmSource ?? '')
  const ownMedium = medium !== '' && medium !== 'email'
  const ownCampaign = campaign !== '' && Boolean(state.name) && campaign !== utmCampaignFromName(state.name ?? '')
  if (ownSource || ownMedium || ownCampaign) parts.push(t`own UTM values`)

  if (state.feedsOn > 0) {
    parts.push(t`${plural(state.feedsOn, { one: '# data feed', other: '# data feeds' })}`)
  }

  const pause = state.nightPause
  if (pause && !samePause(pause, { mode: 'follow' })) {
    if (pause.mode === 'never') parts.push(t`no night pause`)
    else {
      const from = pause.from ?? ''
      const to = pause.to ?? ''
      parts.push(t`night pause ${from} to ${to}`)
    }
  }

  if (state.excludeUnsubscribed === false) parts.push(t`unsubscribed people included`)

  return parts
}

/** The header line: the phrases joined, the first one capitalised. Empty when nothing is set. */
export function moreOptionsLine(state: MoreOptionsState): string {
  const line = moreOptionsSummary(state).join(', ')
  return line.charAt(0).toUpperCase() + line.slice(1)
}

/**
 * Whether the field with this name sits inside "More options". With the A/B test on, the
 * variations (template and sender) are in its group; with it off, the one template and the one
 * sender are on the page itself.
 */
export function isInMoreOptions(name: (string | number)[], testEnabled: boolean): boolean {
  const [head, second] = name
  switch (head) {
    case 'category':
    case 'tags':
    case 'utm_parameters':
    case 'tracking_mode':
    case 'night_pause':
      return true
    case 'audience':
      return second === 'exclude_unsubscribed'
    case 'test_settings':
      return testEnabled || second !== 'variations'
    default:
      return false
  }
}
