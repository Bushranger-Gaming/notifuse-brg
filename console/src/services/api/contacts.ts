import { api } from './client'
import type { EmailValidationStageResult, ExistingContactsMode } from './emailValidation'

export interface ListContactsRequest {
  workspace_id: string
  // Optional filters
  email?: string
  external_id?: string
  first_name?: string
  last_name?: string
  full_name?: string
  phone?: string
  country?: string
  language?: string
  with_contact_lists?: boolean
  list_id?: string
  contact_list_status?: string
  segments?: string[]
  // granted, denied, or unknown (no consent recorded)
  tracking_opens_consent?: TrackingConsentFilter
  tracking_clicks_consent?: TrackingConsentFilter
  // Pagination
  limit?: number
  cursor?: string
  // Set on the first page of an export: the server records contacts.export
  // once, for the audit log, and answers exactly as it would without it.
  export?: boolean
}

export type EmailCheckStatus = 'valid' | 'risky' | 'invalid' | 'unchecked'

// A row an import left out because of its address. row is the 1-based position of the row in
// the request's contacts array.
export interface RejectedContact {
  row: number
  email: string
  reason_code: string
  reason: string
  suggestion: string
}

export type TrackingConsent = 'granted' | 'denied'
export type TrackingConsentFilter = TrackingConsent | 'unknown'

export interface Contact {
  email: string
  external_id?: string
  timezone?: string
  language?: string
  first_name?: string
  last_name?: string
  full_name?: string
  phone?: string
  address_line_1?: string
  address_line_2?: string
  country?: string
  postcode?: string
  state?: string
  job_title?: string

  custom_string_1?: string
  custom_string_2?: string
  custom_string_3?: string
  custom_string_4?: string
  custom_string_5?: string
  custom_string_6?: string
  custom_string_7?: string
  custom_string_8?: string
  custom_string_9?: string
  custom_string_10?: string
  custom_string_11?: string
  custom_string_12?: string
  custom_string_13?: string
  custom_string_14?: string
  custom_string_15?: string

  custom_number_1?: number
  custom_number_2?: number
  custom_number_3?: number
  custom_number_4?: number
  custom_number_5?: number
  custom_number_6?: number
  custom_number_7?: number
  custom_number_8?: number
  custom_number_9?: number
  custom_number_10?: number
  custom_number_11?: number
  custom_number_12?: number
  custom_number_13?: number
  custom_number_14?: number
  custom_number_15?: number

  custom_datetime_1?: string
  custom_datetime_2?: string
  custom_datetime_3?: string
  custom_datetime_4?: string
  custom_datetime_5?: string
  custom_datetime_6?: string
  custom_datetime_7?: string
  custom_datetime_8?: string
  custom_datetime_9?: string
  custom_datetime_10?: string
  custom_datetime_11?: string
  custom_datetime_12?: string
  custom_datetime_13?: string
  custom_datetime_14?: string
  custom_datetime_15?: string

  custom_json_1?: unknown
  custom_json_2?: unknown
  custom_json_3?: unknown
  custom_json_4?: unknown
  custom_json_5?: unknown

  // Consent to open and click tracking. Absent (or null when written) means
  // unknown: the workspace's setting for unknown consent applies.
  tracking_opens_consent?: TrackingConsent | null
  tracking_clicks_consent?: TrackingConsent | null
  tracking_consent_updated_at?: string
  tracking_consent_source?: string

  // The result of the last check of this email address. Set by the server (the import check and
  // the background validator); never sent by a client. Contacts from before the check are
  // 'unchecked'.
  email_check_status?: EmailCheckStatus
  email_check_reason?: string
  email_check_source?: string
  email_check_at?: string

  created_at: string
  updated_at: string

  contact_lists: {
    email: string
    list_id: string
    status: string
    created_at: string
    updated_at: string
  }[]

  contact_segments?: {
    segment_id: string
    version?: number
    matched_at?: string
    computed_at?: string
  }[]
}

export interface ListContactsResponse {
  contacts: Contact[]
  next_cursor?: string
}

export enum UpsertContactOperationAction {
  Create = 'create',
  Update = 'update',
  Error = 'error',
  Rejected = 'rejected'
}

export interface UpsertContactOperation {
  action: UpsertContactOperationAction
  email?: string
  error?: string
  rejected?: RejectedContact[]
}

export interface BatchImportContactsResponse {
  operations: UpsertContactOperation[]
  // Rows left out because of their address, in request order. Absent from a server that
  // predates the address check.
  rejected?: RejectedContact[]
  // The answer of a verified (cold) import: the job the rows were staged in and the
  // new / already-in-a-job split. Operations and rejected are empty then.
  verified?: EmailValidationStageResult
  error?: string
}

export interface LiftEmailSuppressionResponse {
  success: boolean
  lift: {
    id: string
    email: string
    prior_cause: string
    prior_source: string
    reason: string
    lifted_by: string
    lifted_at: string
    /** The lists the block had closed and the lift opened again; a server from before does not say. */
    restored_lists?: Array<{ list_id: string; status: string }>
    /** Lists still bounced: nothing says what the person was on them before. */
    bounced_lists?: string[]
  }
}

export interface DeleteContactResponse {
  success: boolean
}

export interface GetTotalContactsResponse {
  total_contacts: number
}

export const contactsApi = {
  list: async (params: ListContactsRequest): Promise<ListContactsResponse> => {
    const searchParams = new URLSearchParams()

    // Add required param
    searchParams.append('workspace_id', params.workspace_id)

    // Add optional params if they exist
    if (params.email) searchParams.append('email', params.email)
    if (params.external_id) searchParams.append('external_id', params.external_id)
    if (params.first_name) searchParams.append('first_name', params.first_name)
    if (params.last_name) searchParams.append('last_name', params.last_name)
    if (params.full_name) searchParams.append('full_name', params.full_name)
    if (params.phone) searchParams.append('phone', params.phone)
    if (params.country) searchParams.append('country', params.country)
    if (params.language) searchParams.append('language', params.language)
    if (params.list_id) searchParams.append('list_id', params.list_id)
    if (params.contact_list_status)
      searchParams.append('contact_list_status', params.contact_list_status)
    if (params.segments && params.segments.length > 0) {
      params.segments.forEach((segment) => searchParams.append('segments[]', segment))
    }
    if (params.tracking_opens_consent)
      searchParams.append('tracking_opens_consent', params.tracking_opens_consent)
    if (params.tracking_clicks_consent)
      searchParams.append('tracking_clicks_consent', params.tracking_clicks_consent)
    if (params.limit) searchParams.append('limit', params.limit.toString())
    if (params.cursor) searchParams.append('cursor', params.cursor)
    if (params.with_contact_lists)
      searchParams.append('with_contact_lists', params.with_contact_lists.toString())
    if (params.export) searchParams.append('export', 'true')
    return api.get<ListContactsResponse>(`/api/contacts.list?${searchParams.toString()}`)
  },

  upsert: async (params: {
    workspace_id: string
    contact: Partial<Contact>
    // 'mark_only' for an edit of a contact that already exists: the address is checked and
    // marked, never refused, so a typo in a stored address cannot lock out an unrelated edit.
    email_check?: 'mark_only'
  }): Promise<UpsertContactOperation> => {
    return api.post('/api/contacts.upsert', {
      workspace_id: params.workspace_id,
      contact: params.contact,
      ...(params.email_check ? { email_check: params.email_check } : {})
    })
  },

  batchImport: async (params: {
    workspace_id: string
    contacts: Partial<Contact>[]
    subscribe_to_lists?: string[]
  }): Promise<BatchImportContactsResponse> => {
    return api.post('/api/contacts.import', {
      workspace_id: params.workspace_id,
      contacts: params.contacts,
      subscribe_to_lists: params.subscribe_to_lists
    })
  },

  // The cold import: the rows are staged in a job, checked in the background and inserted as they
  // pass. With dry_run nothing is staged and the answer is the split.
  stageVerifiedImport: async (params: {
    workspace_id: string
    contacts: Partial<Contact>[]
    subscribe_to_lists?: string[]
    name?: string
    dry_run?: boolean
    import_all_anyway?: boolean
    /** What to do with people already in the CRM; a server that does not know the field ignores it. */
    existing_contacts?: ExistingContactsMode
  }): Promise<EmailValidationStageResult> => {
    const answer = await api.post<BatchImportContactsResponse>('/api/contacts.import', {
      workspace_id: params.workspace_id,
      contacts: params.contacts,
      subscribe_to_lists: params.subscribe_to_lists,
      email_check: 'verified',
      verified_name: params.name,
      dry_run: params.dry_run || undefined,
      import_all_anyway: params.import_all_anyway || undefined,
      existing_contacts: params.existing_contacts
    })
    if (!answer.verified) {
      throw new Error('The server did not answer with a verified import')
    }
    return answer.verified
  },

  delete: async (params: {
    workspace_id: string
    email: string
  }): Promise<DeleteContactResponse> => {
    return api.post('/api/contacts.delete', {
      workspace_id: params.workspace_id,
      email: params.email
    })
  },

  getTotalContacts: async (params: { workspace_id: string }): Promise<GetTotalContactsResponse> => {
    const searchParams = new URLSearchParams()
    searchParams.append('workspace_id', params.workspace_id)
    return api.get<GetTotalContactsResponse>(`/api/contacts.count?${searchParams.toString()}`)
  }
}

export const emailSuppressionsApi = {
  // Lifts the address's suppression (a hard bounce or a complaint). The reason is audited.
  lift: async (params: {
    workspace_id: string
    email: string
    reason: string
    /** The source of a block set by hand, as the server named it in its refusal; absent for any other block. */
    source?: string
  }): Promise<LiftEmailSuppressionResponse> => {
    return api.post('/api/emailSuppressions.lift', params)
  }
}
