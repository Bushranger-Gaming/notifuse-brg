import { Divider, Form, InputNumber, Select, Switch } from 'antd'
import type { FormInstance } from 'antd'
import { useLingui } from '@lingui/react/macro'
import {
  DEFAULT_THROTTLE_WINDOW_SECONDS,
  DESTINATION_GROUPS,
  THROTTLE_WINDOW_SECONDS
} from './destinationThrottle'
import { useDestinationGroupLabel, useThrottleWindowLabel } from './destinationThrottleHooks'

interface DestinationThrottleFieldsProps {
  /** The integration drawer's form: the fields live under its `throttle` key. */
  form: FormInstance
  isOwner: boolean
}

/**
 * The "Throttle settings" section of an email integration's drawer: a limit per window, applied
 * to the whole integration or to each receiving provider on its own, on top of the per-minute
 * rate limit above it.
 */
export function DestinationThrottleFields({ form, isOwner }: DestinationThrottleFieldsProps) {
  const { t } = useLingui()
  const windowLabel = useThrottleWindowLabel()
  const groupLabel = useDestinationGroupLabel()
  const enabled = Form.useWatch(['throttle', 'enabled'], form) === true
  const perDestination = Form.useWatch(['throttle', 'per_destination'], form) === true
  const maxPerWindow = Form.useWatch(['throttle', 'max_per_window'], form) as number | null | undefined
  // An empty group uses the maximum, so the maximum is what the empty inputs show.
  const groupPlaceholder =
    typeof maxPerWindow === 'number' && Number.isInteger(maxPerWindow) && maxPerWindow >= 1
      ? String(maxPerWindow)
      : undefined
  // Off, the numbers below mean nothing, so they are locked rather than hidden: an owner can
  // still read what is saved before switching it back on.
  const locked = !isOwner || !enabled

  return (
    <div className="mb-6" data-testid="throttle-settings">
      {/* A section of its own: the divider and a larger title set it apart from the
          fields above, which it would otherwise read as more of. */}
      <Divider className="mt-2 mb-4" />
      <div className="text-base font-medium">{t`Throttle settings`}</div>
      <div className="text-xs text-gray-600 mb-4">
        {t`Limits how many emails are sent per window, on top of the rate limit above. Emails over the limit wait in the queue and go out later; none are dropped.`}
      </div>

      <Form.Item
        name={['throttle', 'enabled']}
        label={t`Enable throttling`}
        valuePropName="checked"
        initialValue={false}
      >
        <Switch disabled={!isOwner} />
      </Form.Item>

      <Form.Item
        name={['throttle', 'max_per_window']}
        label={t`Maximum emails per window`}
        dependencies={[['throttle', 'enabled']]}
        rules={[
          ({ getFieldValue }) => ({
            validator: (_, value: number | null | undefined) => {
              if (getFieldValue(['throttle', 'enabled']) !== true) return Promise.resolve()
              if (typeof value === 'number' && Number.isInteger(value) && value >= 1) {
                return Promise.resolve()
              }
              return Promise.reject(new Error(t`Enter a whole number of at least 1`))
            }
          })
        ]}
      >
        <InputNumber min={1} precision={0} style={{ width: '100%' }} disabled={locked} />
      </Form.Item>

      <Form.Item
        name={['throttle', 'window_seconds']}
        label={t`Window size`}
        initialValue={DEFAULT_THROTTLE_WINDOW_SECONDS}
      >
        <Select
          disabled={locked}
          options={THROTTLE_WINDOW_SECONDS.map((seconds) => ({
            value: seconds,
            label: windowLabel(seconds)
          }))}
        />
      </Form.Item>

      <Form.Item
        name={['throttle', 'per_destination']}
        label={t`Per destination`}
        valuePropName="checked"
        initialValue={true}
        extra={t`Each receiving provider (Gmail, Microsoft, Yahoo, Apple, other) gets a limit of its own inside the maximum above, which caps every destination combined. Recommended for deliverability.`}
      >
        <Switch disabled={locked} />
      </Form.Item>

      {/* Hidden, not unmounted, while per destination is off: a field that is not mounted is left
          out of what the form submits, and the server keeps the limits for when it is switched
          back on. */}
      <div
        className="mb-4 rounded-md bg-gray-50 p-3"
        data-testid="throttle-group-limits"
        style={perDestination ? undefined : { display: 'none' }}
      >
        <div className="font-medium text-sm">{t`Limit per destination`}</div>
        <div className="text-xs text-gray-600 mb-2">
          {t`Optional. A destination left empty uses the maximum above.`}
        </div>
        <div className="grid grid-cols-2 gap-x-4">
          {DESTINATION_GROUPS.map((group) => (
            <Form.Item
              key={group}
              name={['throttle', 'group_limits', group]}
              label={groupLabel(group)}
              className="mb-2"
            >
              <InputNumber
                min={1}
                precision={0}
                style={{ width: '100%' }}
                placeholder={groupPlaceholder}
                disabled={locked}
              />
            </Form.Item>
          ))}
        </div>
      </div>

      <Form.Item
        name={['throttle', 'spread_randomly']}
        label={t`Spread randomly`}
        valuePropName="checked"
        initialValue={false}
        extra={t`Sends go out with random gaps instead of the whole window's quota at once.`}
      >
        <Switch disabled={locked} />
      </Form.Item>
    </div>
  )
}
