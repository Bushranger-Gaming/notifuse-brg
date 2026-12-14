import React, { useEffect, useRef, useState } from 'react'
import { Alert, Button, Form, Input, InputNumber, Switch, message } from 'antd'
import { useLingui } from '@lingui/react/macro'
import { Integration, Workspace } from '../../services/api/types'
import type { EmailValidationSettings } from '../../services/api/workspace'
import {
  testEmailValidationConnection,
  validationTestVerdict,
  type TestEmailValidationRequest,
  type TestEmailValidationResult
} from '../../services/api/emailValidation'
import { ApiError } from '../../services/api/errors'
import { resolveWorkspaceTimezone } from '../../lib/workspaceTimezone'
import { ProviderChoices } from './ProviderChoices'
import { ProviderOffQuestion } from './ProviderOffQuestion'
import { ProviderPace } from './ProviderPace'
import {
  fallbackPerMinute,
  groupsToSave,
  MAX_PACE_MINUTES,
  MIN_PACE_MINUTES,
  newlyOff,
  readChoices,
  storedPaceMinutes,
  type Choice,
  type Choices,
  type Provider
} from './providerChoices'
import {
  firstWrongPace,
  groupPaceInRange,
  paceRefusalOf,
  paceRows,
  pacesToSave,
  readGroupPace,
  type PaceRefusal
} from './providerPace'
import {
  checksInRange as mailChecksInRange,
  laneInRange,
  laneShown,
  laneToSave,
  mailServerError,
  mailServersOn,
  mailServerToSave,
  MAX_MAIL_LANE_PER_MINUTE,
  MIN_MAIL_LANE_PER_MINUTE,
  rangeOf,
  readLane,
  readMailServer,
  settleNumber,
  type MailServerFieldError,
  type MailServerForm,
  type NumberField
} from './mailServer'
import { useWaitingPeople, waitingAt } from './useWaitingPeople'
import { ServersCard, type NoticeLine } from './ServersCard'
import { RemoveServerQuestion } from './RemoveServerQuestion'
import {
  firstServerError,
  hostOf,
  laneChecksOf,
  listRows,
  newServerRow,
  readServerRows,
  rowsToSave,
  serverRefusalOf,
  serversNotice,
  type ServerRow,
  type ServerRowError,
  type ServerRowField
} from './servers'
import { useProviderName } from '../import_validation/job/labels'
import { useServerState } from './useServerState'

interface EmailValidationIntegrationProps {
  integration?: Integration
  workspace: Workspace
  onSave: (integration: Integration) => Promise<void>
  isOwner: boolean
  formRef?: React.RefObject<{ submit: () => void } | null>
}

// What a new integration starts with. The retry delay is the server's own default
// (internal/domain/email_validation_integration.go), which an unset value means on the wire, so
// the form shows the number that is in force instead of an empty box. The pace per minute is no
// field any more (the server limits nothing by it): the stored one goes back unchanged, 4 for a new integration.
const DEFAULT_NAME = 'Email validation'
const DEFAULT_PACE_PER_MINUTE = 4
const DEFAULT_DAILY_CAP = 5000
const MAX_DAILY_CAP = 1000000
const DEFAULT_UNKNOWN_RETRY_MINUTES = 30
const MAX_UNKNOWN_RETRY_MINUTES = 24 * 60

// Key of the hint the server returns for the stored secret (Integration.credential_hints).
const SECRET_HINT_KEY = 'email_validation.access_client_secret'

// The fields Test connection reads. A change to any of them makes an earlier answer stale.
const CONNECTION_FIELDS = ['endpoint_url', 'access_client_id', 'access_client_secret'] as const

interface FormValues {
  name?: string
  endpoint_url?: string
  access_client_id?: string
  access_client_secret?: string
  enabled?: boolean
  mail_lane_per_minute?: number | null
  daily_cap?: number | null
  unknown_retry_minutes?: number | null
  typo_suggestions?: boolean
  disposable_check?: boolean
}

type TestState =
  | { kind: 'idle' }
  | { kind: 'running' }
  | { kind: 'result'; result: TestEmailValidationResult }
  | { kind: 'error'; message: string }

/** The trimmed text, or undefined when there is none: what a request leaves out. */
const filled = (value: string | undefined): string | undefined => {
  const trimmed = (value ?? '').trim()
  return trimmed === '' ? undefined : trimmed
}

/**
 * Whether two endpoint URLs differ in scheme, host or port - the part that decides where the
 * access token would be sent (the server checks the same thing). A path difference alone is not
 * a change. An unusable URL is never treated as changed: the endpoint's own rule refuses it.
 */
const endpointAddressChanged = (oldURL: string | undefined, newURL: string | undefined): boolean => {
  if (!filled(oldURL) || !filled(newURL)) return false
  let oldEndpoint: URL
  let newEndpoint: URL
  try {
    oldEndpoint = new URL(oldURL!.trim())
    newEndpoint = new URL(newURL!.trim())
  } catch {
    return false
  }
  return oldEndpoint.protocol !== newEndpoint.protocol || oldEndpoint.host !== newEndpoint.host
}

export const EmailValidationIntegration: React.FC<EmailValidationIntegrationProps> = ({
  integration,
  workspace,
  onSave,
  isOwner,
  formRef
}) => {
  const { t } = useLingui()
  const nameOf = useProviderName()
  const [form] = Form.useForm<FormValues>()
  // The checks a minute in all, as typed: the line under Advanced says it while somebody types.
  const mailLaneTyped = Form.useWatch('mail_lane_per_minute', form)
  const [test, setTest] = useState<TestState>({ kind: 'idle' })
  // What Microsoft and Yahoo are set to. It counts from Save, so it is the form's own and not part of the Form's values.
  const storedChoices = readChoices(integration?.email_validation_settings?.groups)
  const [choices, setChoices] = useState<Choices>(storedChoices)
  // The pace between Microsoft's checks, in minutes: what the form shows, and sent only when it was changed.
  const storedMicrosoft = integration?.email_validation_settings?.groups?.microsoft
  const [paceMinutes, setPaceMinutes] = useState<number | null>(storedPaceMinutes(storedMicrosoft))
  // How Microsoft is asked by its mail server: what the form shows. It counts from Save, like the choices.
  const storedMailServer = integration?.email_validation_settings?.microsoft_mail_server
  const [mailServer, setMailServer] = useState<MailServerForm>(readMailServer(storedMailServer))
  // What a refused save of the mail server part has to show: every refusal opens its Advanced on
  // the field it was refused for. `n` only grows, so a repeated press with the same error counts too.
  const [mailServerRefusal, setMailServerRefusal] = useState<{ n: number; field: MailServerFieldError } | null>(null)
  // The checks a minute typed for each provider group (the rows are not Form fields); a group not in
  // it shows the number in force. What the server refused over one group's pace, to show under its field.
  const [paces, setPaces] = useState<Record<string, number | null>>({})
  const [paceRefusal, setPaceRefusal] = useState<PaceRefusal | null>(null)
  // A number outside 1 to 60 stopped Save: its field is put in focus, again on every later press.
  const [paceStop, setPaceStop] = useState<{ n: number; group: string } | null>(null)
  // The checker servers, when the server answers them: the rows as the form holds them, which row's
  // edit is open, what a stopped save refused (per row and above the list), and the removal asked about.
  const storedServers = integration?.email_validation_settings?.servers
  const serversAnswered = Array.isArray(storedServers)
  const [serverRows, setServerRows] = useState<ServerRow[]>(() => readServerRows(storedServers))
  const [editingServer, setEditingServer] = useState<string | null>(null)
  const [removeKey, setRemoveKey] = useState<string | null>(null)
  const [serverStop, setServerStop] = useState<{ n: number; key: string; field: ServerRowField } | null>(null)
  const [serverStopError, setServerStopError] = useState<{ key: string; error: ServerRowError } | null>(null)
  const [serverRefusal, setServerRefusal] = useState<{ key: string; field: ServerRowField; sentence: string } | null>(null)
  const [serverListMessage, setServerListMessage] = useState<{ kind: 'refusal' | 'blocked'; sentence: string } | null>(null)
  const { waiting, read } = useWaitingPeople(workspace.id, Boolean(integration))
  // The rows of the groups' own paces: every group the validator's status or the stored settings
  // names, joined with anything already typed. Read here so Save judges the same rows the form shows.
  const paceRowsList = paceRows(waiting, integration?.email_validation_settings?.groups, paces)
  // The question Save asks when Off is newly chosen. `attempt` numbers every Save, so that an answer to the question
  // (or a number that comes back after Cancel) counts once and only for the attempt it belongs to.
  const [asking, setAsking] = useState<{ values: FormValues; id: number } | null>(null)
  const attempt = useRef(0)
  const busy = useRef(false)

  // Expose form instance to parent via ref
  useEffect(() => {
    if (formRef) {
      ;(formRef as React.MutableRefObject<{ submit: () => void } | null>).current = form
    }
  }, [form, formRef])

  useEffect(() => {
    const settings = integration?.email_validation_settings
    if (integration && settings) {
      form.setFieldsValue({
        name: integration.name,
        endpoint_url: settings.endpoint_url || '',
        access_client_id: settings.access_client_id || '',
        // The server never returns the secret, so the box starts empty and blank means keep.
        access_client_secret: '',
        // Missing reads as on, like everywhere else.
        enabled: settings.enabled !== false,
        // Missing, zero or out of range on the wire means "the default", which is the number in force.
        mail_lane_per_minute: readLane(settings.mail_lane_per_minute),
        // Zero is a real choice here (only the pace limits), so it is shown as it is.
        daily_cap: settings.daily_cap ?? 0,
        unknown_retry_minutes: settings.unknown_retry_minutes || DEFAULT_UNKNOWN_RETRY_MINUTES,
        // Absent means on.
        typo_suggestions: settings.typo_suggestions ?? true,
        disposable_check: settings.disposable_check ?? true
      })
    } else {
      form.setFieldsValue({
        name: DEFAULT_NAME,
        endpoint_url: '',
        access_client_id: '',
        access_client_secret: '',
        enabled: true,
        mail_lane_per_minute: readLane(undefined),
        daily_cap: DEFAULT_DAILY_CAP,
        unknown_retry_minutes: DEFAULT_UNKNOWN_RETRY_MINUTES,
        typo_suggestions: true,
        disposable_check: true
      })
    }
    setChoices(readChoices(settings?.groups))
    setPaceMinutes(storedPaceMinutes(settings?.groups?.microsoft))
    setMailServer(readMailServer(settings?.microsoft_mail_server))
    setPaces({})
    setPaceRefusal(null)
    setServerRows(readServerRows(settings?.servers))
    setEditingServer(null)
    setRemoveKey(null)
    setServerStop(null)
    setServerStopError(null)
    setServerRefusal(null)
    setServerListMessage(null)
  }, [integration, form])

  const storedClientId = integration?.email_validation_settings?.access_client_id?.trim() ?? ''
  const storedEndpoint = integration?.email_validation_settings?.endpoint_url ?? ''
  const secretHint = integration?.credential_hints?.[SECRET_HINT_KEY]
  // A client id is only ever stored together with its secret, so either one says there is one.
  const hasStoredSecret = Boolean(integration) && (Boolean(secretHint) || storedClientId !== '')

  // The stored secret belongs to the stored endpoint address: when the typed endpoint's scheme,
  // host or port differs, the secret must be typed again before anything is saved or sent.
  const secretRequiredByAddressChange = (
    endpoint: string | undefined,
    secret: string | undefined
  ): boolean =>
    hasStoredSecret && filled(endpoint) !== undefined && !filled(secret) &&
    endpointAddressChanged(storedEndpoint, endpoint)

  // ---- The checker servers (an older server answers none: then this part is not shown at all) ----

  const serverList = listRows(serverRows)
  const serverListCount = serverList.length
  // The numbers of the providers count for each server while the list holds more than one.
  const perServer = serversAnswered ? serverListCount > 1 : undefined

  // Whether a row's server has a secret stored: the credential hints name it (server 1 under
  // today's key, the others under their own), and an access id is only ever stored with its secret.
  const secretOf = (row: ServerRow): { stored: boolean; hint?: string } => {
    if (row.stored === undefined) return { stored: false }
    const hint =
      row.stored.id === 1
        ? integration?.credential_hints?.[SECRET_HINT_KEY]
        : integration?.credential_hints?.[`email_validation.servers.${row.stored.id}.access_client_secret`]
    return { stored: Boolean(hint) || row.stored.accessClientId !== '', hint }
  }

  // Typing in a row clears what it was refused or stopped for; anything in the card clears the
  // sentence above the list.
  const clearServerMarks = (key: string) => {
    if (serverStopError?.key === key) setServerStopError(null)
    if (serverRefusal?.key === key) setServerRefusal(null)
    setServerListMessage(null)
  }

  const oneStaysOn = (): { kind: 'blocked'; sentence: string } => ({
    kind: 'blocked',
    sentence: t`At least one server must stay on. To stop all checks, switch Enabled off instead.`
  })

  const toggleServer = (key: string, on: boolean) => {
    const row = serverRows.find((candidate) => candidate.key === key)
    if (row === undefined) return
    // The last server that is on stays on: to stop all checks the integration's own switch is the way.
    if (!on && serverRows.filter((candidate) => !candidate.removed && candidate.on).length === 1) {
      setServerListMessage(oneStaysOn())
      return
    }
    clearServerMarks(key)
    setServerRows((current) => current.map((candidate) => (candidate.key === key ? { ...candidate, on } : candidate)))
  }

  const patchServer = (
    key: string,
    patch: Partial<Pick<ServerRow, 'name' | 'endpointUrl' | 'accessClientId' | 'accessSecret' | 'probeIp'>>
  ) => {
    clearServerMarks(key)
    setServerRows((current) =>
      current.map((candidate) => (candidate.key === key ? { ...candidate, ...patch } : candidate))
    )
  }

  const changeServerChecks = (key: string, value: number | null) => {
    clearServerMarks(key)
    setServerRows((current) =>
      current.map((candidate) => (candidate.key === key ? { ...candidate, checks: value } : candidate))
    )
  }

  // An emptied field goes back to the number in force when it is left: the untouched state, which sends nothing.
  const settleServerChecks = (key: string) => {
    setServerRows((current) =>
      current.map((candidate) => (candidate.key === key && candidate.checks === null ? { ...candidate, checks: undefined } : candidate))
    )
  }

  const addServer = () => {
    setServerListMessage(null)
    const row = newServerRow(serverRows)
    setServerRows((current) => [...current, row])
    setEditingServer(row.key)
  }

  const askRemoveServer = (key: string) => {
    const row = serverRows.find((candidate) => candidate.key === key)
    if (row === undefined) return
    // Taking out the last server that is on would stop every check: stopped at once, like the switch.
    if (row.on && serverRows.filter((candidate) => !candidate.removed && candidate.on).length === 1) {
      setServerListMessage(oneStaysOn())
      return
    }
    setRemoveKey(key)
  }

  // What the checker's status says of a saved server: it is about the settings as they are saved, not as they stand in the form.
  const serverState = useServerState(resolveWorkspaceTimezone(workspace.settings?.timezone))
  const serverStatusOf = (row: ServerRow) =>
    waiting.kind === 'ready' ? waiting.servers?.find((server) => server.id === row.stored?.id) : undefined

  const removingServer = serverRows.find((row) => row.key === removeKey) ?? null

  // The notice of the numbers of the providers: their checks a minute and Microsoft's checks by
  // the mail server count for each server now, one line each with the sum over the servers in the list.
  const notice: { kind: 'each'; lines: NoticeLine[] } | { kind: 'together' } | null = serversAnswered
    ? (() => {
        const kind = serversNotice(serverRows, storedServers!.length)
        if (kind === null) return null
        if (kind.kind === 'together') return { kind: 'together' }
        // Only the servers that are on ask anybody.
        const serversOn = serverList.filter((row) => row.on).length
        const lines: NoticeLine[] = paceRowsList
          .filter((row) => row.field)
          .map((row) => {
            const typed = paces[row.group]
            const each = groupPaceInRange(typed) ? typed : readGroupPace(integration?.email_validation_settings?.groups?.[row.group])
            return { label: nameOf(row.group), each, sum: each * serversOn }
          })
        if (mailServersOn(mailServer) > 0) {
          const base = readMailServer(storedMailServer)
          const typed = mailServer.checksPerMinute ?? base.checksPerMinute
          const each = mailChecksInRange(typed) ? typed : base.checksPerMinute
          lines.push({ label: t`Microsoft's mail server`, each, sum: each * serversOn })
        }
        return { kind: 'each' as const, lines }
      })()
    : null

  const save = async (values: FormValues, picked: Choices) => {
    try {
      const stored = integration?.email_validation_settings
      // With both mail server switches on the pace of the web page is not shown, so what was typed there is not sent.
      const choiceGroups = groupsToSave(stored?.groups, picked, mailServersOn(mailServer) === 2 ? null : paceMinutes)
      // Only the groups whose own pace was changed; joined with the choices over the same or other groups.
      const paceGroups = pacesToSave(stored?.groups, paces)
      const groups = choiceGroups || paceGroups ? { ...paceGroups, ...choiceGroups } : undefined
      // The mail server part is shown only while Microsoft is on Check; with Pause or Off what was changed is not sent.
      const microsoftMailServer = picked.microsoft === 'check' ? mailServerToSave(stored?.microsoft_mail_server, mailServer) : undefined
      const enabled = values.enabled ?? true
      const enabledChanged = !integration || enabled !== (stored?.enabled !== false)

      // The servers card holds server 1's fields, entry by entry: only the changed entries and
      // their changed fields go out, and the fields of today (endpoint_url, access_*,
      // mail_lane_per_minute) never: they are server 1's, and sent as this form opened with them they
      // would put back what another owner changed meanwhile.
      const serverSave = serversAnswered ? rowsToSave(serverRows) : undefined
      const clientId = filled(values.access_client_id)
      const secret = filled(values.access_client_secret)
      const mailLane = laneToSave(stored?.mail_lane_per_minute, values.mail_lane_per_minute)

      const settings: EmailValidationSettings = {
        ...(stored?.provider ? { provider: stored.provider } : {}),
        ...(serversAnswered
          ? {}
          : {
              endpoint_url: (values.endpoint_url ?? '').trim(),
              ...(clientId ? { access_client_id: clientId } : {}),
              // Only when typed. A blank secret on update is how the server is told to keep the stored
              // one, and the console has nothing else to send in its place.
              ...(secret ? { access_client_secret: secret } : {})
            }),
        // On an update only when it differs from the stored switch (a missing one reads as on): the server keeps what a
        // save leaves out, so another owner's switch is not put back. A new integration always sends it.
        ...(enabledChanged ? { enabled } : {}),
        pace_per_minute: stored?.pace_per_minute ?? DEFAULT_PACE_PER_MINUTE,
        // A server that answers its checkers as a list keeps a cap that is left out, so it goes only when it was changed. An
        // older one reads a missing cap as none: there it always goes.
        ...(serversAnswered && (values.daily_cap ?? DEFAULT_DAILY_CAP) === (stored?.daily_cap ?? 0)
          ? {}
          : { daily_cap: values.daily_cap ?? DEFAULT_DAILY_CAP }),
        unknown_retry_minutes: values.unknown_retry_minutes ?? DEFAULT_UNKNOWN_RETRY_MINUTES,
        typo_suggestions: values.typo_suggestions ?? true,
        disposable_check: values.disposable_check ?? true,
        // Only the providers whose choice changed: the server keeps everything a save does not name.
        ...(groups ? { groups } : {}),
        ...(serversAnswered ? {} : mailLane !== undefined ? { mail_lane_per_minute: mailLane } : {}),
        ...(serverSave?.servers ? { servers: serverSave.servers } : {}),
        ...(serverSave?.remove_servers ? { remove_servers: serverSave.remove_servers } : {}),
        // Only what changed in it (see mailServerToSave): the server keeps what a save leaves out.
        ...(microsoftMailServer ? { microsoft_mail_server: microsoftMailServer } : {})
      }

      const integrationData: Integration = {
        id: integration?.id || `int_${Date.now()}`,
        name: filled(values.name) ?? DEFAULT_NAME,
        type: 'email_validation',
        email_validation_settings: settings,
        created_at: integration?.created_at || new Date().toISOString(),
        updated_at: new Date().toISOString()
      }

      await onSave(integrationData)
    } catch (error) {
      // A refused group pace is said under its own field, not as a toast on top of it.
      const refused = paceRefusalOf(error)
      if (refused && paceRowsList.some((row) => row.field && row.group === refused.group)) {
        setPaceRefusal(refused)
        return
      }
      // A refusal of the servers part stands where it belongs: in the row it is about when it can
      // be told (its address, its IPv4, its checks a minute), else above the list. Never as a
      // second message on top of that.
      if (serversAnswered) {
        const serverRefused = serverRefusalOf(error, serverRows)
        if (serverRefused !== null) {
          if (serverRefused.kind === 'row') {
            setServerRefusal({
              key: serverRefused.key,
              field: serverRefused.field,
              sentence: serverRefused.sentence
            })
            setEditingServer(serverRefused.key)
          } else {
            setServerListMessage({ kind: 'refusal', sentence: serverRefused.sentence })
          }
          return
        }
      }
      console.error('Failed to save email validation integration:', error)
      message.error(
        error instanceof ApiError && error.status === 403
          ? t`Only workspace owners can change this.`
          : t`Failed to save integration`
      )
    } finally {
      busy.current = false
    }
  }

  const handleSave = async (values: FormValues) => {
    if (!isOwner) {
      message.error(t`Only workspace owners can modify integrations`)
      return
    }
    // A number outside its range, or a text outside 10 to 200 characters (empty allowed), stops the save: the field
    // under it says why, and the same words are said once more. The part is only refused while it is shown (Check
    // chosen). What was refused can sit under a closed Advanced: the part opens it on the first wrong field.
    if (choices.microsoft === 'check') {
      const error = mailServerError(mailServer, storedMailServer)
      if (error !== null) {
        if (error === 'checks') message.error(t`Enter a whole number from 1 to 16`)
        else if (error === 'text') message.error(t`Enter 10 to 200 characters, or leave it empty`)
        else {
          const { min, max } = rangeOf(error, mailServer, storedMailServer)
          message.error(t`Enter a whole number from ${min} to ${max}`)
        }
        setMailServerRefusal((current) => ({ n: (current?.n ?? 0) + 1, field: error }))
        return
      }
    }
    // A group's own pace outside 1 to 60 stops the save the same way: said under its field, which
    // is put in focus, and never corrected silently.
    const wrongPace = firstWrongPace(paceRowsList, paces)
    if (wrongPace !== null) {
      message.error(t`Enter a whole number from 1 to 60`)
      setPaceStop((current) => ({ n: (current?.n ?? 0) + 1, group: wrongPace }))
      return
    }
    // A row of the servers stops the save the same way: a name over 80 characters, an address that
    // is no URL, a missing or wrong IPv4, a changed address without its secret, an access id
    // without a secret, or a number outside the list's bounds. Said under the row's field, which
    // is put in focus with its edit form open, and never corrected silently.
    if (serversAnswered) {
      // Each step is stopped on its own, but a new server that was counted on can be cancelled after the others went off.
      if (!serverRows.some((row) => !row.removed && row.on)) {
        setServerListMessage(oneStaysOn())
        return
      }
      const wrongServer = firstServerError(serverRows, (row) => secretOf(row).stored)
      if (wrongServer !== null) {
        setServerStop((current) => ({
          n: (current?.n ?? 0) + 1,
          key: wrongServer.row.key,
          field: wrongServer.error.field
        }))
        setServerStopError({ key: wrongServer.row.key, error: wrongServer.error })
        setEditingServer(wrongServer.row.key)
        return
      }
    }
    // A second press while the first is still deciding or saving does nothing.
    if (busy.current) return
    busy.current = true
    // What the server refused last time is over: this save gets an answer of its own.
    setPaceRefusal(null)
    setServerStopError(null)
    setServerRefusal(null)

    const off = newlyOff(storedChoices, choices)
    if (off.length === 0) {
      await save(values, choices)
      return
    }
    // Off is newly chosen. The number is read afresh now; the question opens at once when the form already shows a
    // warning (somebody waits, or the number is not known), and it only opens at all when somebody waits.
    const id = ++attempt.current
    if (off.some((provider) => waitingAt(waiting, provider) !== 0)) setAsking({ values, id })
    const answer = await read()
    if (id !== attempt.current) return
    if (off.every((provider) => waitingAt(answer, provider) === 0)) {
      setAsking(null)
      await save(values, choices)
      return
    }
    setAsking({ values, id })
  }

  const choose = (provider: Provider, choice: Choice) => {
    setChoices((current) => ({ ...current, [provider]: choice }))
    if (choice === 'off' && storedChoices[provider] !== 'off') void read()
  }

  // A pace that was typed is rounded to the half minute when the field is left, and kept inside the bounds. An emptied
  // field goes back to the saved pace: nobody makes Microsoft faster by deleting a number.
  const settlePace = () =>
    setPaceMinutes((current) =>
      current === null || current === storedPaceMinutes(storedMicrosoft)
        ? storedPaceMinutes(storedMicrosoft)
        : Math.min(MAX_PACE_MINUTES, Math.max(MIN_PACE_MINUTES, Math.round(current * 2) / 2))
    )

  // An emptied number of the mail server part goes back to the stored one (or its default) when its field is left; a
  // typed one stays as typed, even outside its range: that is said under the field and stops Save, not corrected here.
  const settleMailServerNumber = (field: NumberField) =>
    setMailServer((current) => ({ ...current, [field]: settleNumber(current[field], readMailServer(storedMailServer)[field]) }))

  // An emptied field of the checks a minute in all goes back to the number the stored one reads as (4 for a new
  // integration) when it is left, like the numbers of the mail server part.
  const settleLane = () => {
    const typed: unknown = form.getFieldValue('mail_lane_per_minute')
    if (typed === null || typed === undefined || typed === '') {
      form.setFieldValue('mail_lane_per_minute', readLane(integration?.email_validation_settings?.mail_lane_per_minute))
    }
  }

  // What was typed for a group's own pace. Typing in a field clears what the server refused for it.
  const changeGroupPace = (group: string, value: number | null) => {
    setPaces((current) => ({ ...current, [group]: value }))
    if (paceRefusal?.group === group) setPaceRefusal(null)
  }

  // An emptied field of a group's own pace goes back to the number in force when it is left, like
  // the others: the untouched state, which sends nothing.
  const settleGroupPace = (group: string) => {
    setPaces((current) => {
      if (!(group in current) || current[group] !== null) return current
      const next = { ...current }
      delete next[group]
      return next
    })
  }

  // The providers the question names: Off newly chosen, and somebody waits or how many is not known.
  const named = newlyOff(storedChoices, choices).filter((provider) => waitingAt(waiting, provider) !== 0)

  /** An answer to the question counts once, for the Save it belongs to. Returns the form's values, or null when it was answered. */
  const answerQuestion = (): FormValues | null => {
    if (!asking || asking.id !== attempt.current) return null
    attempt.current++
    setAsking(null)
    return asking.values
  }

  const cancelQuestion = () => {
    if (answerQuestion()) busy.current = false
  }

  const switchOff = () => {
    const values = answerQuestion()
    if (values) void save(values, choices)
  }

  const pauseInstead = () => {
    const values = answerQuestion()
    if (!values) return
    const picked = { ...choices }
    for (const provider of named) picked[provider] = 'pause'
    setChoices(picked)
    void save(values, picked)
  }

  const handleTestConnection = async () => {
    if (!isOwner) return

    // The same checks as Save, for the three fields the test reads: a test that the server would
    // answer with a 400 or with a refused token it was always going to send is not worth a probe.
    try {
      await form.validateFields([...CONNECTION_FIELDS])
    } catch {
      return
    }

    const values = form.getFieldsValue([...CONNECTION_FIELDS])
    const endpoint = filled(values.endpoint_url)
    const clientId = filled(values.access_client_id)
    const secret = filled(values.access_client_secret)

    // What was typed is sent as typed; whatever is blank falls back, on the server, to the stored
    // integration, so the stored secret never has to reach the browser to be tested.
    const request: TestEmailValidationRequest = {
      workspace_id: workspace.id,
      ...(integration ? { integration_id: integration.id } : {}),
      ...(endpoint ? { endpoint_url: endpoint } : {}),
      ...(clientId ? { access_client_id: clientId } : {}),
      ...(secret ? { access_client_secret: secret } : {})
    }

    setTest({ kind: 'running' })
    try {
      setTest({ kind: 'result', result: await testEmailValidationConnection(request) })
    } catch (error) {
      // The request itself failed (no answer, a session that ended, a refusal of the route):
      // the server's own verdicts, even the bad ones, come back as a result above.
      setTest({
        kind: 'error',
        message:
          error instanceof Error && error.message
            ? error.message
            : t`The connection test could not be run`
      })
    }
  }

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

  const renderTestOutcome = (): React.ReactNode => {
    if (test.kind === 'error') {
      return <Alert type="error" showIcon title={test.message} className="mt-3" />
    }
    if (test.kind !== 'result') return null

    const { result } = test
    const address = result.test_address
    // The answer is read through the one verdict every reader of a test shares.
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
          className="mt-3"
        />
      )
    }
    return (
      <Alert
        type="error"
        showIcon
        title={result.error || t`The connection test failed`}
        description={address ? t`Test address: ${address}` : undefined}
        className="mt-3"
      />
    )
  }

  const testing = test.kind === 'running'

  return (
    <Form<FormValues>
      form={form}
      layout="vertical"
      onFinish={handleSave}
      disabled={!isOwner}
      onValuesChange={(changed) => {
        // An answer about the endpoint and token that were typed says nothing about new ones.
        if (CONNECTION_FIELDS.some((field) => field in changed)) {
          setTest((current) => (current.kind === 'running' ? current : { kind: 'idle' }))
        }
        // Whether the secret is required depends on the endpoint's address: rejudge it whenever
        // that changes, so the "enter the access secret again" rule shows without a submit.
        if ('endpoint_url' in changed) {
          void form.validateFields(['access_client_secret']).catch(() => undefined)
        }
      }}
    >
      <Form.Item
        label={t`Integration Name`}
        name="name"
        rules={[{ required: true, message: t`Please enter integration name` }]}
      >
        <Input placeholder={t`Email validation`} />
      </Form.Item>

      {serversAnswered ? (
        <>
          <ServersCard
            isOwner={isOwner}
            rows={serverRows}
            editingKey={editingServer}
            listMessage={serverListMessage}
            notice={notice}
            stop={serverStop}
            rowRefusal={serverRefusal}
            rowError={serverStopError}
            testBase={{ workspaceId: workspace.id, ...(integration ? { integrationId: integration.id } : {}) }}
            secretOf={secretOf}
            stateOf={(row) => {
              const said = serverStatusOf(row)
              return said ? serverState(said) : undefined
            }}
            onToggle={toggleServer}
            onEdit={setEditingServer}
            onClose={() => setEditingServer(null)}
            onPatch={patchServer}
            onChecks={changeServerChecks}
            onSettleChecks={settleServerChecks}
            onAdd={addServer}
            onAskRemove={askRemoveServer}
            onCancelNew={(key) => {
              setServerRows((current) => current.filter((row) => row.key !== key))
              setEditingServer(null)
            }}
            onUndoRemove={(key) => {
              clearServerMarks(key)
              setServerRows((current) =>
                current.map((row) => (row.key === key ? { ...row, removed: false } : row))
              )
            }}
          />
          {removingServer !== null && isOwner ? (
            <RemoveServerQuestion
              name={
                removingServer.name.trim() !== ''
                  ? removingServer.name.trim()
                  : hostOf(removingServer.endpointUrl)
              }
              waiting={serverStatusOf(removingServer)?.waiting_for_second_check ?? 0}
              onCancel={() => setRemoveKey(null)}
              onRemove={() => {
                setRemoveKey(null)
                clearServerMarks(removingServer.key)
                setServerRows((current) =>
                  current.map((row) => (row.key === removingServer.key ? { ...row, removed: true } : row))
                )
              }}
            />
          ) : null}
        </>
      ) : (
        <>
          <Form.Item
            label={t`Endpoint URL`}
            name="endpoint_url"
            rules={[
              { required: true, whitespace: true, message: t`Please enter the endpoint URL` },
              {
                // Whitespace around it is allowed: it is trimmed on the way out, as the server does.
                pattern: /^\s*https?:\/\/\S+\s*$/i,
                message: t`The endpoint URL must start with http:// or https://`
              }
            ]}
          >
            <Input placeholder="https://validator-api.brgdesk.com" />
          </Form.Item>

          <Form.Item
            label={t`Cloudflare Access client id`}
            name="access_client_id"
            rules={[
              {
                validator: (_rule, value?: string) => {
                  if (!filled(value) && filled(form.getFieldValue('access_client_secret'))) {
                    return Promise.reject(new Error(t`Enter the client id that goes with this secret`))
                  }
                  return Promise.resolve()
                }
              }
            ]}
          >
            <Input autoComplete="off" />
          </Form.Item>

          <Form.Item
            label={t`Cloudflare Access client secret`}
            name="access_client_secret"
            extra={
              hasStoredSecret
                ? t`Leave blank to keep the stored secret`
                : t`Leave the client id and the secret blank if the endpoint is not behind Cloudflare Access`
            }
            rules={[
              {
                validator: (_rule, value?: string) => {
                  if (filled(value)) return Promise.resolve()
                  // A changed endpoint address never receives the stored token: the secret has to be
                  // typed again before anything is saved or sent.
                  if (secretRequiredByAddressChange(form.getFieldValue('endpoint_url'), value)) {
                    return Promise.reject(new Error(t`The address changed: enter the access secret again`))
                  }
                  const id = filled(form.getFieldValue('access_client_id'))
                  if (!id) return Promise.resolve()
                  // Blank keeps the stored secret, which belongs to the stored client id only: a
                  // different id with no secret typed would go out with the old token's secret.
                  if (hasStoredSecret && id === storedClientId) return Promise.resolve()
                  return Promise.reject(new Error(t`Enter the secret that goes with this client id`))
                }
              }
            ]}
          >
            <Input.Password
              autoComplete="new-password"
              // Which secret is in place is the owner's to know.
              placeholder={isOwner && secretHint ? `••••••••${secretHint}` : undefined}
            />
          </Form.Item>

          {isOwner && (
            <div className="mb-6">
              <Button onClick={handleTestConnection} loading={testing}>
                {testing
                  ? t`Testing the connection: a probe can take up to 90 seconds`
                  : t`Test connection`}
              </Button>
              <div aria-live="polite">{renderTestOutcome()}</div>
            </div>
          )}
        </>
      )}

      <Form.Item label={t`Enabled`} name="enabled" valuePropName="checked">
        <Switch />
      </Form.Item>

      <ProviderChoices
        isOwner={isOwner}
        stored={storedChoices}
        choices={choices}
        waiting={waiting}
        timezone={resolveWorkspaceTimezone(workspace.settings?.timezone)}
        onChoose={choose}
        onRetry={() => void read()}
        pace={{
          minutes: paceMinutes,
          stored: storedPaceMinutes(storedMicrosoft),
          onChange: setPaceMinutes,
          onBlur: settlePace,
          fallbackPerMinute: fallbackPerMinute(storedMicrosoft)
        }}
        mailServer={{
          value: mailServer,
          onChange: (patch) => setMailServer((current) => ({ ...current, ...patch })),
          onSettle: settleMailServerNumber,
          fallbackChecks: readMailServer(storedMailServer).checksPerMinute,
          laneChecks:
            serversAnswered
              ? laneChecksOf(serverRows)
              : laneShown(mailLaneTyped, readLane(integration?.email_validation_settings?.mail_lane_per_minute)),
          perServer,
          stored: storedMailServer,
          refusal: mailServerRefusal
        }}
      />
      {asking && named.length > 0 ? (
        <ProviderOffQuestion
          providers={named}
          waiting={waiting}
          onCancel={cancelQuestion}
          onSwitchOff={switchOff}
          onPause={pauseInstead}
        />
      ) : null}

      {/* The servers card holds each server's own checks a minute, server 1's among them, so the
          field of today is not shown while it is answered. */}
      {!serversAnswered ? (
        <Form.Item
          label={t`Checks a minute in all`}
          name="mail_lane_per_minute"
          extra={t`All providers together, Gmail included. 4 for each checker server; with more than one, 4 times their number. Microsoft's web page has its own pace. 1 to 16`}
          rules={[
            { required: true, message: t`Please enter a number` },
            {
              // Typed and sent with Enter before the field was left, nothing has kept it inside the bounds yet.
              validator: (_rule, value?: number | null) =>
                value == null || laneInRange(value)
                  ? Promise.resolve()
                  : Promise.reject(new Error(t`Enter a whole number from 1 to 16`))
            }
          ]}
        >
          <InputNumber
            min={MIN_MAIL_LANE_PER_MINUTE}
            max={MAX_MAIL_LANE_PER_MINUTE}
            precision={0}
            style={{ width: 160 }}
            onBlur={settleLane}
          />
        </Form.Item>
      ) : null}

      <ProviderPace
        isOwner={isOwner}
        rows={paceRowsList}
        stored={integration?.email_validation_settings?.groups}
        value={paces}
        onChange={changeGroupPace}
        onSettle={settleGroupPace}
        laneChecks={
          serversAnswered
            ? laneChecksOf(serverRows)
            : laneShown(mailLaneTyped, readLane(integration?.email_validation_settings?.mail_lane_per_minute))
        }
        perServer={perServer}
        refusal={paceRefusal}
        stop={paceStop}
      />

      <Form.Item
        label={t`Daily cap`}
        name="daily_cap"
        extra={t`Probes started per day. 0 means only the pace limits`}
        rules={[{ required: true, message: t`Please enter a number` }]}
      >
        <InputNumber min={0} max={MAX_DAILY_CAP} precision={0} style={{ width: 160 }} />
      </Form.Item>

      <Form.Item
        label={t`Retry delay for unknown results, in minutes`}
        name="unknown_retry_minutes"
        extra={t`An address the probe could not judge is tried once more after this long (30 to 1440)`}
        rules={[{ required: true, message: t`Please enter a number` }]}
      >
        <InputNumber
          min={DEFAULT_UNKNOWN_RETRY_MINUTES}
          max={MAX_UNKNOWN_RETRY_MINUTES}
          precision={0}
          style={{ width: 160 }}
        />
      </Form.Item>

      <Form.Item label={t`Typo suggestions`} name="typo_suggestions" valuePropName="checked">
        <Switch />
      </Form.Item>

      <Form.Item label={t`Disposable-domain check`} name="disposable_check" valuePropName="checked">
        <Switch />
      </Form.Item>

      <Alert
        title={t`What this does`}
        description={t`Verified uploads and Check a list ask a mailbox probe about an address before the contact is inserted. With the integration switched off, verified uploads wait and nothing is inserted unchecked.`}
        type="info"
        showIcon
        className="mt-4"
      />
    </Form>
  )
}
