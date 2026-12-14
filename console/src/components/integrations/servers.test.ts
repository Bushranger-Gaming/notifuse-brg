import { describe, expect, it } from 'vitest'
import type { EmailValidationServer } from '../../services/api/workspace'
import {
  checksInForce,
  checksInRange,
  firstChecksOf,
  firstServerError,
  hostOf,
  laneChecksOf,
  listRows,
  maxChecksOf,
  newServerRow,
  readServerRows,
  rowErrors,
  rowTestRequest,
  rowsToSave,
  serverRefusalOf,
  serversNotice,
  type ServerRow
} from './servers'

/** A stored server as the API answers it. */
const entry = (over: Partial<EmailValidationServer> = {}): EmailValidationServer => ({
  id: 1,
  endpoint_url: 'https://checker-a.example.test',
  probe_ip: '203.0.113.10',
  ...over
})

/** The answer's servers as the form's rows, from entries. */
const rowsOf = (...entries: EmailValidationServer[]): ServerRow[] => readServerRows(entries)

const THREE = [
  entry({ id: 1, name: 'Main', checks_per_minute: 4, access_client_id: 'cf-a' }),
  entry({ id: 2, name: 'Beta', endpoint_url: 'https://checker-b.example.test', probe_ip: '203.0.113.11', checks_per_minute: 4 }),
  entry({ id: 3, endpoint_url: 'https://checker-c.example.test', probe_ip: '203.0.113.12', enabled: false, checks_per_minute: 2 })
]

describe('reading the answer', () => {
  it('keeps the server order and reads a missing switch as on', () => {
    const rows = rowsOf(...THREE)
    expect(rows.map((row) => row.key)).toEqual(['s1', 's2', 's3'])
    expect(rows.map((row) => row.on)).toEqual([true, true, false])
    expect(rows.map((row) => row.name)).toEqual(['Main', 'Beta', ''])
  })

  it('reads each number as it stands, and a broken or missing one as server 1\'s', () => {
    const rows = rowsOf(...THREE)
    expect(rows.map((row) => row.stored?.checks)).toEqual([4, 4, 2])
    expect(
      rowsOf(entry({ checks_per_minute: 6 }), entry({ id: 2, endpoint_url: 'https://b.example.test', probe_ip: '198.51.100.2', checks_per_minute: 99 })).map(
        (row) => row.stored?.checks
      )
    ).toEqual([6, 6])
  })

  it('reads no list at all (an older server) as no rows', () => {
    expect(readServerRows(undefined)).toEqual([])
  })
})

describe('the bounds of the checks a minute', () => {
  it('is 1 to 16 with one server in the list and 1 to 4 with more than one', () => {
    expect(maxChecksOf(1)).toBe(16)
    expect(maxChecksOf(3)).toBe(4)
    expect(checksInRange(5, 1)).toBe(true)
    expect(checksInRange(16, 1)).toBe(true)
    expect(checksInRange(5, 3)).toBe(false)
    expect(checksInRange(4, 3)).toBe(true)
  })

  it('takes the number in force from what was typed, else the stored one, else server 1\'s', () => {
    const rows = rowsOf(...THREE)
    expect(checksInForce({ ...rows[2], checks: 3 }, 4)).toBe(3)
    expect(checksInForce(rows[2], 4)).toBe(2)
    expect(checksInForce(newServerRow([]), 4)).toBe(4)
    // A number above one box's bounds is not in force, whatever was typed.
    expect(checksInForce({ ...rows[0], checks: 90 }, 4)).toBe(4)
  })

  it('gives server 1\'s number as the one a new server takes over', () => {
    expect(firstChecksOf(rowsOf(...THREE))).toBe(4)
    expect(firstChecksOf([newServerRow([])])).toBe(4)
  })

  it('holds a group\'s number against the largest of the servers in the list', () => {
    expect(laneChecksOf(rowsOf(...THREE))).toBe(4)
    expect(laneChecksOf([...rowsOf(...THREE), { ...newServerRow([]), checks: 2 }])).toBe(4)
    expect(laneChecksOf(rowsOf(entry({ checks_per_minute: 3 })))).toBe(3)
  })
})

describe('what stops a save in a row', () => {
  const noSecret = (_row: ServerRow) => false
  const hasSecret = (row: ServerRow) => Boolean(row.stored && row.stored.accessClientId !== '')

  it('accepts a stored row as it stands', () => {
    for (const row of rowsOf(...THREE)) {
      expect(rowErrors(row, 3, hasSecret(row))).toEqual([])
    }
  })

  it('refuses a name over 80 characters, counted in characters', () => {
    const row = { ...rowsOf(entry())[0], name: 'ä'.repeat(81) }
    expect(rowErrors(row, 1, noSecret(row))).toEqual([{ field: 'name', kind: 'nameMax' }])
    expect(rowErrors({ ...row, name: 'ä'.repeat(80) }, 1, noSecret(row))).toEqual([])
  })

  it('refuses a missing address and one that is not an http(s) URL', () => {
    const row = rowsOf(entry())[0]
    expect(rowErrors({ ...row, endpointUrl: '' }, 1, noSecret(row))).toEqual([{ field: 'address', kind: 'addressRequired' }])
    expect(rowErrors({ ...row, endpointUrl: 'checker-a.example.test' }, 1, noSecret(row))).toEqual([
      { field: 'address', kind: 'addressPattern' }
    ])
  })

  it('refuses a missing IPv4 for every row but server 1, and a wrong one everywhere', () => {
    const first = rowsOf(entry({ probe_ip: '' }))[0]
    expect(rowErrors(first, 1, noSecret(first))).toEqual([])
    const second = rowsOf(entry(), entry({ id: 2, endpoint_url: 'https://b.example.test', probe_ip: '' }))[1]
    expect(rowErrors(second, 2, noSecret(second))).toEqual([{ field: 'probe', kind: 'probeRequired' }])
    // Server 1 may have none, but one it has can't be emptied: the server would keep it without a word.
    const known = rowsOf(entry({ probe_ip: '203.0.113.10' }))[0]
    expect(rowErrors({ ...known, probeIp: '' }, 1, hasSecret(known))).toEqual([{ field: 'probe', kind: 'probeRequired' }])
    const wrong = rowsOf(entry())[0]
    expect(rowErrors({ ...wrong, probeIp: '999.1.1.1' }, 1, noSecret(wrong))).toEqual([{ field: 'probe', kind: 'probePattern' }])
    expect(rowErrors({ ...wrong, probeIp: '203.0.113' }, 1, noSecret(wrong))).toEqual([{ field: 'probe', kind: 'probePattern' }])
  })

  it('asks for the secret again when the address changed and one is stored', () => {
    const row = rowsOf(entry({ access_client_id: 'cf-a' }))[0]
    expect(rowErrors({ ...row, endpointUrl: 'https://other.example.test' }, 1, hasSecret(row))).toEqual([
      { field: 'secret', kind: 'secretAgain' }
    ])
    // A difference in the path alone is not a change: the token goes to the same server.
    expect(rowErrors({ ...row, endpointUrl: 'https://checker-a.example.test/v2' }, 1, hasSecret(row))).toEqual([])
    // The secret was typed: nothing is asked.
    expect(rowErrors({ ...row, endpointUrl: 'https://other.example.test', accessSecret: 'new-secret' }, 1, hasSecret(row))).toEqual([])
  })

  it('refuses an access id without a secret where no stored one belongs to it', () => {
    // A new row: no stored secret exists for its id.
    const fresh = newServerRow([])
    const typed = { ...fresh, endpointUrl: 'https://checker-d.example.test', probeIp: '203.0.113.13', accessClientId: 'cf-d' }
    expect(rowErrors(typed, 1, noSecret(typed))).toEqual([{ field: 'secret', kind: 'secretMissing' }])
    // A stored row whose id was changed: the stored secret belongs to the old id.
    const row = rowsOf(entry({ access_client_id: 'cf-a' }))[0]
    expect(rowErrors({ ...row, accessClientId: 'cf-other' }, 1, hasSecret(row))).toEqual([
      { field: 'secret', kind: 'secretMissing' }
    ])
    // The same id with the stored secret: a blank field keeps it.
    expect(rowErrors(row, 1, hasSecret(row))).toEqual([])
  })

  it('refuses a typed secret without an id', () => {
    const row = rowsOf(entry())[0]
    expect(rowErrors({ ...row, accessSecret: 'typed' }, 1, noSecret(row))).toEqual([{ field: 'clientId', kind: 'clientIdMissing' }])
  })

  it('refuses a number outside the bounds of the list, and none typed', () => {
    const rows = rowsOf(...THREE)
    expect(rowErrors({ ...rows[1], checks: 5 }, 3, hasSecret(rows[1]))).toEqual([{ field: 'checks', kind: 'checksRange' }])
    expect(rowErrors({ ...rows[0], checks: 5 }, 1, hasSecret(rows[0]))).toEqual([])
    expect(rowErrors(rows[1], 3, hasSecret(rows[1]))).toEqual([])
  })

  it('refuses a stored number that was fine for one server alone as soon as the list has more', () => {
    const alone = rowsOf(entry({ checks_per_minute: 8 }))[0]
    expect(rowErrors(alone, 1, hasSecret(alone))).toEqual([])
    expect(rowErrors(alone, 2, hasSecret(alone))).toEqual([{ field: 'checks', kind: 'checksRange' }])
    expect(rowErrors({ ...alone, checks: null }, 2, hasSecret(alone))).toEqual([{ field: 'checks', kind: 'checksRange' }])
    expect(rowErrors({ ...alone, checks: 4 }, 2, hasSecret(alone))).toEqual([])
  })

  it('gives a new row a key no other row has, also after one was cancelled', () => {
    const first = newServerRow([])
    const second = newServerRow([...rowsOf(...THREE), first])
    expect([first.key, second.key]).toEqual(['new1', 'new2'])
    expect(newServerRow([second]).key).toBe('new3')
  })

  it('stops on the first row in the server\'s order, and skips one marked removed', () => {
    const rows = rowsOf(...THREE)
    const broken = rows.map((row, index) => (index >= 1 ? { ...row, probeIp: 'nope' } : row))
    expect(firstServerError(broken, hasSecret)?.row.key).toBe('s2')
    expect(firstServerError(broken.map((row) => (row.key === 's2' ? { ...row, removed: true } : row)), hasSecret)?.row.key).toBe('s3')
  })
})

describe('what a save sends', () => {
  it('sends nothing at all when the form was opened and saved', () => {
    expect(rowsToSave(rowsOf(...THREE))).toEqual({})
  })

  it('sends one field of the third server as that server and that field only', () => {
    const rows = rowsOf(...THREE)
    rows[2] = { ...rows[2], name: 'Gamma' }
    expect(rowsToSave(rows)).toEqual({ servers: [{ id: 3, name: 'Gamma' }] })
  })

  it('sends each changed field of a server: the switch, the numbers, the address, the id, the IP', () => {
    const rows = rowsOf(...THREE)
    rows[1] = { ...rows[1], on: false, checks: 1, endpointUrl: 'https://other.example.test', accessClientId: 'cf-b', probeIp: '198.51.100.9' }
    expect(rowsToSave(rows)).toEqual({
      servers: [
        {
          id: 2,
          endpoint_url: 'https://other.example.test',
          access_client_id: 'cf-b',
          probe_ip: '198.51.100.9',
          enabled: false,
          checks_per_minute: 1
        }
      ]
    })
  })

  it('sends the secret only when it was typed, and no number while the field is empty or untouched', () => {
    const rows = rowsOf(...THREE)
    rows[0] = { ...rows[0], accessSecret: 'typed-secret', checks: null }
    expect(rowsToSave(rows)).toEqual({ servers: [{ id: 1, access_client_secret: 'typed-secret' }] })
  })

  it('sends a new server without an id, with what was typed into it', () => {
    const rows = [...rowsOf(entry()), { ...newServerRow([]), name: 'Second', endpointUrl: 'https://checker-b.example.test', probeIp: '203.0.113.11', accessClientId: 'cf-b', accessSecret: 's', checks: 2 }]
    expect(rowsToSave(rows)).toEqual({
      servers: [
        { name: 'Second', endpoint_url: 'https://checker-b.example.test', access_client_id: 'cf-b', access_client_secret: 's', probe_ip: '203.0.113.11', checks_per_minute: 2 }
      ]
    })
    // A number left out takes server 1's on the server, so it is left out here too.
    const bare = [...rowsOf(entry()), { ...newServerRow([]), endpointUrl: 'https://checker-b.example.test', probeIp: '203.0.113.11' }]
    expect(rowsToSave(bare)).toEqual({
      servers: [{ endpoint_url: 'https://checker-b.example.test', probe_ip: '203.0.113.11' }]
    })
  })

  it('sends remove_servers for a row marked removed, and nothing for its fields', () => {
    const rows = rowsOf(...THREE)
    rows[1] = { ...rows[1], removed: true, name: 'changed after the mark' }
    expect(rowsToSave(rows)).toEqual({ remove_servers: [2] })
    // Server 1 is never removed by the form: its row carries no Remove at all.
    const again = rowsOf(...THREE)
    again[0] = { ...again[0], removed: true }
    expect(rowsToSave(again)).toEqual({})
  })

  it('sends changes and removals together', () => {
    const rows = rowsOf(...THREE)
    rows[1] = { ...rows[1], removed: true }
    rows[2] = { ...rows[2], on: true }
    expect(rowsToSave(rows)).toEqual({ servers: [{ id: 3, enabled: true }], remove_servers: [2] })
  })
})

describe('where a refusal of the server stands', () => {
  it('stands in the row it names, under the field its words tell', () => {
    const rows = rowsOf(...THREE)
    expect(serverRefusalOf(new Error('invalid email validation settings: server 3: probe IP must be an IPv4 address'), rows)).toEqual({
      kind: 'row', key: 's3', field: 'probe', sentence: 'server 3: probe IP must be an IPv4 address'
    })
    expect(serverRefusalOf(new Error('server 2 has the address of server 1: two servers may not have the same host'), rows)).toEqual({
      kind: 'row', key: 's2', field: 'address', sentence: 'server 2 has the address of server 1: two servers may not have the same host'
    })
    expect(serverRefusalOf(new Error('invalid email validation settings: server 1: endpoint URL must be an http or https URL'), rows)).toEqual({
      kind: 'row', key: 's1', field: 'address', sentence: 'server 1: endpoint URL must be an http or https URL'
    })
    expect(serverRefusalOf(new Error('server 3: checks_per_minute must be between 1 and 4'), rows)).toEqual({
      kind: 'row', key: 's3', field: 'checks', sentence: 'server 3: checks_per_minute must be between 1 and 4'
    })
  })

  it('stands above the list when no row or no field can be told', () => {
    const rows = rowsOf(...THREE)
    expect(serverRefusalOf(new Error('there is no server 9'), rows)).toEqual({ kind: 'list', sentence: 'there is no server 9' })
    expect(serverRefusalOf(new Error('server 3 can not be removed: no idea'), rows)).toEqual({
      kind: 'list', sentence: 'server 3 can not be removed: no idea'
    })
    expect(serverRefusalOf(new Error('At least one server must stay on. To stop all checks, switch Enabled off instead.'), rows)).toEqual({
      kind: 'list',
      sentence: 'At least one server must stay on. To stop all checks, switch Enabled off instead.'
    })
  })

  it('belongs to the one new row when the sentence names the id the server gave it', () => {
    const rows = [...rowsOf(...THREE), { ...newServerRow([]), endpointUrl: 'https://checker-d.example.test', probeIp: '203.0.113.13' }]
    expect(serverRefusalOf(new Error('server 5: the probe IP is required'), rows)).toEqual({
      kind: 'row', key: 'new1', field: 'probe', sentence: 'server 5: the probe IP is required'
    })
  })

  it('reads nothing of the servers in an error that is not about them', () => {
    expect(serverRefusalOf(new Error('the pace of provider group gmail must be between 0 and 60'), rowsOf(...THREE))).toBeNull()
    expect(serverRefusalOf(new Error('offline'), rowsOf(...THREE))).toBeNull()
  })
})

describe('the notice of the providers\' numbers', () => {
  it('says each server while a new row makes the list more than one, until Save', () => {
    const one = rowsOf(entry())
    expect(serversNotice(one, 1)).toBeNull()
    expect(serversNotice([...one, newServerRow([])], 1)).toEqual({ kind: 'each' })
    expect(serversNotice(one, 3)).toEqual({ kind: 'together' })
    expect(serversNotice(rowsOf(...THREE), 3)).toBeNull()
  })

  it('counts a new row and not one marked removed', () => {
    const rows = [...rowsOf(entry()), newServerRow([])]
    expect(listRows(rows)).toHaveLength(2)
    expect(serversNotice(rows.map((row, index) => (index === 0 ? { ...row, removed: true } : row)), 1)).toBeNull()
  })
})

describe('what a row\'s Test connection asks for', () => {
  it('names a saved server by its id, and only what was typed over its fields', () => {
    const row = rowsOf(...THREE)[1]
    expect(rowTestRequest(row)).toEqual({ server_id: 2 })
    expect(rowTestRequest({ ...row, endpointUrl: 'https://other.example.test', accessClientId: 'cf-other', accessSecret: 'typed' })).toEqual({
      server_id: 2,
      endpoint_url: 'https://other.example.test',
      access_client_id: 'cf-other',
      access_client_secret: 'typed'
    })
  })

  it('names a new server by the flag, never by server 1\'s id', () => {
    const row = { ...newServerRow([]), endpointUrl: 'https://checker-d.example.test', accessClientId: 'cf-d', accessSecret: 's' }
    expect(rowTestRequest(row)).toEqual({
      new_server: true,
      endpoint_url: 'https://checker-d.example.test',
      access_client_id: 'cf-d',
      access_client_secret: 's'
    })
    const bare = { ...newServerRow([]), endpointUrl: 'https://checker-d.example.test' }
    expect(rowTestRequest(bare)).toEqual({ new_server: true, endpoint_url: 'https://checker-d.example.test' })
  })
})

describe('the host of an address', () => {
  it('is the host, and the text itself when it does not parse', () => {
    expect(hostOf('https://checker-b.example.test')).toBe('checker-b.example.test')
    expect(hostOf(' https://a.example.test:8443/x ')).toBe('a.example.test:8443')
    expect(hostOf('not a url')).toBe('not a url')
    expect(hostOf('')).toBe('')
  })
})
