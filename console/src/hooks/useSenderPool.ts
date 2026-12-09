import { useLingui } from '@lingui/react/macro'
import { plural } from '@lingui/core/macro'
import type { SenderPool } from '../services/api/senderPool'
import { senderPoolIssues, type SenderPoolIssue } from '../utils/senderPool'

// The compact line a pool is shown as where a single sender is shown: how many senders
// share the email and how they take turns. Each mode is one whole sentence in the
// catalogue, for a translation to word all of it.
export const useSenderPoolLabel = (): ((pool: SenderPool) => string) => {
  const { t } = useLingui()
  return (pool) => {
    const count = pool.senders.length
    switch (pool.mode) {
      case 'random':
        return t`${plural(count, {
          one: 'Pool: # sender (random)',
          other: 'Pool: # senders (random)'
        })}`
      case 'sticky':
        return t`${plural(count, {
          one: 'Pool: # sender (sticky)',
          other: 'Pool: # senders (sticky)'
        })}`
      default:
        return t`${plural(count, {
          one: 'Pool: # sender (sequential)',
          other: 'Pool: # senders (sequential)'
        })}`
    }
  }
}

// What each shape issue of a pool says, in the user's language
export const useSenderPoolIssueMessage = (): ((issue: SenderPoolIssue) => string) => {
  const { t } = useLingui()
  return (issue) => {
    switch (issue.kind) {
      case 'too-few':
        return t`A sender pool needs at least 2 senders`
      case 'too-many':
        return t`A sender pool can have at most 50 senders`
      case 'duplicate':
        return t`A sender can be in a pool only once`
      case 'weight':
        return t`Each weight must be a whole number from 1 to 100`
      case 'total': {
        const total = issue.total
        return t`The weights must add up to 100% (now ${total}%)`
      }
    }
  }
}

// The first thing wrong with a pool, in words, or undefined for a pool the server will
// accept as to shape and for no pool at all. For a form rule that blocks the save.
export const useSenderPoolValidationMessage = (): ((
  pool: SenderPool | undefined
) => string | undefined) => {
  const describe = useSenderPoolIssueMessage()
  return (pool) => {
    const [first] = senderPoolIssues(pool)
    return first ? describe(first) : undefined
  }
}
