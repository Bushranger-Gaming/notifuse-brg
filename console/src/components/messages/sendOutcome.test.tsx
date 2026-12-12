import { describe, it, expect } from 'vitest'
import { renderHook } from '@testing-library/react'
import type { ReactNode } from 'react'
import { i18n } from '@lingui/core'
import { I18nProvider } from '@lingui/react'
import { readBounce, readReason, sendOutcome, useSendReason } from './sendOutcome'

const at = '2026-12-12T10:00:00Z'
const message = (status_info?: string, more: Record<string, string> = {}) => ({ sent_at: at, failed_at: at, status_info, ...more })

describe('what became of a send', () => {
  it('is sent only when no failure is written, though the server writes sent_at on every message', () => {
    expect(sendOutcome({ sent_at: at })).toBe('sent')
    expect(sendOutcome(message('skipped: address suppressed (bounced)'))).toBe('skipped')
    expect(sendOutcome(message('authentication failed with code: 535'))).toBe('refused')
    expect(sendOutcome(message())).toBe('refused')
  })

  it('is sent when the email arrived after all, whatever the failure says', () => {
    const unconfirmed = 'the server never confirmed the message'
    for (const event of ['delivered_at', 'opened_at', 'clicked_at', 'bounced_at', 'complained_at']) {
      expect(sendOutcome(message(unconfirmed, { [event]: at })), event).toBe('sent')
    }
  })
})

describe('what a technical reason says', () => {
  // The texts the server writes, and the ones providers sent us.
  const texts: Array<[string, string, string?]> = [
    ['skipped: address suppressed (bounced)', 'blocked_bounced'],
    ['skipped: address suppressed (complained)', 'blocked_complained'],
    ['skipped: address suppressed (manual)', 'blocked'],
    ['skipped: something new', 'skipped'],
    ['failed to send email: authentication failed with code: 535', 'login', '535'],
    ['XOAUTH2 authentication failed with code: 334, response: x', 'login', '334'],
    ['AccessDeniedException: User is not authorized to perform ses:SendEmail, status code: 403', 'login', '403'],
    ['API returned non-OK status code 429', 'slow_down', '429'],
    ['421 4.7.0 too many messages, rate limit exceeded', 'slow_down', '421'],
    ['message rejected with code 452: 4.3.1 quota exceeded', 'quota', '452'],
    ['from address a@b.example is not a sender of integration x: refusing to send', 'sender_unknown'],
    ['SES error: MessageRejected: Email address is not verified.', 'sender_unknown'],
    ['failed to send email: RCPT TO rejected for x@example.test with code 550: 5.1.1 User unknown', 'address_refused', '550'],
    [
      'API returned non-OK status code 403: {"errors":[{"message":"The from address does not match a verified Sender Identity. Mail from domain \\"example.com\\" is not verified."}]}',
      'sender_unknown',
      '403'
    ],
    // A number in the address is no code of the provider.
    ['failed to send email: RCPT TO rejected for room.401@hotel.example with code 550: 5.1.1 user unknown', 'address_refused', '550'],
    ['failed to send email: RCPT TO rejected for 421@hotel.example with code 550: 5.1.1 user unknown', 'address_refused', '550'],
    ['failed to send email: RCPT TO timed out after 30s', 'no_answer'],
    ['dial tcp 10.0.0.5:587: connect: connection refused', 'no_answer'],
    ['the server never confirmed the message: DATA timed out after 30s', 'unconfirmed'],
    ['API error: status code: 503', 'provider_trouble', '503'],
    ['template compilation failed: unknown tag', 'not_built'],
    ['message rejected with code 554: 5.7.1 blocked', 'refused', '554'],
    ['something nobody has seen', 'refused']
  ]
  it.each(texts)('%s', (raw, kind, code) => {
    expect(readReason(raw).kind).toBe(kind)
    expect(readReason(raw).code).toBe(code)
  })

  it.each([
    ['550 5.1.1 The email account that you tried to reach does not exist', 'no_mailbox'],
    ['user_unknown', 'no_mailbox'],
    ['552 5.2.2 mailbox full', 'full'],
    ['550 5.7.1 Our system has detected that this message is likely unsolicited mail', 'blocked'],
    ['hardbounce unione 550 5.1.1 user unknown', 'no_mailbox'],
    ['delivery failed', 'other']
  ])('a bounce: %s', (raw, kind) => {
    expect(readBounce(raw).kind).toBe(kind)
  })

  it('says it in plain words with the code in brackets, and nothing for an email that was sent', () => {
    i18n.loadAndActivate({ locale: 'en', messages: {} })
    const wrapper = ({ children }: { children: ReactNode }) => <I18nProvider i18n={i18n}>{children}</I18nProvider>
    const { result } = renderHook(() => useSendReason(), { wrapper })
    expect(result.current(message('skipped: address suppressed (bounced)'))).toBe('On the block list (bounced before)')
    expect(result.current(message('authentication failed with code: 535'))).toBe('The provider refused our login (535)')
    expect(result.current(message())).toBe('The provider gave no reason')
    expect(result.current({ sent_at: at })).toBe('')
    expect(result.current({ sent_at: at, bounced_at: at, status_info: '550 5.1.1 user unknown' })).toBe("The mailbox doesn't exist (550)")
    expect(result.current({ sent_at: at, bounced_at: at })).toBe('The mail server returned the email')
    expect(result.current({ sent_at: at, complained_at: at, status_info: 'abuse' })).toBe('The person marked it as spam')
    // It arrived after all: what the first answer said is no reason for anything.
    expect(result.current(message('the server never confirmed the message', { delivered_at: at }))).toBe('')
  })
})
