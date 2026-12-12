import { useLingui } from '@lingui/react/macro'
import { classifyValidatorProblem } from './jobDisplay'

/**
 * The plain sentence for the server's words about a failed test or a failed reachability call, sorted by
 * part 1's `classifyValidatorProblem`. The words themselves (a resolver's "no such host", a refused token)
 * are for a Details control (`ProblemDetails`), not for the page. Where the words fall in none of the
 * sorted kinds, a caller that wants them on the page (a message that has no Details to hold them) asks for
 * them with `rawIfUnsorted`.
 */
export function usePlainProblem() {
  const { t } = useLingui()
  return (raw: string | undefined, rawIfUnsorted = false): string => {
    switch (classifyValidatorProblem(raw)) {
      case 'unreachable':
        return t`The validator's address can't be reached`
      case 'refused':
        return t`The validator refused the access token`
      default:
        return rawIfUnsorted && raw ? raw : t`The validator did not answer`
    }
  }
}
