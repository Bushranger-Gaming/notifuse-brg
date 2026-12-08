import { Form, InputNumber, Select, Switch } from 'antd'
import type { FormInstance } from 'antd'
import { useLingui } from '@lingui/react/macro'
import { DEFAULT_THROTTLE_WINDOW_SECONDS, THROTTLE_WINDOW_SECONDS } from './destinationThrottle'
import { useThrottleWindowLabel } from './destinationThrottleHooks'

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
  const enabled = Form.useWatch(['throttle', 'enabled'], form) === true
  // Off, the numbers below mean nothing, so they are locked rather than hidden: an owner can
  // still read what is saved before switching it back on.
  const locked = !isOwner || !enabled

  return (
    <div className="mb-6" data-testid="throttle-settings">
      <div className="font-medium">{t`Throttle settings`}</div>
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
        name={['throttle', 'per_destination']}
        label={t`Per destination`}
        valuePropName="checked"
        initialValue={true}
        extra={t`Limits each receiving provider (Gmail, Microsoft, Yahoo, Apple, other) independently. Recommended for deliverability.`}
      >
        <Switch disabled={locked} />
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
        name={['throttle', 'spread_randomly']}
        label={t`Spread randomly`}
        valuePropName="checked"
        initialValue={false}
        extra={t`Spaces sends out with random gaps instead of sending a window's quota at once.`}
      >
        <Switch disabled={locked} />
      </Form.Item>
    </div>
  )
}
