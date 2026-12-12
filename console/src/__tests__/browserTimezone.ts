import { afterAll, beforeAll, expect } from 'vitest'

/**
 * Puts the "browser" in `zone` for the tests of the file that calls it: Node reads
 * process.env.TZ at the moment it is set, so Date, Intl.DateTimeFormat().resolvedOptions()
 * and dayjs() all behave as they do in a browser in that zone. Whatever zone the machine
 * running the tests is in no longer decides what they see.
 */
export function browserIsIn(zone: string): void {
  let before = ''
  beforeAll(() => {
    before = Intl.DateTimeFormat().resolvedOptions().timeZone
    process.env.TZ = zone
    // Fail loudly if the runtime did not take the zone: every test below would be vacuous
    expect(Intl.DateTimeFormat().resolvedOptions().timeZone).toBe(zone)
  })
  afterAll(() => {
    process.env.TZ = before
  })
}
