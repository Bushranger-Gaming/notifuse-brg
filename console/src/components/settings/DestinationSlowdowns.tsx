import { useState } from 'react'
import { Button, Popconfirm, Tag } from 'antd'
import { useLingui } from '@lingui/react/macro'
import type { DestinationGroup, DestinationSlowdown } from '../../services/api/types'
import { useDestinationGroupLabel } from './destinationThrottleHooks'
import { formatDate } from '../../lib/format'

interface DestinationSlowdownsListProps {
  /** Already filtered to the active ones: see useActiveSlowdowns. */
  slowdowns: DestinationSlowdown[]
  /** Whether to offer Clear. The server decides who may actually use it. */
  canClear: boolean
  /** Clears one group's slowdown. Reports its own failures, so it is awaited, not caught here. */
  onClear: (group: DestinationGroup) => Promise<void>
}

/**
 * The temporary slowdowns on one email integration: which receiving provider, how much of its
 * normal limit still applies, until when, and why. Renders nothing when there are none.
 */
export function DestinationSlowdownsList({
  slowdowns,
  canClear,
  onClear
}: DestinationSlowdownsListProps) {
  const { t } = useLingui()
  const groupLabel = useDestinationGroupLabel()
  const [clearing, setClearing] = useState<DestinationGroup | null>(null)

  if (slowdowns.length === 0) return null

  const clear = async (group: DestinationGroup) => {
    setClearing(group)
    try {
      await onClear(group)
    } finally {
      setClearing(null)
    }
  }

  return (
    <div data-testid="destination-slowdowns">
      {slowdowns.map((slowdown) => {
        const percent = Math.round(slowdown.factor * 100)
        const until = formatDate(slowdown.until)
        const label = groupLabel(slowdown.group)
        return (
          <div
            key={slowdown.group}
            className="flex items-start justify-between gap-2 mb-2 last:mb-0"
            data-testid={`slowdown-${slowdown.group}`}
          >
            <div>
              <Tag variant="filled" color="orange">
                {label}
              </Tag>
              <span>{t`${percent}% of the normal limit, until ${until}`}</span>
              {slowdown.reason && (
                <div className="text-xs text-gray-600 mt-1">{slowdown.reason}</div>
              )}
            </div>
            {/* Clearing lifts a protection the sync set because a provider was refusing
                mail, so it asks first, like every other consequential action here. */}
            {canClear && (
              <Popconfirm
                title={t`Clear the ${label} slowdown?`}
                description={t`Sending to ${label} returns to its normal limit now.`}
                okText={t`Clear`}
                cancelText={t`Cancel`}
                onConfirm={() => clear(slowdown.group)}
              >
                <Button
                  size="small"
                  loading={clearing === slowdown.group}
                  disabled={clearing !== null}
                  aria-label={t`Clear ${label} slowdown`}
                >
                  {t`Clear`}
                </Button>
              </Popconfirm>
            )}
          </div>
        )
      })}
    </div>
  )
}
