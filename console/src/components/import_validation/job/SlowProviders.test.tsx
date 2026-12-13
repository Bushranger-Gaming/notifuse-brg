import { describe, it, expect } from 'vitest'
import { cleanup, render, screen } from '@testing-library/react'
import type { EmailValidationJob } from '../../../services/api/emailValidation'
import { SlowProviders } from './SlowProviders'
import { stoppedLane, validator } from './jobFixtures'

/** The eta of a check with 7,451 people at Microsoft, asked once in 3 minutes, and 120 at Gmail, asked as usual. */
const SLOW = {
  rows_ahead: 0,
  seconds_per_probe: 15,
  pending_by_group: { microsoft: 7451, gmail: 120 },
  pace_per_group: { microsoft: 1, gmail: 4 },
  seconds_between_checks: { microsoft: 180 }
}

type Job = Pick<EmailValidationJob, 'state' | 'waiting_reason' | 'eta'>
const running = (eta: Job['eta'] = SLOW, extra: Partial<Job> = {}): Job => ({ state: 'running', eta, ...extra })
const show = (job: Job, v: Parameters<typeof SlowProviders>[0]['validator'] = validator()) =>
  render(<SlowProviders job={job} validator={v} />)

// The check page still says this in words; the import page says it in its "By mail provider" card.
describe('a provider that is asked slowly', () => {
  it('says how slowly, and how many people wait for it', () => {
    show(running())

    expect(screen.getByTestId('slow-microsoft')).toHaveTextContent(
      'Microsoft is asked slowly: 1 check every 3 minutes. 7451 people are waiting for it.'
    )
    expect(screen.queryByTestId('slow-gmail')).not.toBeInTheDocument()
  })

  it.each([
    [60, 'Microsoft is asked slowly: 1 check every minute.'],
    [90, 'Microsoft is asked slowly: 1 check every 90 seconds.'],
    [3600, 'Microsoft is asked slowly: 1 check every 60 minutes.']
  ])('words %s seconds between checks as the minutes or the seconds it is', (seconds, words) => {
    show(running({ ...SLOW, seconds_between_checks: { microsoft: seconds } }))

    expect(screen.getByTestId('slow-microsoft')).toHaveTextContent(words)
  })

  it('says one person in the singular', () => {
    show(running({ ...SLOW, pending_by_group: { microsoft: 1 } }))

    expect(screen.getByTestId('slow-microsoft')).toHaveTextContent('1 person is waiting for it.')
  })

  it('names every slow provider with people waiting, and leaves out one nobody waits for', () => {
    show(
      running({
        ...SLOW,
        pending_by_group: { microsoft: 7451, yahoo: 0, gmail: 120 },
        seconds_between_checks: { microsoft: 180, yahoo: 600, gmail: 120 }
      })
    )

    expect(screen.getByTestId('slow-gmail')).toHaveTextContent('Gmail is asked slowly: 1 check every 2 minutes. 120 people are waiting for it.')
    expect(screen.queryByTestId('slow-yahoo')).not.toBeInTheDocument()
  })

  it('counts the people of the web page where the ways are told, and says nothing when they are all at the mail server', () => {
    show(running({ ...SLOW, microsoft_by_lane: { ms_mail: 7000, web: 451 } }))
    expect(screen.getByTestId('slow-microsoft')).toHaveTextContent('1 check every 3 minutes. 451 people are waiting for it.')
    cleanup()

    show(running({ ...SLOW, microsoft_by_lane: { ms_mail: 7451 } }))
    expect(screen.queryByTestId('slow-microsoft')).not.toBeInTheDocument()
    cleanup()

    show(running({ ...SLOW, microsoft_lanes: { ms_mail: { pending: 7451, pace_per_minute: 2 } } }))
    expect(screen.queryByTestId('slow-microsoft')).not.toBeInTheDocument()
  })

  it('says nothing when no provider is slow, the job is not running, the validator is off or Microsoft is stopped', () => {
    const none = { ...SLOW, seconds_between_checks: {} }
    const cases: Array<[Job, Parameters<typeof SlowProviders>[0]['validator']]> = [
      [running(none), validator()],
      [{ state: 'paused', waiting_reason: 'paused', eta: SLOW }, validator()],
      [{ state: 'finished', eta: SLOW }, validator()],
      [running(SLOW, { waiting_reason: 'validator_off' }), validator({ on: false })],
      [running(SLOW), validator({ on: false })],
      [running(SLOW), validator({ microsoft_lane: stoppedLane() })]
    ]
    for (const [job, v] of cases) {
      const view = show(job, v)
      expect(screen.queryByTestId('slow-microsoft')).not.toBeInTheDocument()
      view.unmount()
    }
  })
})
