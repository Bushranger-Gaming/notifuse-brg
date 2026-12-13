import type { MicrosoftMailServerSettings } from '../../services/api/workspace'

/** The checks a minute by the mail server when nothing is stored (the server's own default, and the standard). */
export const DEFAULT_MAIL_SERVER_CHECKS_PER_MINUTE = 2
/** The bounds of the checks a minute by the mail server: all mail servers together get at most 4, Gmail included. */
export const MIN_MAIL_SERVER_CHECKS_PER_MINUTE = 1
export const MAX_MAIL_SERVER_CHECKS_PER_MINUTE = 4
export const MAX_SPECIAL_TEXT_LENGTH = 200
/** The lower bound of the special reply's text, the same bound the server sets a text with. */
export const MIN_SPECIAL_TEXT_LENGTH = 10
/** What an empty text stands for on the server. Shown as the placeholder only: it is Microsoft's own wording, never translated. */
export const STANDARD_SPECIAL_TEXT = 'belong to multiple regions'

/**
 * What the form shows of the mail server part. `others` is the one switch for every Microsoft address except hotmail.com: on means
 * `others` and `special_answer_exists` both true. `checksPerMinute` is null while its field is empty.
 */
export interface MailServerForm {
  hotmail: boolean
  others: boolean
  checksPerMinute: number | null
  text: string
}

/** How many of the two switches are on: 0, 1 or 2. With 2 nobody is asked through the web page any more. */
export const mailServersOn = (form: Pick<MailServerForm, 'hotmail' | 'others'>): 0 | 1 | 2 =>
  form.hotmail && form.others ? 2 : form.hotmail || form.others ? 1 : 0

/** A whole number from 1 to 4, the bounds included: anything else is refused, never silently corrected. */
export const checksInRange = (value: number): boolean =>
  Number.isInteger(value) && value >= MIN_MAIL_SERVER_CHECKS_PER_MINUTE && value <= MAX_MAIL_SERVER_CHECKS_PER_MINUTE

/** The number of a stored object that counts: a whole number from 1 to 4. Anything else is as good as missing. */
const storedChecks = (stored: MicrosoftMailServerSettings | undefined): number | null => {
  const value = stored?.checks_per_minute
  return typeof value === 'number' && checksInRange(value) ? value : null
}

/** The checks a minute that apply with nothing typed: the stored number, else 2. */
export const baseChecksPerMinute = (stored: MicrosoftMailServerSettings | undefined): number =>
  storedChecks(stored) ?? DEFAULT_MAIL_SERVER_CHECKS_PER_MINUTE

/**
 * What a stored object stands for on the form. Missing or empty: both off, 2 a minute, no text. The special switch is on
 * only with both fields true: a stored `others` without `special_answer_exists` shows as off.
 */
export const readMailServer = (
  stored: MicrosoftMailServerSettings | undefined
): MailServerForm & { checksPerMinute: number } => ({
  hotmail: stored?.hotmail === true,
  others: stored?.others === true && stored.special_answer_exists === true,
  checksPerMinute: baseChecksPerMinute(stored),
  text: stored?.special_answer_text ?? ''
})

/**
 * What an emptied field goes back to when it is left: the stored number, or 2. A typed number is kept as it was typed:
 * one outside 1 to 4 is not corrected here but refused, with its reason under the field, until it is emptied or fixed.
 */
export const settleChecks = (typed: number | null, stored: MicrosoftMailServerSettings | undefined): number =>
  typed === null || Number.isNaN(typed) ? baseChecksPerMinute(stored) : typed

/** Which of the fields the form refuses: the checks a minute while at least one switch is on, the text while the special switch is on. */
export type MailServerFieldError = 'checks' | 'text'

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

/**
 * What stops a save: a number that is not a whole number from 1 to 4 (counted only while a switch is on, for the number
 * the form shows), or a text outside 10 to 200 characters, empty allowed (counted only while the special switch is on).
 * A stored text outside the bounds stops nothing until it or anything else of the part is changed: a save that changed
 * the part would send the text, and the server refuses a set text outside the bounds, so the change is stopped here.
 * Fields that are not shown are saved as they are stored, so they never stop anything.
 */
export function mailServerError(
  form: MailServerForm,
  stored?: MicrosoftMailServerSettings
): MailServerFieldError | null {
  if ((form.hotmail || form.others) && form.checksPerMinute !== null && !checksInRange(form.checksPerMinute)) {
    return 'checks'
  }
  if (form.others && specialTextOutsideBounds(form.text) && mailServerToSave(stored, form) !== undefined) return 'text'
  return null
}

/**
 * What the closed Advanced line names: the number when it is not the standard 2 a minute (an emptied field counts as
 * the number that applies, the stored one or 2), and the text when it says something (empty stands for the standard text).
 */
export function advancedNonStandard(
  form: MailServerForm,
  fallbackChecks: number
): { checks: number | null; ownText: boolean } {
  const effective = form.checksPerMinute ?? fallbackChecks
  return {
    checks: effective !== DEFAULT_MAIL_SERVER_CHECKS_PER_MINUTE ? effective : null,
    ownText: form.text.trim() !== ''
  }
}

/** The whole object as it goes on the wire. The text is trimmed and kept to 200 characters. A save that gets here was
 * stopped already while a field was refused, so the bounds below are a backstop, not the rule. */
const wire = (form: MailServerForm & { checksPerMinute: number }): Required<MicrosoftMailServerSettings> => ({
  hotmail: form.hotmail,
  others: form.others,
  special_answer_exists: form.others,
  special_answer_text: form.text.trim().slice(0, MAX_SPECIAL_TEXT_LENGTH),
  checks_per_minute: checksInRange(form.checksPerMinute) ? form.checksPerMinute : DEFAULT_MAIL_SERVER_CHECKS_PER_MINUTE
})

/**
 * What a save puts in `microsoft_mail_server`: the whole object, and only when something in it changed compared with what
 * is stored. Nothing changed: undefined, and the key is left out, so the server keeps what it holds.
 * What the form does not show is kept as it is stored: the number and the text while both switches are off, the text
 * while the special switch is off. An emptied number counts as the stored one.
 */
export function mailServerToSave(
  stored: MicrosoftMailServerSettings | undefined,
  form: MailServerForm
): Required<MicrosoftMailServerSettings> | undefined {
  const base = readMailServer(stored)
  const anyOn = form.hotmail || form.others
  const sent = wire({
    hotmail: form.hotmail,
    others: form.others,
    checksPerMinute: anyOn ? (form.checksPerMinute ?? base.checksPerMinute) : base.checksPerMinute,
    text: form.others ? form.text : base.text
  })
  const before = wire(base)
  const same = (Object.keys(sent) as (keyof typeof sent)[]).every((key) => sent[key] === before[key])
  return same ? undefined : sent
}
