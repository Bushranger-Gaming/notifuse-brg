/**
 * The lower-cased mail domain of an address, read after the LAST `@` (a quoted local part
 * may hold others: `"a@b"@example.com` is mail of example.com), with the ASCII whitespace
 * trimmed. '' for an address with no domain.
 *
 * It is the same reading the server makes of an address (domain.SenderDomainOfEmail), the
 * one a sender domain's record is stored under: every place the console asks for a
 * sender's domain — the integration card's sender state — uses it, so the two agree.
 */
export function SenderDomainOfEmail(email: string): string {
  const trimmed = email.trim()
  const at = trimmed.lastIndexOf('@')
  if (at < 0 || at === trimmed.length - 1) {
    return ''
  }
  return trimmed.slice(at + 1).toLowerCase()
}