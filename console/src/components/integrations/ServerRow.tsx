import { useEffect, useId, useRef, useState, type ReactNode } from 'react'
import { Alert, Button, Input, InputNumber, Switch } from 'antd'
import { Trans, useLingui } from '@lingui/react/macro'
import { plural } from '@lingui/core/macro'
import {
  testEmailValidationConnection,
  validationTestVerdict,
  type TestEmailValidationResult
} from '../../services/api/emailValidation'
import {
  checksInForce,
  hostOf,
  rowErrors,
  rowTestRequest,
  type ServerRow as ServerRowState,
  type ServerRowError,
  type ServerRowField
} from './servers'
import type { ServerState, ServerTone } from './useServerState'

const LINE = '!m-0 text-xs leading-[18px] text-[#4b5563]'
const ERROR = '!m-0 text-xs leading-[18px] text-[#cf1322]'
const LABEL = 'text-sm leading-[22px] text-[#1e1e1e]'

const DOT: Record<ServerTone, string> = { ok: 'bg-[#52c41a]', warn: 'bg-[#faad14]', off: 'bg-[#bfbfbf]' }

type TestState =
  | { kind: 'idle' }
  | { kind: 'running' }
  | { kind: 'result'; result: TestEmailValidationResult }
  | { kind: 'error'; message: string }

/** What a stopped save or a refused test puts in focus: the inputs of the row have these two. */
interface Focusable {
  focus: () => void
  nativeElement: HTMLElement | null
}

export interface ServerRowProps {
  row: ServerRowState
  isOwner: boolean
  /** The edit form is open (Edit was pressed, the row was added, or a save was stopped in it). */
  editing: boolean
  /** Server 1 cannot be removed; a row marked removed shows Undo instead. */
  canRemove: boolean
  /** The most checks a minute one server may be asked with this list. */
  maxChecks: number
  /** Server 1's checks a minute as the form holds it: what an untouched new row runs at. */
  firstChecks: number
  /** Whether this server has a secret stored (the credential hints). */
  storedSecret: boolean
  /** The last characters of the stored secret, for the field's placeholder. */
  secretHint?: string
  /** What the server does now; undefined for a new row and while nobody has said. */
  state?: ServerState
  /** What stopped Save in this row; typing in the row clears it. */
  error: ServerRowError | null
  /** The sentence of a save the server refused over this row; typing in the row clears it. */
  refusal: { field: ServerRowField; sentence: string } | null
  /** A stopped save puts its field in focus. `n` grows with every stop, also on a later press. */
  stop: { n: number; field: ServerRowField } | null
  testBase: { workspaceId: string; integrationId?: string }
  onToggle: (on: boolean) => void
  onEdit: () => void
  onClose: () => void
  /** Typing into the edit fields of the row. */
  onPatch: (patch: Partial<Pick<ServerRowState, 'name' | 'endpointUrl' | 'accessClientId' | 'accessSecret' | 'probeIp'>>) => void
  onChecks: (value: number | null) => void
  /** The checks field was left: an emptied one goes back to the number in force. */
  onSettleChecks: () => void
  onAskRemove: () => void
  onCancelNew: () => void
  onUndoRemove: () => void
}

/**
 * One checker server: its switch, its name (the host of its address when it has none), the
 * address, the address the checks come from and its checks a minute, and Test and Edit. Edit opens
 * the server's fields in the row, Remove server under them where it is allowed; a new row is the
 * edit form alone, with Cancel. Test asks for the row as it stands in the form: a saved server
 * names itself, a new one the flag, and what was typed goes over what is stored. A number outside
 * the list's bounds, an address that is no URL, a wrong IPv4 and a changed address without its
 * secret are said under their field and stop Save and Test; nothing is corrected silently.
 */
export function ServerRow({
  row,
  isOwner,
  editing,
  canRemove,
  maxChecks,
  firstChecks,
  storedSecret,
  secretHint,
  state,
  error,
  refusal,
  stop,
  testBase,
  onToggle,
  onEdit,
  onClose,
  onPatch,
  onChecks,
  onSettleChecks,
  onAskRemove,
  onCancelNew,
  onUndoRemove
}: ServerRowProps) {
  const { t } = useLingui()
  const [test, setTest] = useState<TestState>({ kind: 'idle' })
  // What a pressed Test refused in this row: shown like a stopped save, cleared by typing.
  const [testError, setTestError] = useState<ServerRowError | null>(null)
  const switchId = useId()
  const nameId = useId()
  const addressId = useId()
  const addressHelpId = useId()
  const probeId = useId()
  const probeHelpId = useId()
  const clientId = useId()
  const secretId = useId()
  const secretHelpId = useId()
  const checksId = useId()
  const checksHelpId = useId()
  // The fields a stop or a refusal puts in focus, by their name.
  const fieldRefs = useRef<Partial<Record<ServerRowField, Focusable | null>>>({})

  const isNew = row.stored === undefined
  const inForce = checksInForce(row, firstChecks)
  const shown = row.checks === undefined ? inForce : row.checks
  const name = row.name.trim() !== '' ? row.name : hostOf(row.endpointUrl)

  const words = (kind: ServerRowError['kind']): string => {
    switch (kind) {
      case 'nameMax':
        return t`The name may be at most 80 characters`
      case 'addressRequired':
        return t`Please enter the endpoint URL`
      case 'addressPattern':
        return t`The endpoint URL must start with http:// or https://`
      case 'probeRequired':
        return t`Enter the server's IPv4 address`
      case 'probePattern':
        return t`Enter an IPv4 address, like 203.0.113.7`
      case 'secretAgain':
        return t`The address changed: enter the access secret again`
      case 'secretMissing':
        return t`Enter the secret that goes with this client id`
      case 'clientIdMissing':
        return t`Enter the client id that goes with this secret`
      default:
        return t`Enter a whole number from 1 to ${maxChecks}`
    }
  }
  /** The sentence under a field: the server's refusal first, then what stopped Save or Test. */
  const under = (field: ServerRowField): { id: string; words: string } | null => {
    if (refusal?.field === field) return { id: 'refusal', words: refusal.sentence }
    if (error?.field === field) return { id: 'error', words: words(error.kind) }
    if (testError?.field === field) return { id: 'test', words: words(testError.kind) }
    return null
  }
  /** Typing clears what a pressed Test refused in the row; the save's marks the parent clears on patch. */
  const clearTestError = () => {
    setTestError(null)
  }
  // A result is about the address and the token it was asked with: typing in one of them throws it away, also one still on its way.
  const testRun = useRef(0)
  const forgetTest = () => {
    testRun.current++
    setTest({ kind: 'idle' })
  }

  // Every stop focuses its field again, also on a later press with the same wrong value.
  const seenStop = useRef(stop?.n ?? 0)
  useEffect(() => {
    if (!stop || stop.n === seenStop.current) return
    seenStop.current = stop.n
    const field = fieldRefs.current[stop.field]
    if (!field) return
    field.focus()
    const element = field.nativeElement
    // jsdom has no scrollIntoView; what it lacks is skipped, not thrown.
    if (element && typeof element.scrollIntoView === 'function') element.scrollIntoView({ block: 'center' })
  }, [stop])

  const statusWord = (status: string | undefined): string => {
    switch (status) {
      case 'safe':
        return t`safe`
      case 'risky':
        return t`risky`
      case 'invalid':
        return t`invalid`
      case 'unknown':
        return t`unknown`
      default:
        return status || t`unknown`
    }
  }

  const runTest = async () => {
    if (!isOwner) return
    // The same checks as Save, for the fields the test reads: an address it could not reach and
    // a token it was always going to send to a new address are not worth a probe. The list's own
    // bound plays no part here, so the count in the call is any count.
    const wrong = rowErrors(row, 1, storedSecret).find(({ field }) => field === 'address' || field === 'clientId' || field === 'secret')
    if (wrong) {
      setTestError(wrong)
      const field = fieldRefs.current[wrong.field]
      field?.focus()
      return
    }
    const mine = ++testRun.current
    setTest({ kind: 'running' })
    try {
      const result = await testEmailValidationConnection({
        workspace_id: testBase.workspaceId,
        ...(testBase.integrationId !== undefined && row.stored !== undefined
          ? { integration_id: testBase.integrationId }
          : {}),
        ...rowTestRequest(row)
      })
      if (mine === testRun.current) setTest({ kind: 'result', result })
    } catch (error) {
      if (mine !== testRun.current) return
      // The request itself failed (no answer, a session that ended, a refusal of the route):
      // the server's own verdicts, even the bad ones, come back as a result above.
      setTest({
        kind: 'error',
        message: error instanceof Error && error.message !== '' ? error.message : t`The connection test could not be run`
      })
    }
  }

  const testing = test.kind === 'running'

  const testOutcome = (): ReactNode => {
    if (test.kind === 'error') return <Alert type="error" showIcon title={test.message} className="mt-2" />
    if (test.kind !== 'result') return null
    const { result } = test
    const address = result.test_address
    const verdict = validationTestVerdict(result)
    if (verdict.kind === 'ok') {
      const status = statusWord(result.status)
      const version = result.reacher_version
      return (
        <Alert
          type="success"
          showIcon
          title={t`Reachable. Test address: ${address} is ${status}`}
          description={version ? t`Probe version: ${version}` : undefined}
          className="mt-2"
        />
      )
    }
    return (
      <Alert
        type="error"
        showIcon
        title={result.error || t`The connection test failed`}
        description={address ? t`Test address: ${address}` : undefined}
        className="mt-2"
      />
    )
  }

  const errorIdOf = (field: ServerRowField) => `${switchId}-${field}-error`
  /** What ties a field to its help and to what is wrong with it, for a screen reader. */
  const said = (field: ServerRowField, helpId?: string) => {
    const wrong = under(field) !== null
    return {
      'aria-describedby': [wrong ? errorIdOf(field) : '', helpId ?? ''].filter(Boolean).join(' ') || undefined,
      'aria-invalid': wrong || undefined
    }
  }
  const fieldError = (field: ServerRowField) => {
    const wrong = under(field)
    return wrong ? (
      <p id={errorIdOf(field)} className={ERROR} role="alert" data-testid={`server-${row.key}-${field}-error`}>
        {wrong.words}
      </p>
    ) : null
  }

  return (
    <div
      className="flex flex-col gap-2 border-0 border-solid border-[#f0f0f0] py-3 [&:not(:first-child)]:border-t"
      data-testid={`server-row-${row.key}`}
    >
      {/* A new row that is not open any more (another row's Edit was pressed) stays in sight with
          its host and its buttons, so it can still be opened, tested and cancelled. */}
      {isNew && editing ? null : (
        <div className="flex flex-wrap items-center gap-x-3 gap-y-2">
          {isNew ? null : (
            <Switch
              id={switchId}
              className="shrink-0"
              checked={row.on && !row.removed}
              disabled={!isOwner || row.removed}
              onChange={onToggle}
            />
          )}
          <div className="min-w-0 flex-1">
            {isNew ? (
              <div className={LABEL}>{name === '' ? t`A server without a name` : name}</div>
            ) : (
              <label htmlFor={switchId} className={LABEL}>
                {name === '' ? t`A server without a name` : name}
              </label>
            )}
            <p className={LINE}>
              {/* A server without a name is called by its host already. */}
              {[
                row.name.trim() === '' ? '' : hostOf(row.endpointUrl),
                row.probeIp.trim() === '' ? '' : t`checks from ${row.probeIp}`,
                t`${plural(inForce, { one: '# check a minute', other: '# checks a minute' })}`
              ]
                .filter(Boolean)
                .join(' · ')}
            </p>
            {state ? (
              <p className={`${LINE} flex items-baseline gap-1.5`} data-testid={`server-${row.key}-state`}>
                <span aria-hidden className={`h-2 w-2 shrink-0 rounded-full ${DOT[state.tone]}`} />
                <span>{state.line}</span>
              </p>
            ) : null}
          </div>
          {/* The buttons wrap under the text on a narrow screen; nothing scrolls sideways. */}
          <div className="flex shrink-0 gap-2 max-[480px]:basis-full">
            <Button size="small" onClick={() => void runTest()} loading={testing} disabled={!isOwner || row.removed}>
              {t`Test`}
            </Button>
            {editing && !row.removed ? (
              <Button size="small" onClick={onClose}>
                {t`Close`}
              </Button>
            ) : (
              <Button size="small" onClick={onEdit} disabled={!isOwner || row.removed}>
                {t`Edit`}
              </Button>
            )}
          </div>
        </div>
      )}

      {row.removed ? (
        <p className={LINE} data-testid={`server-${row.key}-removed`}>
          <Trans>
            Removed with your next Save.{' '}
            <Button type="link" size="small" className="!px-0" onClick={onUndoRemove}>
              Undo
            </Button>
          </Trans>
        </p>
      ) : null}

      {editing && !row.removed ? (
        <div className="flex flex-col gap-2.5 pt-1" data-testid={`server-${row.key}-edit`}>
          <div className="flex flex-col gap-1">
            <label htmlFor={nameId} className={LABEL}>
              {t`Name`}
            </label>
            <Input
              id={nameId}
              ref={(node) => {
                fieldRefs.current.name = node
              }}
              value={row.name}
              {...said('name')}
              disabled={!isOwner}
              onChange={(event) => {
                clearTestError()
                onPatch({ name: event.target.value })
              }}
            />
            {fieldError('name')}
          </div>

          <div className="flex flex-col gap-1">
            <label htmlFor={addressId} className={LABEL}>
              {t`Address`}
            </label>
            <Input
              id={addressId}
              ref={(node) => {
                fieldRefs.current.address = node
              }}
              value={row.endpointUrl}
              disabled={!isOwner}
              placeholder="https://checker.example.com"
              {...said('address', addressHelpId)}
              onChange={(event) => {
                clearTestError()
                forgetTest()
                onPatch({ endpointUrl: event.target.value })
              }}
            />
            {fieldError('address')}
            <p id={addressHelpId} className={LINE}>
              {t`Starts with https://`}
            </p>
          </div>

          <div className="flex flex-col gap-1">
            <label htmlFor={probeId} className={LABEL}>
              {t`Checks from`}
            </label>
            <Input
              id={probeId}
              ref={(node) => {
                fieldRefs.current.probe = node
              }}
              value={row.probeIp}
              disabled={!isOwner}
              placeholder="203.0.113.7"
              {...said('probe', probeHelpId)}
              onChange={(event) => {
                clearTestError()
                onPatch({ probeIp: event.target.value })
              }}
            />
            {fieldError('probe')}
            <p id={probeHelpId} className={LINE}>
              {t`The server's own address on the internet. Mail providers see this one.`}
            </p>
          </div>

          <div className="flex flex-col gap-1">
            <label htmlFor={clientId} className={LABEL}>
              {t`Cloudflare Access client id`}
            </label>
            <Input
              id={clientId}
              ref={(node) => {
                fieldRefs.current.clientId = node
              }}
              value={row.accessClientId}
              {...said('clientId')}
              disabled={!isOwner}
              autoComplete="off"
              onChange={(event) => {
                clearTestError()
                forgetTest()
                onPatch({ accessClientId: event.target.value })
              }}
            />
            {fieldError('clientId')}
          </div>

          <div className="flex flex-col gap-1">
            <label htmlFor={secretId} className={LABEL}>
              {t`Cloudflare Access client secret`}
            </label>
            <Input.Password
              id={secretId}
              ref={(node) => {
                fieldRefs.current.secret = node
              }}
              value={row.accessSecret}
              disabled={!isOwner}
              autoComplete="new-password"
              // Which secret is in place is the owner's to know.
              placeholder={isOwner && secretHint ? `••••••••${secretHint}` : undefined}
              {...said('secret', secretHelpId)}
              onChange={(event) => {
                clearTestError()
                forgetTest()
                onPatch({ accessSecret: event.target.value })
              }}
            />
            {fieldError('secret')}
            <p id={secretHelpId} className={LINE}>
              {storedSecret
                ? t`Leave blank to keep the stored secret`
                : t`Leave the client id and the secret blank if the endpoint is not behind Cloudflare Access`}
            </p>
          </div>

          <div className="flex flex-col gap-1">
            <label htmlFor={checksId} className={LABEL}>
              {t`Checks a minute`}
            </label>
            <InputNumber
              id={checksId}
              ref={(node) => {
                fieldRefs.current.checks = node
              }}
              value={shown}
              disabled={!isOwner}
              // No min and no max: a number outside the list's bounds is kept as typed and
              // refused under the field, never silently corrected.
              step={1}
              style={{ width: 120 }}
              {...said('checks', maxChecks < 16 ? checksHelpId : undefined)}
              onChange={(value) => {
                clearTestError()
                onChecks(value)
              }}
              onBlur={onSettleChecks}
            />
            {fieldError('checks')}
            {maxChecks < 16 ? (
              <p id={checksHelpId} className={LINE}>
                {t`With more than one server each may do at most 4 checks a minute`}
              </p>
            ) : null}
          </div>

          <div className="flex flex-wrap gap-2 pt-1">
            <Button size="small" onClick={() => void runTest()} loading={testing} disabled={!isOwner}>
              {t`Test`}
            </Button>
            {isNew ? (
              <Button size="small" onClick={onCancelNew}>
                {t`Cancel`}
              </Button>
            ) : canRemove ? (
              <Button size="small" danger onClick={onAskRemove} disabled={!isOwner}>
                {t`Remove server`}
              </Button>
            ) : null}
          </div>

          {isNew ? (
            <p className={LINE} data-testid={`server-${row.key}-note`}>
              {t`It starts with your next Save. New people are split over all servers that are on.`}
            </p>
          ) : null}
        </div>
      ) : null}

      <div aria-live="polite" className="empty:hidden">
        {testing ? <p className={LINE}>{t`Testing the connection: a probe can take up to 90 seconds`}</p> : testOutcome()}
      </div>
    </div>
  )
}
