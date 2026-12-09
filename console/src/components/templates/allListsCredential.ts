/**
 * Template variables whose links carry the contact's email HMAC: the credential that opens the
 * contact's whole preferences page and lets its holder unsubscribe every list. Only the
 * unsubscribe link (unsubscribe_url) and the List-Unsubscribe header carry the list-scoped token,
 * which reaches the one list an email was sent for. The server keeps the same list
 * (domain.AllListsCredentialVariables) and warns about it when a marketing template is saved.
 */
export const ALL_LISTS_CREDENTIAL_VARIABLES = [
  'confirm_subscription_url',
  'notification_center_url',
  'tracking_optout_url',
  'tracking_preferences_url'
] as const

/** The categories whose emails carry a list's unsubscribe link, and so are checked. */
export const ALL_LISTS_CREDENTIAL_CATEGORIES: ReadonlyArray<string> = ['marketing', 'blog']

const names = ALL_LISTS_CREDENTIAL_VARIABLES.join('|')
// A variable counts where Liquid reads it: inside {{ ... }} or {% ... %}
const pattern = new RegExp(
  `\\{\\{[^}]*\\b(${names})\\b[^}]*\\}\\}|\\{%[^%]*\\b(${names})\\b[^%]*%\\}`,
  'g'
)

/**
 * Returns, sorted and once each, the all-lists-credential variables the given pieces of template
 * content (subject, preview text, MJML source, the JSON of a visual tree) use.
 */
export function findAllListsCredentialVariables(
  parts: ReadonlyArray<string | null | undefined>
): string[] {
  const found = new Set<string>()
  for (const part of parts) {
    if (!part) continue
    for (const match of part.matchAll(pattern)) {
      const name = match[1] || match[2]
      if (name) found.add(name)
    }
  }
  return Array.from(found).sort()
}
