import { api } from './client'

/** The probe's verdict for an address. */
export type EmailValidationStatus = 'safe' | 'risky' | 'invalid' | 'unknown'

/** Why a connection test did not reach a verdict, for the console to word. */
export type EmailValidationErrorCode =
  | 'access_rejected'
  | 'unreachable'
  | 'bad_endpoint'
  | 'http_status'
  | 'bad_answer'
  | 'busy'
  | 'not_configured'

/**
 * Body of POST /api/emailValidation.testConnection. Every field left out falls back to the
 * stored integration named by integration_id, so a form that has not been saved can be tested
 * and a stored secret never has to leave the server to be tested.
 */
export interface TestEmailValidationRequest {
  workspace_id: string
  integration_id?: string
  endpoint_url?: string
  access_client_id?: string
  access_client_secret?: string
}

/**
 * What Test connection found. A refused token, an unreachable endpoint and a verdict are all
 * a 200: the outcome is in the body, so a failed test is `reachable: false`, not a rejection.
 */
export interface TestEmailValidationResult {
  /** True when the probe answered a check with a verdict. */
  reachable: boolean
  /** The verdict for the test address; absent when the probe was not reached. */
  status?: EmailValidationStatus
  sub_reasons?: string[]
  /** The probe's own version. */
  reacher_version?: string
  /** Set when the probe was not reached. */
  error_code?: EmailValidationErrorCode
  /** The failure in plain words, e.g. "Access token rejected". */
  error?: string
  /** The status of an answer that was not a verdict. */
  http_status?: number
  duration_ms: number
  /** The fixed address that was checked: the operator's QA inbox, chosen by the server. */
  test_address: string
}

/** One probe of the server's fixed test address through the given (or stored) endpoint and token. */
export const testEmailValidationConnection = (
  req: TestEmailValidationRequest
): Promise<TestEmailValidationResult> =>
  api.post<TestEmailValidationResult>('/api/emailValidation.testConnection', req)

/**
 * What a connection test found, read the one way every reader of the answer reads it: the
 * probe was reached, or the token it rejected, or the endpoint that could not be reached, or
 * a refusal in the server's own words. Both places that show a test (the form's Test
 * connection and the integrations table's Last test) start here.
 */
export type ValidationTestVerdict =
  | { kind: 'ok' }
  | { kind: 'access_rejected' }
  | { kind: 'unreachable' }
  | { kind: 'refused'; message: string }

export const validationTestVerdict = (result: TestEmailValidationResult): ValidationTestVerdict => {
  if (result.reachable) return { kind: 'ok' }
  if (result.error_code === 'access_rejected') return { kind: 'access_rejected' }
  if (result.error_code === 'unreachable') return { kind: 'unreachable' }
  return { kind: 'refused', message: result.error || '' }
}
