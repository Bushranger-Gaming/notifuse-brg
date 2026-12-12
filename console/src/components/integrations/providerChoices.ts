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
 * Nothing changed: no `groups` at all.
 */
export function groupsToSave(
  stored: Groups,
  choices: Choices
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
  return Object.keys(changed).length > 0 ? changed : undefined
}
