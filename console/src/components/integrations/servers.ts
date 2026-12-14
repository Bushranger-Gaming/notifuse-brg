import type { EmailValidationServer } from '../../services/api/workspace'

/**
 * The checker servers of the email validation integration, as the form holds them. The list is of
 * any length: nothing here knows how many there are, and every rule takes the count from the rows
 * it is given. The wire shape is EmailValidationServer (services/api/workspace); what the form
 * holds beyond it is the typed secret (never answered) and the marks that count from Save.
 */

/** The server there always was; its entry is the fields of today plus its name and its own switch. */
export const FIRST_SERVER_ID = 1
/** A server's name is at most this many characters (the server's own bound, counted in characters). */
export const SERVER_NAME_MAX = 80
/** The most checks a minute one server may be asked while the list holds more than one. */
export const MAX_CHECKS_WITH_LIST = 4
/** The most with a single server in the list: the ceiling of one checker box. */
export const MAX_CHECKS_ALONE = 16
/** What a server with no number of its own runs at: server 1's number, 4 where none is stored. */
export const DEFAULT_CHECKS_PER_MINUTE = 4

/** The trimmed text, or '' when there is none. */
const trimmed = (value: string | undefined): string => (value ?? '').trim()

/**
 * Whether two endpoint URLs differ in scheme, host or port - the part that decides where the
 * access token would be sent (the server checks the same thing). A path difference alone is not
 * a change. An unusable URL is never treated as changed: the endpoint's own rule refuses it.
 */
export const endpointAddressChanged = (oldURL: string | undefined, newURL: string | undefined): boolean => {
  if (trimmed(oldURL) === '' || trimmed(newURL) === '') return false
  try {
    const oldEndpoint = new URL(oldURL!.trim())
    const newEndpoint = new URL(newURL!.trim())
    return oldEndpoint.protocol !== newEndpoint.protocol || oldEndpoint.host !== newEndpoint.host
  } catch {
    return false
  }
}

/** The host of an address, for showing: the address itself when it does not parse. */
export const hostOf = (endpointUrl: string): string => {
  try {
    return new URL(endpointUrl.trim()).host
  } catch {
    return endpointUrl.trim()
  }
}

/** What one stored server reads as, with every value normalised for comparing. */
export interface StoredServer {
  id: number
  name: string
  endpointUrl: string
  accessClientId: string
  probeIp: string
  on: boolean
  checks: number
}

/** One row of the form: a stored server (with its id) or a new one, and what was typed over it. */
export interface ServerRow {
  /** Identifies the row inside the form: `s<id>` for a stored one, a running `new<n>` for a new one. */
  key: string
  /** The server as the form opened with it; undefined for a new row. */
  stored?: StoredServer
  name: string
  endpointUrl: string
  accessClientId: string
  /** Only ever what was typed: a blank field keeps the stored secret. */
  accessSecret: string
  probeIp: string
  on: boolean
  /**
   * The checks a minute as typed: undefined when the field was never touched (it shows the number
   * in force), null while it is empty (an emptied field goes back to that number when it is left).
   */
  checks: number | null | undefined
  /** Marked "Removed with your next Save"; until Save the row stays where it is. */
  removed: boolean
}

/** The number a stored entry reads as: itself when it is in range, else the first server's (or 4). */
const readChecks = (entry: EmailValidationServer, fallback: number): number =>
  typeof entry.checks_per_minute === 'number' && checksAlone(entry.checks_per_minute)
    ? entry.checks_per_minute
    : fallback

/**
 * The answer's `servers` as the form's rows, in the order the server gave them. An answer that is
 * not a list (an older server) reads as none: the form keeps today's fields instead of this card.
 */
export function readServerRows(answer: EmailValidationServer[] | undefined): ServerRow[] {
  if (!Array.isArray(answer)) return []
  const first = answer.length > 0 ? readChecks(answer[0], DEFAULT_CHECKS_PER_MINUTE) : DEFAULT_CHECKS_PER_MINUTE
  return answer.map((entry, index) => {
    const id = entry.id ?? FIRST_SERVER_ID
    const stored: StoredServer = {
      id,
      name: trimmed(entry.name),
      endpointUrl: trimmed(entry.endpoint_url),
      accessClientId: trimmed(entry.access_client_id),
      probeIp: trimmed(entry.probe_ip),
      on: entry.enabled !== false,
      checks: index === 0 ? first : readChecks(entry, first)
    }
    return {
      key: `s${id}`,
      stored,
      name: stored.name,
      endpointUrl: stored.endpointUrl,
      accessClientId: stored.accessClientId,
      accessSecret: '',
      probeIp: stored.probeIp,
      on: stored.on,
      checks: undefined,
      removed: false
    }
  })
}

/** A new row, empty, as "Add server" opens it, with a key no row of the form has: a cancelled one leaves a gap, so counting would give one twice. */
export const newServerRow = (rows: readonly ServerRow[]): ServerRow => ({
  key: `new${Math.max(0, ...rows.filter((row) => row.stored === undefined).map((row) => Number(row.key.slice(3)))) + 1}`,
  name: '',
  endpointUrl: '',
  accessClientId: '',
  accessSecret: '',
  probeIp: '',
  on: true,
  checks: undefined,
  removed: false
})

/** The servers the form stands on: every row but the ones marked removed (they count from Save). */
export const listRows = (rows: readonly ServerRow[]): ServerRow[] => rows.filter((row) => !row.removed)

/** How many checks a minute one server may be asked: 4 at the most while the list holds more than one. */
export const maxChecksOf = (listCount: number): number =>
  listCount > 1 ? MAX_CHECKS_WITH_LIST : MAX_CHECKS_ALONE

/** A whole number inside the bounds of the list as it stands. */
export const checksInRange = (value: number | null | undefined, listCount: number): value is number =>
  typeof value === 'number' && Number.isInteger(value) && value >= 1 && value <= maxChecksOf(listCount)

/** A whole number from 1 to 16, the bounds one box knows whatever the list holds. */
const checksAlone = (value: number | null | undefined): value is number =>
  typeof value === 'number' && Number.isInteger(value) && value >= 1 && value <= MAX_CHECKS_ALONE

/** Server 1's checks a minute as the form holds it: the number every new server takes over. */
export const firstChecksOf = (rows: readonly ServerRow[]): number =>
  rows.length > 0 ? checksInForce(rows[0], DEFAULT_CHECKS_PER_MINUTE) : DEFAULT_CHECKS_PER_MINUTE

/** The checks a minute in force for a row: what was typed (inside one box's bounds), else its stored number, else server 1's. */
export function checksInForce(row: ServerRow, firstChecks: number): number {
  if (checksAlone(row.checks)) return row.checks
  return row.stored?.checks ?? firstChecks
}

/** The checks a minute a group's number is held against with a list of servers: the largest of them. */
export const laneChecksOf = (rows: readonly ServerRow[]): number => {
  const list = listRows(rows)
  return list.length > 0 ? Math.max(...list.map((row) => checksInForce(row, firstChecksOf(rows)))) : DEFAULT_CHECKS_PER_MINUTE
}

/**
 * What a stopped save shows under a row's field. The field decides where it stands; the kind
 * decides the words. `blank` tells the required message from the shape message.
 */
export type ServerRowField = 'name' | 'address' | 'probe' | 'clientId' | 'secret' | 'checks'
export type ServerRowErrorKind =
  | 'nameMax'
  | 'addressRequired'
  | 'addressPattern'
  | 'probeRequired'
  | 'probePattern'
  | 'secretAgain'
  | 'secretMissing'
  | 'clientIdMissing'
  | 'checksRange'

export interface ServerRowError {
  field: ServerRowField
  kind: ServerRowErrorKind
}

/** The host of an address the server takes: http or https, a host, and nothing else around it. */
const ENDPOINT_PATTERN = /^\s*https?:\/\/\S+\s*$/i

/** An IPv4 address, four numbers 0 to 255 and nothing else. */
export const ipv4Pattern = (value: string): boolean =>
  /^(\d{1,3})\.(\d{1,3})\.(\d{1,3})\.(\d{1,3})$/.test(value.trim()) &&
  value.trim().split('.').every((part) => Number(part) <= 255)

/**
 * Everything that stops a save in one row, in the order its fields are shown. storedSecret says
 * whether this server has a secret stored (the credential hints): a blank field keeps it while
 * the address is the stored one, and a changed address asks for the secret again. Server 1 may
 * have no probe IP while none was ever stored; one that is there can be changed but not emptied (the server keeps it), and every
 * other row needs one.
 */
export function rowErrors(row: ServerRow, listCount: number, storedSecret: boolean): ServerRowError[] {
  const errors: ServerRowError[] = []
  if ([...row.name.trim()].length > SERVER_NAME_MAX) errors.push({ field: 'name', kind: 'nameMax' })
  if (row.endpointUrl.trim() === '') errors.push({ field: 'address', kind: 'addressRequired' })
  else if (!ENDPOINT_PATTERN.test(row.endpointUrl)) errors.push({ field: 'address', kind: 'addressPattern' })
  const mayLackProbe = row.stored?.id === FIRST_SERVER_ID && row.stored.probeIp === ''
  if (row.probeIp.trim() === '' && !mayLackProbe) errors.push({ field: 'probe', kind: 'probeRequired' })
  else if (row.probeIp.trim() !== '' && !ipv4Pattern(row.probeIp)) errors.push({ field: 'probe', kind: 'probePattern' })
  const clientId = row.accessClientId.trim()
  if (row.accessSecret === '' && clientId !== '') {
    if (
      storedSecret &&
      row.stored !== undefined &&
      endpointAddressChanged(row.stored.endpointUrl, row.endpointUrl)
    ) {
      errors.push({ field: 'secret', kind: 'secretAgain' })
    } else if (!storedSecret || clientId !== row.stored?.accessClientId) {
      errors.push({ field: 'secret', kind: 'secretMissing' })
    }
  } else if (row.accessSecret !== '' && clientId === '') {
    errors.push({ field: 'clientId', kind: 'clientIdMissing' })
  }
  // The stored number counts as well: what one server alone may do (up to 16) is too much for each of several, so it has to
  // be lowered in the save that adds the next one.
  const checks = row.checks ?? row.stored?.checks
  if (checks !== undefined && !checksInRange(checks, listCount)) {
    errors.push({ field: 'checks', kind: 'checksRange' })
  }
  return errors
}

/** The first row with an error, in the order the rows are shown: the save stops on it. */
export function firstServerError(
  rows: readonly ServerRow[],
  storedSecretOf: (row: ServerRow) => boolean
): { row: ServerRow; error: ServerRowError } | null {
  const count = listRows(rows).length
  for (const row of rows) {
    if (row.removed) continue
    const error = rowErrors(row, count, storedSecretOf(row))[0]
    if (error) return { row, error }
  }
  return null
}

/** The rows a save would carry: the changed ones and the new ones (a marked removal carries no entry). */
export const carriedRows = (rows: readonly ServerRow[]): ServerRow[] =>
  rows.filter((row) => !row.removed && (row.stored === undefined || rowChanged(row)))

/** Whether a stored row differs from what the form opened with, in any field a save can name. */
export function rowChanged(row: ServerRow): boolean {
  const stored = row.stored!
  return (
    row.name.trim() !== stored.name ||
    row.endpointUrl.trim() !== stored.endpointUrl ||
    row.accessClientId.trim() !== stored.accessClientId ||
    row.probeIp.trim() !== stored.probeIp ||
    row.on !== stored.on ||
    row.accessSecret !== '' ||
    (row.checks != null && row.checks !== stored.checks)
  )
}

/** What a save sends about the servers: only the changed entries and their changed fields (see rowChanged),
 * the new entries with what was typed into them, and remove_servers only when there is one. Nothing
 * changed, added or removed: undefined, and neither key goes out, so an open form never puts back
 * what another owner changed meanwhile. */
export function rowsToSave(rows: readonly ServerRow[]): {
  servers?: EmailValidationServer[]
  remove_servers?: number[]
} {
  const count = listRows(rows).length
  const servers: EmailValidationServer[] = []
  const remove: number[] = []
  for (const row of rows) {
    if (row.removed) {
      // Server 1 cannot be removed (the version before needs it), and the form never offers it.
      if (row.stored !== undefined && row.stored.id !== FIRST_SERVER_ID) remove.push(row.stored.id)
      continue
    }
    if (row.stored === undefined) {
      const entry: EmailValidationServer = {
        endpoint_url: row.endpointUrl.trim(),
        probe_ip: row.probeIp.trim()
      }
      if (row.name.trim() !== '') entry.name = row.name.trim()
      if (row.accessClientId.trim() !== '') entry.access_client_id = row.accessClientId.trim()
      if (row.accessSecret !== '') entry.access_client_secret = row.accessSecret
      if (checksInRange(row.checks, count)) entry.checks_per_minute = row.checks
      servers.push(entry)
      continue
    }
    if (!rowChanged(row)) continue
    const stored = row.stored
    const entry: EmailValidationServer = { id: stored.id }
    if (row.name.trim() !== stored.name) entry.name = row.name.trim()
    if (row.endpointUrl.trim() !== stored.endpointUrl) entry.endpoint_url = row.endpointUrl.trim()
    if (row.accessClientId.trim() !== stored.accessClientId) entry.access_client_id = row.accessClientId.trim()
    if (row.probeIp.trim() !== stored.probeIp) entry.probe_ip = row.probeIp.trim()
    if (row.on !== stored.on) entry.enabled = row.on
    if (checksInRange(row.checks, count) && row.checks !== stored.checks) entry.checks_per_minute = row.checks
    if (row.accessSecret !== '') entry.access_client_secret = row.accessSecret
    servers.push(entry)
  }
  return {
    ...(servers.length > 0 ? { servers } : {}),
    ...(remove.length > 0 ? { remove_servers: remove } : {})
  }
}

/** Where a refusal of the server stands: in the row it is about when it can be told, else above the list. */
export type ServerRefusal =
  | { kind: 'row'; key: string; field: ServerRowField; sentence: string }
  | { kind: 'list'; sentence: string }

/** How the server words the wrapper of a settings refusal (the same lead providerPace strips). */
export const REFUSAL_LEAD = 'invalid email validation settings: '

/**
 * A refusal of a save in the servers part, read from the error of onSave. The sentence is the
 * server's own; the row is found by the id the sentence names, and a sentence that names an id no
 * row has belongs to the one new row the save carried (the server gave the entry its next id).
 * The field is told by the words: address, IPv4 or checks a minute; anything else stands above
 * the list. Nothing of the servers in it reads as null, and the save's failure keeps its usual words.
 */
export function serverRefusalOf(error: unknown, rows: readonly ServerRow[]): ServerRefusal | null {
  if (!(error instanceof Error) || error.message === '') return null
  const message = error.message
  if (!message.includes('server') && !message.includes('checks_per_minute')) return null
  const sentence = message.startsWith(REFUSAL_LEAD) ? message.slice(REFUSAL_LEAD.length) : message
  const field: ServerRowField | null = /probe IP|IPv4/i.test(sentence)
    ? 'probe'
    : /endpoint URL|address/i.test(sentence)
      ? 'address'
      : /checks_per_minute/.test(sentence)
        ? 'checks'
        : null
  const named = /\bserver (\d+)\b/.exec(sentence)
  let row = named !== null ? rows.find((candidate) => candidate.stored?.id === Number(named[1])) : undefined
  if (row === undefined && named !== null) {
    const added = carriedRows(rows).filter((candidate) => candidate.stored === undefined)
    if (added.length === 1) row = added[0]
  }
  if (row !== undefined && field !== null) return { kind: 'row', key: row.key, field, sentence }
  if (field !== null || named !== null || /At least one server/.test(sentence)) {
    return { kind: 'list', sentence }
  }
  return null
}

/**
 * What the numbers of the providers mean now (their checks a minute count for all checks together
 * with one server in the list, for each server with more than one): a notice while the form stands
 * other than it was opened, until Save. A new row counts; one marked removed does not.
 */
export type ServersNotice = { kind: 'each' } | { kind: 'together' } | null

export const serversNotice = (rows: readonly ServerRow[], openedCount: number): ServersNotice => {
  const count = listRows(rows).length
  if (openedCount > 1 && count <= 1) return { kind: 'together' }
  if (openedCount <= 1 && count > 1) return { kind: 'each' }
  return null
}

/** What a row's Test connection asks for: a saved server names itself, a new one the flag, never
 * server 1's id (without the flag the server would note the result on server 1). What was typed
 * over the stored fields goes with it; what was not does not. */
export function rowTestRequest(row: ServerRow): {
  server_id?: number
  new_server?: boolean
  endpoint_url?: string
  access_client_id?: string
  access_client_secret?: string
} {
  if (row.stored === undefined) {
    return {
      new_server: true,
      endpoint_url: row.endpointUrl.trim(),
      ...(row.accessClientId.trim() !== '' ? { access_client_id: row.accessClientId.trim() } : {}),
      ...(row.accessSecret !== '' ? { access_client_secret: row.accessSecret } : {})
    }
  }
  return {
    server_id: row.stored.id,
    ...(row.endpointUrl.trim() !== row.stored.endpointUrl ? { endpoint_url: row.endpointUrl.trim() } : {}),
    ...(row.accessClientId.trim() !== row.stored.accessClientId
      ? { access_client_id: row.accessClientId.trim() }
      : {}),
    ...(row.accessSecret !== '' ? { access_client_secret: row.accessSecret } : {})
  }
}
