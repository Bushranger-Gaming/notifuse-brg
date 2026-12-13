import type { EmailValidationMicrosoftMailServer } from '../../services/api/workspace'

/** The checks a minute by the mail server when nothing is stored (the server's own default, and the standard). */
export const DEFAULT_MAIL_SERVER_CHECKS_PER_MINUTE = 2
/** The bounds of the checks a minute by the mail server: all mail servers together get at most 16, Gmail included (4 for each checker server). */
export const MIN_MAIL_SERVER_CHECKS_PER_MINUTE = 1
export const MAX_MAIL_SERVER_CHECKS_PER_MINUTE = 16
/** The checks a minute over all providers together, Microsoft's web page apart: the bounds and what nothing stored means. */
export const MIN_MAIL_LANE_PER_MINUTE = 1
export const MAX_MAIL_LANE_PER_MINUTE = 16
export const DEFAULT_MAIL_LANE_PER_MINUTE = 4
export const MAX_SPECIAL_TEXT_LENGTH = 200
/** The lower bound of the special reply's text, the same bound the server sets a text with. */
export const MIN_SPECIAL_TEXT_LENGTH = 10
/** What an empty text stands for on the server. Shown as the placeholder only: it is Microsoft's own wording, never translated. */
export const STANDARD_SPECIAL_TEXT = 'belong to multiple regions'

/** The six whole numbers of "When Microsoft stops answering", in the order they are shown. */
export type RestField = 'firstRest' | 'longestRest' | 'secondTry' | 'askAgain' | 'refusals' | 'controlEvery'
export const REST_FIELDS: readonly RestField[] = ['firstRest', 'longestRest', 'secondTry', 'askAgain', 'refusals', 'controlEvery']

/** What happens to a person refused twice while nothing showed that Microsoft answered honestly. */
export type Unconfirmed = 'leave_out' | 'add_unchecked'

/** What each of the six goes by on the wire. */
const REST_WIRE = {
  firstRest: 'first_rest_hours',
  longestRest: 'longest_rest_hours',
  secondTry: 'second_try_hours',
  askAgain: 'ask_again_hours',
  refusals: 'refusals_in_a_row',
  controlEvery: 'control_every'
} as const satisfies Record<RestField, keyof EmailValidationMicrosoftMailServer>

/** What a stored number that is missing, 0 or out of range counts as: the server's own defaults. */
export const REST_DEFAULTS: Record<RestField, number> = {
  firstRest: 12,
  longestRest: 48,
  secondTry: 12,
  askAgain: 12,
  refusals: 6,
  controlEvery: 50
}
export const DEFAULT_UNCONFIRMED: Unconfirmed = 'leave_out'

/** The bounds of each number. The longest rest has no fixed lower bound: it is the first rest, see restBounds. */
const REST_LIMITS: Record<RestField, { min: number; max: number }> = {
  firstRest: { min: 1, max: 48 },
  longestRest: { min: 1, max: 168 },
  secondTry: { min: 1, max: 48 },
  // Never sooner than 12 hours: closer together, both questions can fall into the same spell of refusals.
  askAgain: { min: 12, max: 48 },
  refusals: { min: 3, max: 20 },
  controlEvery: { min: 10, max: 200 }
}

/** The numbers of the form that have a field with a range of its own. */
export type NumberField = 'checksPerMinute' | RestField

/**
 * What the form shows of the mail server part. `others` is the one switch for every Microsoft address except hotmail.com: on means
 * `others` and `special_answer_exists` both true. A number is null while its field is empty.
 */
export interface MailServerForm {
  hotmail: boolean
  others: boolean
  checksPerMinute: number | null
  text: string
  firstRest: number | null
  longestRest: number | null
  secondTry: number | null
  askAgain: number | null
  refusals: number | null
  controlEvery: number | null
  unconfirmed: Unconfirmed
}

/** The form as a stored object reads: every number is there. */
export type MailServerRead = Omit<MailServerForm, NumberField> & Record<NumberField, number>

/** How many of the two switches are on: 0, 1 or 2. With 2 nobody is asked through the web page any more. */
export const mailServersOn = (form: Pick<MailServerForm, 'hotmail' | 'others'>): 0 | 1 | 2 =>
  form.hotmail && form.others ? 2 : form.hotmail || form.others ? 1 : 0

/** A whole number from 1 to 16, the bounds included: anything else is refused, never silently corrected. */
export const checksInRange = (value: number): boolean =>
  Number.isInteger(value) && value >= MIN_MAIL_SERVER_CHECKS_PER_MINUTE && value <= MAX_MAIL_SERVER_CHECKS_PER_MINUTE

/** The number of a stored object that counts: a whole number from 1 to 16. Anything else is as good as missing. */
const storedChecks = (stored: EmailValidationMicrosoftMailServer | undefined): number | null => {
  const value = stored?.checks_per_minute
  return typeof value === 'number' && checksInRange(value) ? value : null
}

/** The checks a minute that apply with nothing typed: the stored number, else 2. */
export const baseChecksPerMinute = (stored: EmailValidationMicrosoftMailServer | undefined): number =>
  storedChecks(stored) ?? DEFAULT_MAIL_SERVER_CHECKS_PER_MINUTE

const whole = (value: number, min: number, max: number): boolean => Number.isInteger(value) && value >= min && value <= max

/** The range a number of the rest group is taken in. The longest rest starts at the first rest. */
export const restBounds = (field: RestField, firstRest: number): { min: number; max: number } =>
  field === 'longestRest' ? { min: firstRest, max: REST_LIMITS.longestRest.max } : REST_LIMITS[field]

/** Whether a number is a whole one inside the range of its field. `firstRest` is the lower bound of the longest rest. */
export const restInRange = (field: RestField, value: number, firstRest: number): boolean => {
  const { min, max } = restBounds(field, firstRest)
  return whole(value, min, max)
}

/** A stored number that counts, else the default. */
const storedRest = (field: RestField, value: number | undefined, firstRest: number): number =>
  typeof value === 'number' && restInRange(field, value, firstRest) ? value : REST_DEFAULTS[field]

/**
 * What a stored object stands for on the form. Missing or empty: both off, 2 a minute, no text, every number of the rest
 * group at its default and the unconfirmed people left out. The special switch is on only with both fields true: a stored
 * `others` without `special_answer_exists` shows as off. A stored number that is missing, 0 or out of range shows as its
 * default; the longest rest is judged against the first rest as it reads.
 */
export const readMailServer = (stored: EmailValidationMicrosoftMailServer | undefined): MailServerRead => {
  const firstRest = storedRest('firstRest', stored?.first_rest_hours, 0)
  return {
    hotmail: stored?.hotmail === true,
    others: stored?.others === true && stored.special_answer_exists === true,
    checksPerMinute: baseChecksPerMinute(stored),
    text: stored?.special_answer_text ?? '',
    firstRest,
    longestRest: storedRest('longestRest', stored?.longest_rest_hours, firstRest),
    secondTry: storedRest('secondTry', stored?.second_try_hours, 0),
    askAgain: storedRest('askAgain', stored?.ask_again_hours, 0),
    refusals: storedRest('refusals', stored?.refusals_in_a_row, 0),
    controlEvery: storedRest('controlEvery', stored?.control_every, 0),
    unconfirmed: stored?.unconfirmed === 'add_unchecked' ? 'add_unchecked' : DEFAULT_UNCONFIRMED
  }
}

/**
 * What an emptied field goes back to when it is left: what the stored object reads as (its number, else the default). A
 * typed number is kept as it was typed: one outside its range is not corrected here but refused, with its reason under the
 * field, until it is emptied or fixed.
 */
export const settleNumber = (typed: number | null, base: number): number =>
  typed === null || Number.isNaN(typed) ? base : typed

/**
 * The first rest that the longest rest is held against: as typed while it is a whole number from 1 to 48, else the one the
 * stored object reads as.
 */
export const firstRestInForce = (typed: number | null, base: MailServerRead): number =>
  typed !== null && restInRange('firstRest', typed, 0) ? typed : base.firstRest

/** The range a number's error names: the form's own numbers, the longest rest from the first rest in the form. */
export const rangeOf = (field: NumberField, form: MailServerForm, stored: EmailValidationMicrosoftMailServer | undefined): { min: number; max: number } =>
  field === 'checksPerMinute'
    ? { min: MIN_MAIL_SERVER_CHECKS_PER_MINUTE, max: MAX_MAIL_SERVER_CHECKS_PER_MINUTE }
    : restBounds(field, firstRestInForce(form.firstRest, readMailServer(stored)))

/**
 * Which of the fields the form refuses, in the order they are shown: the checks a minute and the six numbers of the rest
 * group while at least one switch is on, the text while the special switch is on.
 */
export type MailServerFieldError = 'checks' | 'text' | RestField

/**
 * Whether a text of the special reply is outside what the server takes: trimmed, counted in characters (so a letter
 * with an accent of its own is one), fewer than 10 or more than 200. An empty one stands for the standard text and
 * is always allowed.
 */
export const specialTextOutsideBounds = (text: string): boolean => {
  const trimmed = text.trim()
  if (trimmed === '') return false
  const length = [...trimmed].length
  return length < MIN_SPECIAL_TEXT_LENGTH || length > MAX_SPECIAL_TEXT_LENGTH
}

/** Whether the typed text differs from the stored one, both trimmed: an edit of spaces at the ends is no change. */
const textChanged = (form: MailServerForm, base: MailServerRead): boolean => form.text.trim() !== base.text.trim()

/**
 * Everything that stops a save, in the order the fields are shown: a number that is not a whole number from 1 to 16, a text
 * outside 10 to 200 characters (empty allowed), and each number of the rest group outside its own range (the longest rest
 * against the first rest in the form). The numbers count only while a switch is on, the text only while the special switch is on.
 * A stored text outside the bounds stops nothing while it stays as it is: it is not sent then. It stops a save when the text
 * itself was changed, or when the special switch is being switched on (it is what Microsoft's reply is read by from then on, so it is put right first).
 * Fields that are not shown are not sent, so they never stop anything.
 */
export function mailServerErrors(form: MailServerForm, stored?: EmailValidationMicrosoftMailServer): MailServerFieldError[] {
  const base = readMailServer(stored)
  const anyOn = form.hotmail || form.others
  const errors: MailServerFieldError[] = []
  if (anyOn && form.checksPerMinute !== null && !checksInRange(form.checksPerMinute)) errors.push('checks')
  const specialSwitchedOn = form.others && !base.others
  if (form.others && specialTextOutsideBounds(form.text) && (textChanged(form, base) || specialSwitchedOn)) errors.push('text')
  if (anyOn) {
    const firstRest = firstRestInForce(form.firstRest, base)
    for (const field of REST_FIELDS) {
      const value = form[field]
      if (value !== null && !restInRange(field, value, firstRest)) errors.push(field)
    }
  }
  return errors
}

/** The first of them: the field a refused save opens and puts in focus. */
export const mailServerError = (form: MailServerForm, stored?: EmailValidationMicrosoftMailServer): MailServerFieldError | null =>
  mailServerErrors(form, stored)[0] ?? null

/**
 * What the closed Advanced line names of what is not the standard: the number when it is not the standard 2 a minute (an
 * emptied field counts as the number that applies, the stored one or 2), the text when it says something (empty stands for
 * the standard text), and the rest and test settings when any of the seven differs from its default (an emptied one counts
 * as the number that applies).
 */
export function advancedNonStandard(
  form: MailServerForm,
  base: MailServerRead
): { checks: number | null; ownText: boolean; ownRest: boolean } {
  const effective = form.checksPerMinute ?? base.checksPerMinute
  return {
    checks: effective !== DEFAULT_MAIL_SERVER_CHECKS_PER_MINUTE ? effective : null,
    ownText: form.text.trim() !== '',
    ownRest:
      form.unconfirmed !== DEFAULT_UNCONFIRMED || REST_FIELDS.some((field) => (form[field] ?? base[field]) !== REST_DEFAULTS[field])
  }
}

/**
 * What a save puts in `microsoft_mail_server`: only what differs from what the stored object reads as, so a save never puts
 * back a value that somebody else changed meanwhile. Nothing changed: undefined, and the key is left out, so the server keeps
 * what it holds.
 * `hotmail` goes only when its switch changed. `others` and `special_answer_exists` go together, and only when the other
 * switch changed (it stands for both: on is both true, off is both false). `special_answer_text` goes only when the trimmed
 * text changed (an emptied one goes as '', the standard text). `checks_per_minute` goes only when the number changed. Each of
 * the seven of "When Microsoft stops answering" goes only when it differs from what the stored object reads as.
 * What the form does not show is not sent: the number and the rest group while both switches are off, the text while the
 * special switch is off. An emptied number counts as the stored one; a number outside its range is never sent (the save was
 * stopped for it already, see mailServerErrors).
 * `special_answer_on_since` is the server's own: it is never read into the form nor sent, so a difference in it is no change.
 */
export function mailServerToSave(
  stored: EmailValidationMicrosoftMailServer | undefined,
  form: MailServerForm
): EmailValidationMicrosoftMailServer | undefined {
  const base = readMailServer(stored)
  const anyOn = form.hotmail || form.others
  const changed: EmailValidationMicrosoftMailServer = {}

  if (form.hotmail !== base.hotmail) changed.hotmail = form.hotmail
  if (form.others !== base.others) {
    changed.others = form.others
    changed.special_answer_exists = form.others
  }
  if (form.others && textChanged(form, base)) changed.special_answer_text = form.text.trim().slice(0, MAX_SPECIAL_TEXT_LENGTH)

  if (anyOn) {
    const checks = form.checksPerMinute ?? base.checksPerMinute
    if (checks !== base.checksPerMinute && checksInRange(checks)) changed.checks_per_minute = checks
    const firstRest = firstRestInForce(form.firstRest, base)
    for (const field of REST_FIELDS) {
      const value = form[field] ?? base[field]
      if (value !== base[field] && restInRange(field, value, firstRest)) changed[REST_WIRE[field]] = value
    }
    if (form.unconfirmed !== base.unconfirmed) changed.unconfirmed = form.unconfirmed
  }
  return Object.keys(changed).length > 0 ? changed : undefined
}

/** A whole number from 1 to 16: the checks a minute in all, the bounds included. */
export const laneInRange = (value: number | null | undefined): value is number =>
  typeof value === 'number' && whole(value, MIN_MAIL_LANE_PER_MINUTE, MAX_MAIL_LANE_PER_MINUTE)

/** The checks a minute in all that a stored number stands for: itself, or 4 while it is missing, 0 or out of range. */
export const readLane = (stored: number | undefined): number =>
  laneInRange(stored) ? stored : DEFAULT_MAIL_LANE_PER_MINUTE

/**
 * The number the texts say for the checks a minute in all: the field while it holds a whole number from 1 to 16, else the
 * fallback, which is the number in force (what the stored one reads as, 4 for a new integration).
 */
export const laneShown = (typed: number | null | undefined, fallback: number = DEFAULT_MAIL_LANE_PER_MINUTE): number =>
  laneInRange(typed) ? typed : fallback

/**
 * What a save puts in `mail_lane_per_minute`: the number in the field, and only when it differs from what the stored one
 * reads as. Undefined otherwise, and the key is left out, so the server keeps what it holds (and an older server never
 * sees a field it does not know).
 */
export const laneToSave = (stored: number | undefined, typed: number | null | undefined): number | undefined =>
  laneInRange(typed) && typed !== readLane(stored) ? typed : undefined
