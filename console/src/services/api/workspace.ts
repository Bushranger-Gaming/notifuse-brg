import { api } from './client'
import type { EmailBlock } from '../../components/email_builder/types'
import type { UserPermissions, StoredPermissions } from './permissions'

// Template Block type
export interface TemplateBlock {
  id: string
  name: string
  block: EmailBlock
  created: string
  updated: string
}

// SEO Settings type (matches blog.go's SEOSettings)
export interface SEOSettings {
  meta_title?: string
  meta_description?: string
  og_title?: string
  og_description?: string
  og_image?: string
  canonical_url?: string
  keywords?: string[]
  meta_robots?: string
}

// Blog Settings type (styling + SEO for blog)
export interface BlogSettings {
  title?: string
  logo_url?: string
  icon_url?: string
  styling?: Record<string, unknown> // EditorStyleConfig - stored as JSON
  seo?: SEOSettings
  home_page_size?: number
  category_page_size?: number
  feed_summary_only?: boolean
  feed_max_items?: number
}

export interface WorkspaceSettings {
  website_url?: string
  logo_url?: string | null
  cover_url?: string | null
  timezone: string
  file_manager?: FileManagerSettings
  transactional_email_provider_id?: string
  marketing_email_provider_id?: string
  email_tracking_enabled: boolean
  email_tracking?: EmailTrackingSettings
  template_blocks?: TemplateBlock[]
  custom_endpoint_url?: string
  custom_field_labels?: Record<string, string>
  blog_enabled?: boolean
  blog_settings?: BlogSettings
  web_analytics?: import('./web_analytics').WebAnalyticsSettings
  audit_logs?: import('./audit_log').AuditLogSettings
  /** Absent until the owners save them; read the rules in force through getSendingRules. */
  sending_rules?: SendingRules
  /** What the console lists for this workspace. Absent means the defaults: see lib/consoleSections. */
  console?: ConsoleSettings | null
  default_language: string
  languages: string[]
}

/**
 * What the admin console shows for one workspace; none of it changes what the server does. The
 * optional sections are off until an owner turns them on, and an empty help link hides the Help
 * menu. Mirrors domain.ConsoleSettings.
 */
export interface ConsoleSettings {
  show_blog: boolean
  show_web_analytics: boolean
  show_smtp_bridge: boolean
  help_url?: string
}

export type UnknownTrackingConsent = 'track' | 'no_track'

/**
 * The workspace half of the tracking decision: what the workspace tracks, and
 * what it does for a contact with no recorded consent. A workspace saved before
 * these settings existed has none; email_tracking_enabled then stands for both.
 */
export interface EmailTrackingSettings {
  opens_enabled: boolean
  clicks_enabled: boolean
  unknown_consent: UnknownTrackingConsent
}

export interface FileManagerSettings {
  provider?: string
  endpoint: string
  access_key: string
  bucket: string
  region?: string
  secret_key?: string
  encrypted_secret_key?: string
  cdn_endpoint?: string
  force_path_style?: boolean
}

export type EmailProviderKind = 'smtp' | 'ses' | 'sparkpost' | 'postmark' | 'mailgun' | 'mailjet' | 'sendgrid'

export interface Sender {
  id: string
  email: string
  name: string
  is_default: boolean
  /** Free text, at most 200 characters: what mail from this sender leaves through ("Leaves through"). Absent when empty. */
  route?: string
  /** Free text, at most 200 characters: what this sender is for ("Used for"). Absent when empty. */
  purpose?: string
  /**
   * Where a reply to a flow's or a broadcast's email from this sender goes, instead of the template's address. A save that leaves
   * it out keeps the stored one on the server, and "" clears it.
   */
  reply_to?: string
}

/** The receiving providers a destination is grouped into; `other` is every address not listed. */
export type DestinationGroup = 'gmail' | 'microsoft' | 'yahoo' | 'apple' | 'other'

/** The window sizes the server accepts, in seconds: 1, 5, 15 and 60 minutes. */
export type ThrottleWindowSeconds = 60 | 300 | 900 | 3600

/**
 * Sending limit applied on top of rate_limit_per_minute: max_per_window is the integration's
 * total per window, and per_destination caps each group inside that total. Absent means off:
 * only the per-minute rate applies.
 */
export interface ThrottleSettings {
  enabled: boolean
  /** Limit each destination group on its own, inside the total of max_per_window. */
  per_destination: boolean
  /** The integration's total per window; with per_destination on, also the cap each group sits inside. */
  max_per_window: number
  window_seconds: ThrottleWindowSeconds
  /** Space sends within the window with random gaps instead of sending the quota at once. */
  spread_randomly: boolean
  /**
   * A limit per window of its own for some destination groups, in place of max_per_window as
   * their share. A group left out uses max_per_window. Only read while per_destination is on;
   * kept when it is off.
   */
  group_limits?: Partial<Record<DestinationGroup, number>>
}

/**
 * A temporary slowdown of one destination group. Server-owned: set through
 * integrations.setDestinationSlowdown, cleared through integrations.clearDestinationSlowdown, and
 * kept by the integration update path, so a form save never sends or changes it.
 */
export interface DestinationSlowdown {
  group: DestinationGroup
  /** Share of the normal limit that still applies, 0.05 to 1.0. */
  factor: number
  /** RFC3339 time the slowdown ends. */
  until: string
  reason: string
}

export interface EmailProvider {
  kind: EmailProviderKind
  ses?: AmazonSES
  smtp?: SMTPSettings
  sparkpost?: SparkPostSettings
  postmark?: PostmarkSettings
  mailgun?: MailgunSettings
  mailjet?: MailjetSettings
  sendgrid?: SendGridSettings
  senders: Sender[]
  rate_limit_per_minute: number
  /**
   * Which mail service delivers the integration's mail: "unione", "maileroo" or "postal" (the sending rule
   * bounce_stop_skip_platforms can leave Postal's mail out of the 5% stop). The SMTP form edits it. A save that leaves it
   * out keeps the stored one on the server, and "" clears it.
   */
  platform?: string
  /**
   * Whether the mail service's own tracking of links and opens is switched off: "off", or "" for as set in its
   * account. Only meaningful while the platform is "unione" or "maileroo": the server answers 400 for "off" with any
   * other. The SMTP form edits it. A save that leaves it out keeps the stored one, and "" clears it.
   */
  provider_tracking?: string
  throttle?: ThrottleSettings
  destination_slowdowns?: DestinationSlowdown[]
}

export interface AmazonSES {
  region: string
  access_key: string
  secret_key?: string
  encrypted_secret_key?: string

  /**
   * Managed tenant isolation: Notifuse provisions a tenant for this integration with its own
   * reputation profile and suppression list. Mutually exclusive with tenant_name.
   */
  tenant_isolation_enabled?: boolean

  /** Advanced: use a configuration set you manage instead of the one Notifuse creates. */
  configuration_set_name?: string
  /** Advanced: use a tenant you manage yourself. */
  tenant_name?: string

  /** Server-owned, read-only: written by webhook registration. */
  managed_configuration_set?: string
  /** Server-owned, read-only: written when isolation is provisioned. */
  managed_tenant_name?: string
}

export type SMTPAuthType = 'basic' | 'oauth2'
export type SMTPOAuth2Provider = 'microsoft' | 'google'

export interface SMTPSettings {
  host: string
  port: number
  username: string
  password?: string
  encrypted_password?: string
  encrypted_username?: string
  use_tls: boolean
  ehlo_hostname?: string

  // Authentication type: 'basic' (default) or 'oauth2'
  auth_type?: SMTPAuthType

  // OAuth2 fields
  oauth2_provider?: SMTPOAuth2Provider // 'microsoft' or 'google'
  oauth2_tenant_id?: string // Microsoft only
  oauth2_client_id?: string
  oauth2_client_secret?: string
  encrypted_oauth2_client_secret?: string
  oauth2_refresh_token?: string // Google only
  encrypted_oauth2_refresh_token?: string // Google only
}

export interface SparkPostSettings {
  api_key?: string
  encrypted_api_key?: string
  sandbox_mode: boolean
  endpoint: string
}

export interface PostmarkSettings {
  server_token?: string
  encrypted_server_token?: string
  message_stream?: string
}

export interface MailgunSettings {
  api_key?: string
  encrypted_api_key?: string
  domain: string
  region?: 'US' | 'EU'
}

export interface MailjetSettings {
  api_key?: string
  encrypted_api_key?: string
  secret_key?: string
  encrypted_secret_key?: string
  sandbox_mode: boolean
}

export interface SendGridSettings {
  api_key?: string
  encrypted_api_key?: string
  /** Domain of a SendGrid-compatible API, e.g. sg.example.com; empty means api.sendgrid.com. */
  api_domain?: string
}

export type IntegrationType =
  | 'email'
  | 'sms'
  | 'whatsapp'
  | 'supabase'
  | 'llm'
  | 'firecrawl'
  | 'zapier'
  | 'email_validation'

// LLM Provider types
export type LLMProviderKind = 'anthropic' | 'openai' | 'gemini'

export interface AnthropicSettings {
  api_key?: string
  encrypted_api_key?: string
  model: string
}

export interface OpenAISettings {
  api_key?: string
  encrypted_api_key?: string
  model: string
  base_url?: string
  reasoning_effort?: string // '', none, minimal, low, medium, high, xhigh
}

export interface GeminiSettings {
  api_key?: string
  encrypted_api_key?: string
  model: string
}

export interface LLMProvider {
  kind: LLMProviderKind
  anthropic?: AnthropicSettings
  openai?: OpenAISettings
  gemini?: GeminiSettings
}

// Firecrawl settings for web scraping and search
export interface FirecrawlSettings {
  api_key?: string
  encrypted_api_key?: string
  base_url?: string
}

/**
 * Settings of one provider group of the email validation integration, under
 * `groups.<gmail|apple|microsoft|yahoo|other>`. A group or a field left out keeps what is stored.
 */
export interface EmailValidationGroupSettings {
  /**
   * How the group is asked: off, smtp or browser. Only microsoft may be off or browser (it ships
   * off); yahoo only has off - a save that names smtp or browser for it is refused.
   */
  method?: 'off' | 'smtp' | 'browser'
  /** The most checks of this group started in a minute; 0 or absent means the default (2). */
  pace_per_minute?: number
  /** For a group asked less than once a minute: at least this many seconds between two checks (60 to 3600); 0 uses pace_per_minute. */
  seconds_between_checks?: number
  /**
   * True stops the group's checks without deciding its people: they wait, asked nothing, whatever
   * the method says, and unpausing goes on where it stopped. Paused wins over off: with the method
   * off AND the group paused nobody is added as not checked either. Absent means false; a save
   * that leaves it out keeps the stored value, and false sent is kept as sent.
   */
  paused?: boolean
  /** Whether a safe answer proves the mailbox exists (true for gmail, apple, microsoft). */
  safe_proves_mailbox?: boolean
  /** What a real unknown of the group leads to after its one retry. */
  unknown_policy?: 'reject_after_retry' | 'not_checked'
  /**
   * What the probe's headless trouble leads to after its one retry, once the checker is proven
   * good: no_answer (the default) or not_checked.
   */
  unknown_page_policy?: 'no_answer' | 'not_checked'
}

/**
 * What a person whom Microsoft's mail server refused twice, while nothing confirmed that the server still answers us
 * honestly, becomes: `leave_out` (the default) rejects them as `in_doubt`; `add_unchecked` adds them without a check,
 * like any other person added unchecked.
 */
export type EmailValidationUnconfirmed = 'leave_out' | 'add_unchecked'

/**
 * Which Microsoft consumer domains are asked by Microsoft's own mail server instead of the browser, and the numbers of
 * that way (lane `ms_mail`; the browser lane keeps its own). Every number is optional: a save that sends 0, or leaves it out,
 * keeps the stored number, and a number never stored is its default. A value out of range is refused by a save with the field's
 * name, and one stored anyway reads as its default. The switches and the text are the same: a save that leaves one out, or
 * sends `null`, keeps the stored value; `false` and empty are values that are saved as sent.
 */
export interface EmailValidationMicrosoftMailServer {
  /** hotmail.com is asked by its mail server. A save that leaves it out, or sends `null`, keeps the stored switch; `false` switches it off. */
  hotmail?: boolean
  /** Every other Microsoft consumer domain too; needs `special_answer_exists`. A save that leaves it out, or sends `null`, keeps the stored switch; `false` switches it off. */
  others?: boolean
  /**
   * Microsoft's special answer ("belong to multiple regions") means the mailbox exists. A save that leaves it out, or
   * sends `null`, keeps the stored switch; `false` switches it off.
   */
  special_answer_exists?: boolean
  /** The words that make an answer the special one, 10 to 200 characters; empty is the default. A save that leaves it out, or sends `null`, keeps the stored text; empty is the standard text. */
  special_answer_text?: string
  /** Checks of this way started in a minute, 1 to 16. A save that sends 0, or leaves it out, keeps the stored number, and it is 2 where none is stored. */
  checks_per_minute?: number
  /** The first rest of a stopped lane in hours, 1 to 48. A save that sends 0, or leaves it out, keeps the stored number, and it is 12 where none is stored. The rests double up to `longest_rest_hours`. */
  first_rest_hours?: number
  /** The longest rest in hours, `first_rest_hours` to 168. A save that sends 0, or leaves it out, keeps the stored number, and it is 48 where none is stored. */
  longest_rest_hours?: number
  /** How long a person whose first check got no answer waits for the second, in hours, 1 to 48. A save that sends 0, or leaves it out, keeps the stored number, and it is 12 where none is stored. */
  second_try_hours?: number
  /**
   * How long after a confirmed first refusal a person is asked once more, in hours, 12 to 48. Never less than 12: 12 hours is our own
   * guess of how long Microsoft refuses a sender, and a second question asked sooner could fall inside the same spell of refusals
   * as the first. A save that names a number below 12 is refused with the field's name and the range; a number stored below 12 reads
   * as 12. A save that sends 0, or leaves it out, keeps the stored number, and it is 12 where none is stored. A change acts on the
   * next confirmation.
   */
  ask_again_hours?: number
  /** This many "invalid" answers in a row, with no good answer between them, rest the lane: 3 to 20. A save that sends 0, or leaves it out, keeps the stored number, and it is 6 where none is stored. */
  refusals_in_a_row?: number
  /** A good made-up control is asked again after this many checks of the lane: 10 to 200. A save that sends 0, or leaves it out, keeps the stored number, and it is 50 where none is stored. */
  control_every?: number
  /** What becomes of a person refused twice and never confirmed; absent or anything else reads as `leave_out`. */
  unconfirmed?: EmailValidationUnconfirmed
  /** Server-owned: when `special_answer_exists` was last switched on. A request's value is ignored. */
  special_answer_on_since?: string
}

/**
 * One checker server of the email validation integration: what the API answers in
 * `servers` (every server, the first one included) and what a save names in an entry of it.
 * A field an entry leaves out keeps its stored value; an entry without an id adds a server.
 */
export interface EmailValidationServer {
  /** The server there always was is 1; a save adds one without an id and the server gives it the next one. */
  id?: number
  /** At most 80 characters; missing shows as the host of the address. */
  name?: string
  endpoint_url?: string
  access_client_id?: string
  /** Only what was typed: never answered, and blank keeps the stored secret. */
  access_client_secret?: string
  /** This server's IPv4 address, asked about on the block lists; required for every server but the first. */
  probe_ip?: string
  /** This server's own switch; missing means on. */
  enabled?: boolean | null
  /** 1 to 16, and 1 to 4 while the list holds more than one; a new entry left out takes server 1's number. */
  checks_per_minute?: number
}

/**
 * Email validation (Reacher) settings: the mailbox probe that verified uploads and "Check a
 * list" ask before a contact is inserted. One per workspace.
 *
 * The secret is write-only: the server never returns `access_client_secret` or its encrypted
 * form, only the last characters in Integration.credential_hints. A blank secret on update keeps
 * the stored one; clearing the client id as well removes the secret.
 */
export interface EmailValidationSettings {
  /** The only provider is "reacher", which is also what an empty value means. */
  provider?: 'reacher'
  /**
   * The probe's base URL, e.g. https://validator-api.brgdesk.com. Server 1's address: a save that
   * names server 1 in `servers` leaves it out here (the entry carries the change), so the field is
   * optional; a save that names no server at all still sends it.
   */
  endpoint_url?: string
  /** Cloudflare Access service token id (not a secret). */
  access_client_id?: string
  /** Cloudflare Access service token secret. Send it only when it was typed. */
  access_client_secret?: string
  encrypted_access_client_secret?: string
  /**
   * Off, verified uploads wait and nothing is inserted unchecked. A save that leaves it out, or sends `null`, keeps
   * the stored switch on an update; on a create, or where nothing is stored, left out is off. The answers always name it.
   */
  enabled?: boolean
  /**
   * The older pace of the whole box: it means nothing any more. It limits no start and sizes no day: `mail_lane_per_minute` does
   * both (the groups' own paces limit their starts besides). Still loaded, validated (1 to 60) and saved as sent.
   */
  pace_per_minute: number
  /**
   * How many checks may start in a minute on the port-25 slot, every provider and the control inbox together: 1 to 16 (4 for each checker server, so 4 times the number of servers).
   * A save that sends 0, or leaves it out, keeps the stored number, and it is 4 where none is stored. Never more than 16.
   * A save with a number out of range is refused.
   */
  mail_lane_per_minute?: number
  /** Probes started per UTC day; 0 means only the pace limits. */
  daily_cap?: number
  /** Minutes an address the probe could not judge waits before its one retry; 30 to 1440. */
  unknown_retry_minutes: number
  /** Domain typo check of the rules stage; absent means on. */
  typo_suggestions?: boolean
  /** Disposable-domain check of the rules stage; absent means on. */
  disposable_check?: boolean
  /**
   * Not on the integration screen: the server keeps what a save does not name (the groups, the limits of the
   * Microsoft stop, the control address, the probe's IP and the two checks of the rules stage), so the form sends only
   * the fields it shows.
   * Window A of the Microsoft stop: the most checks without an answer among the last 30 of every Microsoft domain except outlook.com.
   */
  web_stop_max?: number
  /** Window B of the Microsoft stop: the same for outlook.com alone. */
  web_stop_outlook_max?: number
  /** By provider group. */
  groups?: Record<string, EmailValidationGroupSettings>
  /** Microsoft by its own mail server and the numbers of that way; missing means everything as before. */
  microsoft_mail_server?: EmailValidationMicrosoftMailServer
  /**
   * Every checker server, the first one included, as the API answers it: never a secret, and whether
   * one is set is in Integration.credential_hints (`email_validation.servers.<id>.access_client_secret`,
   * server 1 under today's key). A save sends only the changed entries and their changed fields; an
   * older server answers none of this and the form keeps today's fields. Never stored.
   */
  servers?: EmailValidationServer[]
  /** A save only: the ids of the servers to take out. Server 1 cannot be removed. Never stored. */
  remove_servers?: number[]
}

/**
 * Everything a Zapier connection records: the address of the API key minted for it when the
 * card was added.
 *
 * Display only — nothing on either side reads it to make a decision — and immutable, so a card
 * renamed later keeps the address its key was minted under, and the two can read differently.
 * Not a credential: the token exists once, in the response to workspaces.connectZapier.
 */
export interface ZapierSettings {
  api_key_email: string
}

export interface SupabaseAuthEmailHookSettings {
  signature_key?: string
  encrypted_signature_key?: string
}

export interface SupabaseUserCreatedHookSettings {
  signature_key?: string
  encrypted_signature_key?: string
  add_user_to_lists?: string[] // Array of list IDs
  custom_json_field?: string
  reject_disposable_email?: boolean // Reject user creation if email is disposable
}

export interface SupabaseIntegrationSettings {
  auth_email_hook: SupabaseAuthEmailHookSettings
  before_user_created_hook: SupabaseUserCreatedHookSettings
}

export interface Integration {
  id: string
  name: string
  type: IntegrationType
  email_provider?: EmailProvider
  supabase_settings?: SupabaseIntegrationSettings
  llm_provider?: LLMProvider
  firecrawl_settings?: FirecrawlSettings
  email_validation_settings?: EmailValidationSettings
  zapier_settings?: ZapierSettings
  /**
   * Last few characters of each configured credential, keyed like
   * "smtp.password" or "mailjet.secret_key". Read-only: the server computes it
   * on every read and never stores it. The credentials themselves are not returned.
   */
  credential_hints?: Record<string, string>
  /**
   * The on/off switch, email integrations only. Absent means on: an integration
   * stored before the switch existed never names it. Switched off, the whole
   * provider stops — its queued emails wait — and these three say why, when and
   * who. Not part of workspaces.updateIntegration: the switch moves only through
   * workspaces.setIntegrationEnabled, which demands a reason.
   */
  enabled?: boolean
  disabled_reason?: string
  disabled_at?: string
  disabled_by?: string
  created_at: string
  updated_at: string
}

/** What one email integration sent and failed to send since the server started. Times are UTC. */
export interface IntegrationHealthEntry {
  /** Every field but `waiting` is null until something reached the provider. */
  last_sent_at: string | null
  /** The sends the provider itself failed or refused; a bad address is counted apart. */
  errors_last_hour: number | null
  /** The sends refused for the address they went to: the list's fault, not the provider's. */
  recipient_errors_last_hour: number | null
  /** The provider's words, with every email address taken out by the server. */
  last_error: string | null
  last_error_class: string | null
  last_error_at: string | null
  /** The emails queued on the integration. */
  waiting: number
}

export interface IntegrationHealthResponse {
  /** When the server started: it counts in memory, so it knows nothing from before. */
  since: string
  /** By integration id; every email integration is there. */
  integrations: Record<string, IntegrationHealthEntry>
}

export interface CreateWorkspaceRequest {
  id: string
  name: string
  settings: WorkspaceSettings
}

export interface Workspace {
  id: string
  name: string
  settings: WorkspaceSettings
  integrations?: Integration[]
  created_at: string
  updated_at: string
}

export interface CreateWorkspaceResponse {
  workspace: Workspace
}

export interface ListWorkspacesResponse {
  workspaces: Workspace[]
}

export interface GetWorkspaceResponse {
  workspace: Workspace
}

export interface UpdateWorkspaceRequest {
  id: string
  name?: string
  settings?: Partial<WorkspaceSettings>
}

export interface UpdateWorkspaceResponse {
  workspace: Workspace
}

export interface CreateAPIKeyRequest {
  workspace_id: string
  email_prefix: string
  // Omitted means full access, mirroring the server default.
  permissions?: UserPermissions
}

export interface CreateAPIKeyResponse {
  token: string
  email: string
}

export interface RemoveMemberRequest {
  workspace_id: string
  user_id: string
}

export interface RemoveMemberResponse {
  status: string
  message: string
}

export interface DeleteWorkspaceRequest {
  id: string
}

export interface DeleteWorkspaceResponse {
  status: string
}

// Integration related types
export interface CreateIntegrationRequest {
  workspace_id: string
  name: string
  /**
   * Zapier is excluded because the server rejects it here at two layers: a Zapier record only
   * exists alongside the API key that workspaces.connectZapier mints for it, and this request
   * cannot mint one. Widening IntegrationType without this would make the call compile and fail
   * at runtime with a 400.
   */
  type: Exclude<IntegrationType, 'zapier'>
  provider?: EmailProvider
  supabase_settings?: SupabaseIntegrationSettings
  llm_provider?: LLMProvider
  firecrawl_settings?: FirecrawlSettings
  email_validation_settings?: EmailValidationSettings
}

export interface UpdateIntegrationRequest {
  workspace_id: string
  integration_id: string
  name: string
  provider?: EmailProvider
  supabase_settings?: SupabaseIntegrationSettings
  llm_provider?: LLMProvider
  firecrawl_settings?: FirecrawlSettings
  email_validation_settings?: EmailValidationSettings
  // No zapier_settings, deliberately. The server rebuilds the integration from scratch on every
  // update and refills the settings from the stored record, so a field here could only express a
  // wipe of the minted address. Renaming a card is the whole of what an update does to one.
}

export interface ClearDestinationSlowdownRequest {
  workspace_id: string
  integration_id: string
  group: DestinationGroup
}

export interface ClearDestinationSlowdownResponse {
  success: boolean
  /** The slowdowns still in force after the clear. */
  slowdowns: DestinationSlowdown[]
}

export interface DeleteIntegrationRequest {
  workspace_id: string
  integration_id: string
}

export interface SetIntegrationEnabledRequest {
  workspace_id: string
  integration_id: string
  enabled: boolean
  /** Required both ways, for the audit row each writes; a preview needs none. */
  reason?: string
  /** Answers the same numbers and writes nothing. */
  preview?: boolean
}

// Integration responses
export interface CreateIntegrationResponse {
  integration_id: string
}

export interface UpdateIntegrationResponse {
  status: string
}

export interface SetIntegrationEnabledResponse {
  /** The integration as workspaces.get shows it, without secrets. */
  integration: Integration
  /** How many of the integration's emails are waiting in the queue. */
  waiting: number
  /**
   * Switching on only: what was cancelled before the waiting emails could go (the same block
   * senderDomains.update answers on a release). All zero otherwise. `cancelled` is the total; the
   * two causes overlap for a player who is both, so don't add them up.
   */
  release: {
    released_waiting: number
    cancelled: number
    cancelled_self_excluded: number
    cancelled_disabled: number
    already_going_out: number
  }
}

export interface DeleteIntegrationResponse {
  status: string
}

/**
 * Rates, in percent of the emails sent, at which the Deliverability page turns a day's complaint
 * rate and hard bounce rate amber and red. For each pair: 0 < amber < red <= 100.
 */
export interface DeliverabilityThresholds {
  complaint_amber_pct: number
  complaint_red_pct: number
  hard_bounce_amber_pct: number
  hard_bounce_red_pct: number
}

/** The daily bounce-rate alert, raised once at least `min_sent` emails were sent that day. */
export interface BounceAlertRule {
  enabled: boolean
  rate_pct: number
  min_sent: number
}

/** Treats a contact as bounced after `count` soft bounces within `window_days` days. */
export interface SoftBounceRule {
  enabled: boolean
  count: number
  window_days: number
}

export interface SignupAlertRule {
  enabled: boolean
}

/**
 * Slows a destination group down when `trigger_421_pct` of its sends of the last 15 minutes were
 * refused for the pace: its limit drops to `factor` of what it is, for `duration_minutes`.
 */
export interface AutoSlowdownRule {
  enabled: boolean
  trigger_421_pct: number
  factor: number
  duration_minutes: number
}

/** The pace a new email integration starts with, and what "apply to all" writes. */
export interface DefaultIntegrationThrottle {
  rate_limit_per_minute: number
  throttle: ThrottleSettings
}

/** How the workspace sends and what watches it. The server fills in the default of every absent field. */
export interface SendingRules {
  deliverability_thresholds: DeliverabilityThresholds
  bounce_alert: BounceAlertRule
  soft_bounce_rule: SoftBounceRule
  signup_alert: SignupAlertRule
  auto_slowdown: AutoSlowdownRule
  default_integration_throttle: DefaultIntegrationThrottle
  /** The moment the sending day turns, "HH:MM" in UTC, never the workspace's zone. "22:00" unless somebody changed it. */
  sending_day_reset_utc?: string
  /** A saved change of that moment that has not taken over yet: the server's record, read only. */
  sending_day_reset_change?: { previous_utc: string; effective_from: string }
  /**
   * Where the 5% stop applies: 'all' (the default) every sender domain not set to false, also one
   * without a record; 'listed' only the domains whose own bounce_stop_enabled is true. The form
   * does not edit this field and leaves it out of a save: the server keeps the stored one.
   */
  bounce_stop_scope?: 'listed' | 'all'
  /**
   * The mail platforms whose mail the 5% stop leaves out (the integrations whose platform is one
   * of these words). The default is an empty list: the stop covers every sender.
   * The form does not edit this field and leaves it out of a save: the server keeps the stored one.
   */
  bounce_stop_skip_platforms?: string[]
  /** The hours marketing emails wait at night. Absent from a server without the night pause. */
  night_pause?: import('./nightPause').NightPauseRule
}

export interface GetSendingRulesResponse {
  /** The rules in force: what the owners saved, defaults for the rest. */
  sending_rules: SendingRules
  /** What a workspace runs on until its owners change them. */
  defaults: SendingRules
}

export interface UpdateSendingRulesRequest {
  workspace_id: string
  sending_rules: SendingRules
}

export interface UpdateSendingRulesResponse {
  status: string
  sending_rules: SendingRules
}

export interface ApplyDefaultThrottleResponse {
  status: string
  /** Configured email integrations the workspace has. */
  email_integrations: number
  /** How many of them changed; the others already had the default pace. */
  updated: number
  integration_ids: string[]
}

/**
 * Connecting Zapier mints an API key and records it as an integration, in one call.
 *
 * The label is all the caller chooses. It names the card and seeds the address of the key, which
 * the server derives itself so no client can claim an address belonging to a key it did not
 * create — and it carries no permission scope, because the grant is domain.ZapierKeyPermissions'
 * to choose.
 */
export interface ConnectZapierRequest {
  workspace_id: string
  label: string
}

export interface ConnectZapierResponse {
  status: string
  /** Shown once. Nothing stores it, so a caller that drops it cannot ask for it again. */
  token: string
  /** Address of the key just minted, also recorded on the integration as api_key_email. */
  email: string
  integration_id: string
}

// Workspace Member types
export interface WorkspaceMember {
  user_id: string
  workspace_id: string
  role: string
  email: string
  type: 'user' | 'api_key'
  created_at: string
  updated_at: string
  invitation_expires_at?: string
  invitation_id?: string
  // Received, not constructed: the stored map may be partial, and synthesised invitation rows
  // carry null. Read it through `?? createEmptyPermissions()`.
  permissions: StoredPermissions | undefined
}

export interface GetWorkspaceMembersResponse {
  members: WorkspaceMember[]
}

// Workspace Member Invitation types
export interface InviteMemberRequest {
  workspace_id: string
  email: string
  permissions: UserPermissions
}

export interface InviteMemberResponse {
  status: string
  message: string
}

// Permission types live in ./permissions, which imports nothing — the constructors are called at
// module scope by consumers that sit in an import cycle with ./client. Only the types are
// re-exported here, because most call sites already import them from this module.
export type {
  ResourcePermissions,
  PermissionResource,
  UserPermissions,
  StoredPermissions
} from './permissions'

// Set User Permissions types
export interface SetUserPermissionsRequest {
  workspace_id: string
  user_id: string
  permissions: UserPermissions
}

export interface SetUserPermissionsResponse {
  status: string
  message: string
}

export interface SetCustomFieldLabelsRequest {
  workspace_id: string
  custom_field_labels: Record<string, string>
}

export interface SetCustomFieldLabelsResponse {
  status: string
  message: string
}

export interface SetBlogSettingsRequest {
  workspace_id: string
  // Absent leaves the stored flag as it is; only the controls that exist to turn
  // the blog on or off send one.
  blog_enabled?: boolean
  blog_settings?: BlogSettings
}

export interface SetBlogSettingsResponse {
  status: string
  message: string
}

// Invitation types
export interface WorkspaceInvitation {
  id: string
  workspace_id: string
  inviter_id: string
  email: string
  expires_at: string
  created_at: string
  updated_at: string
}

export interface User {
  id: string
  email: string
  name: string
  type: string
  created_at: string
  updated_at: string
}

export interface VerifyInvitationTokenResponse {
  status: string
  invitation: WorkspaceInvitation
  workspace: Workspace
  valid: boolean
}

export interface AcceptInvitationResponse {
  status: string
  message: string
  workspace_id: string
  email: string
  token: string
  user: User
  expires_at: string
}

export interface DeleteInvitationRequest {
  invitation_id: string
}

export interface DeleteInvitationResponse {
  status: string
  message: string
}

// An invitation addressed to the signed-in user's email, as they see it: no grant, just
// where it leads and who sent it.
export interface PendingInvitation {
  id: string
  workspace_id: string
  workspace_name: string
  inviter_name?: string
  expires_at: string
}

export interface PendingInvitationsResponse {
  invitations: PendingInvitation[]
}

export interface JoinInvitationResponse {
  status: string
  workspace_id: string
}

interface DetectFaviconResponse {
  iconUrl: string
  coverUrl?: string
}

export const workspaceService = {
  list: () => api.get<ListWorkspacesResponse>('/api/workspaces.list'),

  get: (id: string) => api.get<GetWorkspaceResponse>(`/api/workspaces.get?id=${id}`),

  create: (data: CreateWorkspaceRequest) =>
    api.post<CreateWorkspaceResponse>('/api/workspaces.create', data),

  update: (data: UpdateWorkspaceRequest) =>
    api.post<UpdateWorkspaceResponse>('/api/workspaces.update', data),

  delete: (data: DeleteWorkspaceRequest) =>
    api.post<DeleteWorkspaceResponse>('/api/workspaces.delete', data),

  detectFavicon: (url: string) => api.post<DetectFaviconResponse>('/api/detect-favicon', { url }),

  getMembers: (id: string) =>
    api.get<GetWorkspaceMembersResponse>(`/api/workspaces.members?id=${id}`),

  inviteMember: (data: InviteMemberRequest) =>
    api.post<InviteMemberResponse>('/api/workspaces.inviteMember', data),

  createAPIKey: (data: CreateAPIKeyRequest) =>
    api.post<CreateAPIKeyResponse>('/api/workspaces.createAPIKey', data),

  removeMember: (data: RemoveMemberRequest) =>
    api.post<RemoveMemberResponse>('/api/workspaces.removeMember', data),

  // Integration endpoints
  createIntegration: (data: CreateIntegrationRequest) =>
    api.post<CreateIntegrationResponse>('/api/workspaces.createIntegration', data),

  updateIntegration: (data: UpdateIntegrationRequest) =>
    api.post<UpdateIntegrationResponse>('/api/workspaces.updateIntegration', data),

  integrationHealth: (workspaceId: string) =>
    api.get<IntegrationHealthResponse>(
      `/api/workspaces.integrationHealth?workspace_id=${encodeURIComponent(workspaceId)}`
    ),

  setIntegrationEnabled: (data: SetIntegrationEnabledRequest) =>
    api.post<SetIntegrationEnabledResponse>('/api/workspaces.setIntegrationEnabled', data),

  deleteIntegration: (data: DeleteIntegrationRequest) =>
    api.post<DeleteIntegrationResponse>('/api/workspaces.deleteIntegration', data),

  // Removes one destination slowdown. The sync that sets slowdowns calls the sibling
  // integrations.setDestinationSlowdown endpoint; the console only ever clears.
  clearDestinationSlowdown: (data: ClearDestinationSlowdownRequest) =>
    api.post<ClearDestinationSlowdownResponse>('/api/integrations.clearDestinationSlowdown', data),

  // The label is trimmed here rather than at the one screen that calls this, because the server
  // takes it verbatim as the card's name and accepts a blank-looking one: "   " would mint a real
  // key and leave a card with nothing to read on it.
  connectZapier: (data: ConnectZapierRequest) =>
    api.post<ConnectZapierResponse>('/api/workspaces.connectZapier', {
      ...data,
      label: data.label.trim()
    }),

  // Sending rules: any member who can read the workspace reads them; owners change them.
  getSendingRules: (workspaceId: string) =>
    api.get<GetSendingRulesResponse>(
      `/api/workspaces.getSendingRules?workspace_id=${encodeURIComponent(workspaceId)}`
    ),

  updateSendingRules: (data: UpdateSendingRulesRequest) =>
    api.post<UpdateSendingRulesResponse>('/api/workspaces.updateSendingRules', data),

  // Writes the saved default throttle to every email integration. Owners only.
  applyDefaultThrottle: (workspaceId: string) =>
    api.post<ApplyDefaultThrottleResponse>('/api/workspaces.applyDefaultThrottle', {
      workspace_id: workspaceId
    }),

  // Invitation endpoints
  verifyInvitationToken: (token: string) =>
    api.post<VerifyInvitationTokenResponse>('/api/workspaces.verifyInvitationToken', { token }),

  acceptInvitation: (token: string) =>
    api.post<AcceptInvitationResponse>('/api/workspaces.acceptInvitation', { token }),

  deleteInvitation: (data: DeleteInvitationRequest) =>
    api.post<DeleteInvitationResponse>('/api/workspaces.deleteInvitation', data),

  // The signed-in invitee's side: what they are invited to, and joining without the link.
  pendingInvitations: () =>
    api.get<PendingInvitationsResponse>('/api/workspaces.pendingInvitations'),

  joinInvitation: (invitationId: string) =>
    api.post<JoinInvitationResponse>('/api/workspaces.joinInvitation', {
      invitation_id: invitationId
    }),

  setUserPermissions: (data: SetUserPermissionsRequest) =>
    api.post<SetUserPermissionsResponse>('/api/workspaces.setUserPermissions', data),

  setCustomFieldLabels: (data: SetCustomFieldLabelsRequest) =>
    api.post<SetCustomFieldLabelsResponse>('/api/workspaces.setCustomFieldLabels', data),

  setBlogSettings: (data: SetBlogSettingsRequest) =>
    api.post<SetBlogSettingsResponse>('/api/workspaces.setBlogSettings', data)
}
