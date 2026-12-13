import type { EmailValidationGroupSettings } from '../../services/api/workspace'
import type { Waiting } from './useWaitingPeople'
import { DEFAULT_GROUP_PACE_PER_MINUTE } from './providerChoices'

type Groups = Record<string, EmailValidationGroupSettings> | undefined

/** The bounds of a group's own checks a minute (the server's 1 to 60; 0 means "keep the stored one"). */
export const MIN_GROUP_PACE_PER_MINUTE = 1
export const MAX_GROUP_PACE_PER_MINUTE = 60

/**
 * The groups without a field of their own here. Microsoft is asked at its own pace, which sits
 * under its choice above; Yahoo cannot be checked at all, so it has nothing to pace. Every group
 * not in these sets gets a field, whatever the server names: a new group needs no change here.
 */
const NOTE_INSTEAD_OF_FIELD: ReadonlySet<string> = new Set(['microsoft'])
const NOTHING_AT_ALL: ReadonlySet<string> = new Set(['yahoo'])

/** What stands in while the validator's status does not name the groups (loading, unreadable, a new integration). */
const STAND_INS: readonly string[] = ['gmail', 'apple', 'microsoft', 'other']

/** One row of the group: `field` false means the one line that stands for Microsoft instead. */
export interface PaceRow {
  group: string
  field: boolean
}

/** The order of the rows: Gmail, Apple, Microsoft, then any group this console does not know in alphabetical order, other last. */
const rowOrder = (group: string): [number, string] => {
  if (group === 'gmail') return [0, '']
  if (group === 'apple') return [1, '']
  if (group === 'microsoft') return [2, '']
  if (group === 'other') return [4, '']
  return [3, group]
}

/**
 * The rows to show: every group the validator's status names and every group the stored settings
 * hold, joined with anything a person already typed (a field must not lose its text when the
 * status arrives). While the status loads, cannot be read, or names nothing (a new integration),
 * Gmail, Apple, Microsoft's line and other stand in, so no row moves when the status arrives. Yahoo never shows; Microsoft is one line without a field.
 */
export function paceRows(waiting: Waiting, stored: Groups, typed: Record<string, number | null>): PaceRow[] {
  const named = waiting.kind === 'ready' ? Object.keys(waiting.byGroup) : []
  // A status that names nothing is the hook's own placeholder for a new integration, not a server
  // that knows no group: they stand in for it as well.
  const standingIn = named.length === 0
  const groups = new Set<string>([
    ...(standingIn ? STAND_INS : []),
    ...named,
    ...Object.keys(stored ?? {}),
    ...Object.keys(typed)
  ])
  return [...groups]
    .filter((group) => !NOTHING_AT_ALL.has(group))
    .sort((a, b) => {
      const [rankA, nameA] = rowOrder(a)
      const [rankB, nameB] = rowOrder(b)
      return rankA - rankB || nameA.localeCompare(nameB)
    })
    .map((group) => ({ group, field: !NOTE_INSTEAD_OF_FIELD.has(group) }))
}

/** A whole number from 1 to 60, the bounds included: anything else is refused, never silently corrected. */
export const groupPaceInRange = (value: number | null | undefined): value is number =>
  typeof value === 'number' && Number.isInteger(value) &&
  value >= MIN_GROUP_PACE_PER_MINUTE && value <= MAX_GROUP_PACE_PER_MINUTE

/** The checks a minute in force for a group: the stored number, else 2 (missing, 0 or out of range). */
export const readGroupPace = (group: EmailValidationGroupSettings | undefined): number =>
  groupPaceInRange(group?.pace_per_minute) ? group.pace_per_minute : DEFAULT_GROUP_PACE_PER_MINUTE

/** The first row with a field whose typed number is outside 1 to 60: the field a stopped Save puts in focus. */
export const firstWrongPace = (rows: readonly PaceRow[], typed: Record<string, number | null>): string | null => {
  for (const row of rows) {
    if (row.field && typed[row.group] != null && !groupPaceInRange(typed[row.group])) return row.group
  }
  return null
}

/**
 * What a save puts in `groups` for the paces: only a group whose number was changed to a whole
 * number from 1 to 60, compared with what the stored one reads as. Untouched, emptied and
 * out-of-range fields send nothing. Nothing changed: undefined, so the `groups` key is left out
 * (or filled by the choices alone, see groupsToSave).
 */
export function pacesToSave(
  stored: Groups,
  typed: Record<string, number | null>
): Record<string, Pick<EmailValidationGroupSettings, 'pace_per_minute'>> | undefined {
  const changed: Record<string, Pick<EmailValidationGroupSettings, 'pace_per_minute'>> = {}
  for (const [group, value] of Object.entries(typed)) {
    if (!groupPaceInRange(value)) continue
    const held = stored?.[group]?.pace_per_minute
    // A stored number out of range shows as 2, but the server refuses every save that carries it over: typing 2 repairs it.
    const broken = Boolean(held) && !groupPaceInRange(held)
    if (value === readGroupPace(stored?.[group]) && !broken) continue
    changed[group] = { pace_per_minute: value }
  }
  return Object.keys(changed).length > 0 ? changed : undefined
}

/** A save the server refused over one group's pace: the group it names, and its sentence. */
export interface PaceRefusal {
  group: string
  sentence: string
}

// How the server words the wrapper of a settings refusal, and the sentence of a pace it refuses.
const REFUSAL_LEAD = 'invalid email validation settings: '
const REFUSED_PACE = /^the pace of provider group (\S+) must be (.+)$/

/**
 * The refusal of a group's pace in an error of onSave, when there is one: the sentence is the
 * server's own ("the pace of provider group gmail must be between 0 and 60"), shown under the
 * group's field. Anything else reads as null, and the save's failure keeps its usual words.
 */
export function paceRefusalOf(error: unknown): PaceRefusal | null {
  if (!(error instanceof Error) || error.message === '') return null
  const sentence = error.message.startsWith(REFUSAL_LEAD) ? error.message.slice(REFUSAL_LEAD.length) : error.message
  const refused = REFUSED_PACE.exec(sentence)
  return refused ? { group: refused[1], sentence } : null
}
