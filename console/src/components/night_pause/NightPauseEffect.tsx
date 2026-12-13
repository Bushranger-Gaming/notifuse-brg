import type { ReactNode } from 'react'
import { useLingui } from '@lingui/react/macro'
import { plural } from '@lingui/core/macro'
import { cityOf } from '../settings/warmupRules'
import { formatInTimezone } from '../../lib/workspaceTimezone'
import { hourInUtc, pauseOf } from './nightPause'
import { usePauseWords } from './usePauseWords'
import type {
  NightPauseInForce,
  NightPauseItem,
  NightPauseKind,
  NightPauseRule,
  NightPauseSetting
} from '../../services/api/nightPause'

/** A quiet box with a title and lines, as the pause's facts are shown. */
export function PauseFacts({ title, children, testId }: { title: string; children: ReactNode; testId?: string }) {
  return (
    <div className="rounded bg-[#f3f4f6] px-3 py-2 text-xs leading-[18px] text-[#1e1e1e]" data-testid={testId}>
      <div className="font-medium text-[#4b5563]">{title}</div>
      <div className="mt-0.5 space-y-0.5">{children}</div>
    </div>
  )
}

interface NightPauseEffectProps {
  kind: NightPauseKind | 'workspace'
  setting: NightPauseSetting
  rule: NightPauseRule
  /** The setting on the page is not the saved one: the box says what saving it does. */
  edited: boolean
  /** The server's answer for the saved setting. */
  inForce?: NightPauseInForce
  /** Everything else with a pause of its own. */
  items?: NightPauseItem[]
}

/** How many senders are named one by one. */
const NAMED = 3

/** What a pause does and where it comes from: in force now, or after saving. */
export function NightPauseEffect({ kind, setting, rule, edited, inForce, items = [] }: NightPauseEffectProps) {
  const { t } = useLingui()
  const words = usePauseWords()
  const pause = pauseOf(setting, rule)
  const { from, to } = pause
  const paused = pause.mode === 'hours'
  const follows = kind !== 'workspace' && setting.mode === 'follow'
  const lines: string[] = []

  if (kind === 'workspace') {
    if (from && to) {
      const city = cityOf(rule.time_zone)
      const fromUtc = hourInUtc(from, rule.time_zone)
      const toUtc = hourInUtc(to, rule.time_zone)
      lines.push(
        fromUtc === from
          ? t`Pauses ${from} to ${to} UTC.`
          : t`Pauses ${from} to ${to} ${city} time (${fromUtc} to ${toUtc} UTC).`
      )
    } else lines.push(t`Never pauses.`)
  } else if (follows) {
    lines.push(paused ? t`Pauses ${from} to ${to}, from Sending rules.` : t`Never pauses, from Sending rules.`)
  } else if (kind === 'sender') {
    lines.push(paused ? t`Pauses ${from} to ${to}, set on this sender.` : t`Never pauses, set on this sender.`)
  } else if (kind === 'automation') {
    lines.push(paused ? t`Pauses ${from} to ${to}, set on this flow.` : t`Never pauses, set on this flow.`)
  } else {
    lines.push(paused ? t`Pauses ${from} to ${to}, set on this broadcast.` : t`Never pauses, set on this broadcast.`)
  }

  if (!edited && inForce?.paused_now && inForce.resumes_at) {
    const until = formatInTimezone(inForce.resumes_at, rule.time_zone, 'HH:mm')
    lines.push(t`It is night now: emails wait until ${until}.`)
  }

  if (kind === 'automation' || kind === 'broadcast') {
    if (!paused) lines.push(t`Its emails go on at night, within the daily limit and the 5% stop of the sender.`)
    if (follows) {
      const senders = items.filter((item) => item.type === 'sender')
      for (const sender of senders.slice(0, NAMED)) {
        const domain = sender.name
        const does = words(pauseOf(sender.night_pause, rule))
        lines.push(t`${domain} has its own setting: ${does}. Emails sent from it follow that.`)
      }
      const more = senders.length - NAMED
      if (more > 0) lines.push(t`${plural(more, { one: '# more sender has its own setting.', other: '# more senders have their own setting.' })}`)
    }
  }
  if (kind === 'sender') {
    const names = items.filter((item) => item.type !== 'sender').map((item) => item.name).join(', ')
    if (names !== '') lines.push(t`Flows and broadcasts with their own setting keep it, also from this sender: ${names}.`)
  }

  return (
    <PauseFacts title={edited ? t`After saving` : t`In force now`} testId="night-pause-effect">
      {lines.map((line) => (
        <p key={line} className="!m-0 break-words">
          {line}
        </p>
      ))}
    </PauseFacts>
  )
}
