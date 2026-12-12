import type { EmailValidationGroupSettings } from '../../services/api/workspace'

/** The two providers whose handling is a choice. Every other provider is always checked. */
export type Provider = 'microsoft' | 'yahoo'
export type Choice = 'check' | 'pause' | 'off'
export type Choices = Record<Provider, Choice>

export const PROVIDERS: readonly Provider[] = ['microsoft', 'yahoo']

/**
 * Yahoo says yes to every address (10 of 10 made-up ones, measured 12 Dec), so a check tells us nothing and the server
 * refuses every checking method for it. Check stays unavailable for good.
 */
export const canCheck = (provider: Provider): boolean => provider !== 'yahoo'

const isCheckingMethod = (method: EmailValidationGroupSettings['method']): boolean =>
  method === 'smtp' || method === 'browser'

type Groups = Record<string, EmailValidationGroupSettings> | undefined

/** The most checks a minute a provider group is asked when it has no pace of its own (internal/domain: EmailValidationDefaultGroupPacePerMinute). */
export const DEFAULT_GROUP_PACE_PER_MINUTE = 2
/** The bounds of the pace between two checks, in minutes (the server's 60 to 3600 seconds). */
export const MIN_PACE_MINUTES = 1
export const MAX_PACE_MINUTES = 60

/** The pace between two checks of a stored group, in minutes; null when it has none (0 or absent: the pace per minute applies). */
export const storedPaceMinutes = (group: EmailValidationGroupSettings | undefined): number | null =>
  group?.seconds_between_checks && group.seconds_between_checks > 0 ? group.seconds_between_checks / 60 : null

/** The line of how long the waiting people take is said only at a pace of its own and with a known number above zero. */
export const paceTakesShown = (minutes: number | null, people: number | null): boolean =>
  minutes !== null && minutes > 0 && Boolean(people)

/** The checks a minute that apply while a group has no pace between checks: its own pace per minute, else the server's default. */
export const fallbackPerMinute = (group: EmailValidationGroupSettings | undefined): number =>
  group?.pace_per_minute && group.pace_per_minute > 0 ? group.pace_per_minute : DEFAULT_GROUP_PACE_PER_MINUTE

/**
 * The choice a stored group stands for. Paused wins over the method. Otherwise: no method (both providers ship off) and
 * "off" are Off, Microsoft with smtp or browser is Check, and anything else for Yahoo (an old stored method) is Off.
 */
export function readChoice(provider: Provider, group: EmailValidationGroupSettings | undefined): Choice {
  if (group?.paused === true) return 'pause'
  if (provider === 'microsoft' && isCheckingMethod(group?.method)) return 'check'
  return 'off'
}

export const readChoices = (groups: Groups): Choices => ({
  microsoft: readChoice('microsoft', groups?.microsoft),
  yahoo: readChoice('yahoo', groups?.yahoo)
})

/** The providers whose Off is newly chosen: it was Check or Pause when the form opened. */
export const newlyOff = (stored: Choices, choices: Choices): Provider[] =>
  PROVIDERS.filter((provider) => choices[provider] === 'off' && stored[provider] !== 'off')

/**
 * What a save puts in `groups`: only the providers whose choice changed, and only method and paused. The server keeps
 * everything a save does not name. Pause leaves the method alone, and Check leaves a stored checking method alone.
 * The pace between Microsoft's checks (in minutes, null for none) is sent only while Check is chosen and only when it
 * was changed; with Pause or Off it is not shown, so it is kept. Nothing changed: no `groups` at all.
 */
export function groupsToSave(
  stored: Groups,
  choices: Choices,
  paceMinutes?: number | null
): Record<string, EmailValidationGroupSettings> | undefined {
  const changed: Record<string, EmailValidationGroupSettings> = {}
  for (const provider of PROVIDERS) {
    const choice = choices[provider]
    const group = stored?.[provider]
    if (choice === readChoice(provider, group)) continue
    if (choice === 'pause') changed[provider] = { paused: true }
    else if (choice === 'off') changed[provider] = { method: 'off', paused: false }
    else changed[provider] = isCheckingMethod(group?.method) ? { paused: false } : { method: 'browser', paused: false }
  }
  if (choices.microsoft === 'check' && paceMinutes !== undefined && paceMinutes !== storedPaceMinutes(stored?.microsoft)) {
    const seconds = paceMinutes === null ? 0 : Math.round(paceMinutes * 60)
    changed.microsoft = {
      ...changed.microsoft,
      seconds_between_checks: seconds === 0 ? 0 : Math.min(MAX_PACE_MINUTES * 60, Math.max(MIN_PACE_MINUTES * 60, seconds))
    }
  }
  return Object.keys(changed).length > 0 ? changed : undefined
}
