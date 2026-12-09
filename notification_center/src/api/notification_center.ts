import { api } from './client'

export interface NotificationCenterParams {
  wid: string
  email: string
  // One of the two credentials an email link carries: the general email_hmac, or
  // the list-scoped unsubscribe token (ut) new unsubscribe links use instead
  email_hmac?: string
  ut?: string
  lid?: string
  lname?: string
  mid?: string
  action?: string
}

export interface PreferencesRequest {
  workspace_id: string
  email: string
  // The credential the link carries: email_hmac, or the list-scoped unsubscribe
  // token (ut) — never both
  email_hmac?: string
  ut?: string
  // The link's own action and list, when the page was opened from an email link:
  // passed on so the server can scope its answer to that one list (or to none)
  action?: string
  lid?: string
}

export interface Contact {
  id: string
  email: string
  first_name?: string
  last_name?: string
  external_id?: string
  language?: string | null
  timezone?: string | null
  [key: string]: unknown
}

export interface List {
  id: string
  name: string
  description?: string
}

export interface ContactList {
  email: string
  list_id: string
  list_name: string
  status: string
  created_at: string
  updated_at: string
  deleted_at?: string
}

export interface TransactionalNotification {
  id: string
  name: string
  description?: string
}

// What the workspace tracks (opens_enabled, clicks_enabled) and what is tracked
// for this contact, once the workspace setting and their consent are combined
export interface ContactTrackingState {
  opens_enabled: boolean
  clicks_enabled: boolean
  opens_tracked: boolean
  clicks_tracked: boolean
}

export interface ContactPreferencesResponse {
  contact: Contact
  public_lists?: List[] | null
  contact_lists?: ContactList[] | null
  logo_url?: string
  website_url?: string
  // The one list an unsubscribe link names, when the request carried the link's
  // action and lid: set for a private list too, and for one with no row
  unsubscribe_list?: List | null
  tracking?: ContactTrackingState
}

/**
 * Validates notification center parameters
 * Matches the Validate method in NotificationCenterRequest
 */
export function validateParams(params: Partial<NotificationCenterParams>): string | null {
  if (!params.email) {
    return 'email is required'
  }
  if (!params.email_hmac && !params.ut) {
    return 'email_hmac is required'
  }
  if (!params.wid) {
    return 'wid is required'
  }
  return null
}

export async function getContactPreferences(
  params: PreferencesRequest
): Promise<ContactPreferencesResponse> {
  const queryParams = new URLSearchParams({
    workspace_id: params.workspace_id,
    email: params.email
  })
  // The credential the link carries: the list-scoped token when there is one, the
  // email HMAC otherwise. The server refuses a request that carries neither.
  if (params.ut) {
    queryParams.set('ut', params.ut)
  } else {
    queryParams.set('email_hmac', params.email_hmac ?? '')
  }
  if (params.action) {
    queryParams.set('action', params.action)
  }
  if (params.lid) {
    queryParams.set('lid', params.lid)
  }

  return api.get<ContactPreferencesResponse>(`/preferences?${queryParams.toString()}`)
}

export function parseNotificationCenterParams(): NotificationCenterParams | null {
  const searchParams = new URLSearchParams(window.location.search)

  const params: Partial<NotificationCenterParams> = {
    wid: searchParams.get('wid') || undefined,
    email: searchParams.get('email') || undefined,
    email_hmac: searchParams.get('email_hmac') || undefined,
    ut: searchParams.get('ut') || undefined,
    lid: searchParams.get('lid') || undefined,
    lname: searchParams.get('lname') || undefined,
    mid: searchParams.get('mid') || undefined,
    action: searchParams.get('action') || undefined
  }

  // Check if all required params are present
  if (!params.email) {
    return null
  }
  if (!params.email_hmac && !params.ut) {
    return null
  }
  if (!params.wid) {
    return null
  }

  return params as NotificationCenterParams
}

export interface SubscribeToListsRequest {
  workspace_id: string
  contact: Contact
  list_ids: string[]
}

export interface SubscribeResponse {
  success: boolean
}

export async function subscribeToLists(
  request: SubscribeToListsRequest
): Promise<SubscribeResponse> {
  return api.post<SubscribeResponse>('/subscribe', request)
}

export interface UpdateContactPreferencesRequest {
  workspace_id: string
  email: string
  email_hmac: string
  language?: string
  timezone?: string
  tracking_opens_consent?: TrackingConsent
  tracking_clicks_consent?: TrackingConsent
  // notification_center (the default) or email_link (the opt-out link of an email)
  consent_source?: 'notification_center' | 'email_link'
}

export type TrackingConsent = 'granted' | 'denied'

export async function updateContactPreferences(
  request: UpdateContactPreferencesRequest
): Promise<{ success: boolean }> {
  return api.post<{ success: boolean }>('/preferences', request)
}

export interface UnsubscribeFromListsRequest {
  wid: string
  email: string
  // The credential the link carries: the list-scoped unsubscribe token (ut), or
  // the email HMAC for older links — never both
  email_hmac?: string
  ut?: string
  lids: string[]
  // Ends every one of the contact's subscriptions (a link that names no list);
  // the server looks the lists up, so the request carries none. Email-hmac links
  // only: a token names one list and may never end them all
  all?: boolean
  mid?: string
}

export interface UnsubscribeResponse {
  success: boolean
}

export async function unsubscribeOneClick(
  request: UnsubscribeFromListsRequest
): Promise<UnsubscribeResponse> {
  return api.post<UnsubscribeResponse>('/unsubscribe', request)
}
