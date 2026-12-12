import { useLingui } from '@lingui/react/macro'

/** What went wrong with the validator, as far as its words tell. */
export type ValidatorProblem = 'unreachable' | 'refused' | 'other'

/**
 * Sorts the server's own words about a failed test or a failed reachability call into the few
 * things a person can act on. The words themselves (a resolver's "no such host", a refused token)
 * are for a Details control, not for the page.
 *
 * The same function, word for word, as Part 1's `classifyValidatorProblem` in `jobDisplay.ts` (its
 * follow-up commits, which this branch does not have yet): when Part 1 is merged, delete this file's
 * function and import that one.
 */
export function classifyValidatorProblem(raw: string | undefined): ValidatorProblem {
  const text = (raw ?? '').toLowerCase()
  if (/access token|token rejected|forbidden|unauthori[sz]ed|\b40[13]\b/.test(text)) return 'refused'
  if (/dial tcp|no such host|could not be reached|unreachable|connection refused|timed out|timeout|deadline|lookup/.test(text)) {
    return 'unreachable'
  }
  return 'other'
}

/**
 * The plain sentence for the server's words about a failure, the same three sentences Part 1's start
 * page uses. What the server said stays behind a Details control (`ProblemDetails`).
 */
export function usePlainProblem() {
  const { t } = useLingui()
  return (raw: string | undefined): string => {
    switch (classifyValidatorProblem(raw)) {
      case 'unreachable':
        return t`The validator's address can't be reached`
      case 'refused':
        return t`The validator refused the access token`
      default:
        return t`The validator did not answer`
    }
  }
}
