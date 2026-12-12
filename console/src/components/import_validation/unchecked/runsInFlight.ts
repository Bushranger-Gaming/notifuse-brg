/**
 * The imports without checks that still have a batch on its way, by the key of their progress. A stopped
 * import sends nothing more, but its last batch is only counted when it is answered: a new start of the
 * same file waits for that, or it would send the people of that batch again.
 */
const inFlight = new Map<string, Promise<void>>()

export function trackRun(key: string, run: Promise<void>) {
  inFlight.set(key, run)
  void run.finally(() => {
    if (inFlight.get(key) === run) inFlight.delete(key)
  })
}

export async function runSettled(key: string): Promise<void> {
  await inFlight.get(key)
}

/** What a reload of the tab does to them: for the tests, which cannot reload. */
export function forgetRuns() {
  inFlight.clear()
}
