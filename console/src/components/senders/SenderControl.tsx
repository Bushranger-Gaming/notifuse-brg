import React, { useEffect, useId, useRef } from 'react'
import { Button, InputNumber, Radio, Select } from 'antd'
import { DeleteOutlined } from '@ant-design/icons'
import { useLingui } from '@lingui/react/macro'
import type { SenderPool, SenderPoolMode } from '../../services/api/senderPool'
import type { SenderSelectOption } from '../../utils/marketingSenders'
import {
  SENDER_POOL_MAX_SENDERS,
  SENDER_POOL_MIN_SENDERS,
  SENDER_POOL_MODES,
  addPoolSender,
  flattenSenderOptions,
  formatWeight,
  parseWeight,
  removePoolSender,
  senderPoolIssues,
  senderPoolTotal,
  setPoolWeight,
  splitPoolEvenly,
  withoutSenderOptions
} from '../../utils/senderPool'
import { useSenderPoolIssueMessage } from '../../hooks/useSenderPool'

// What the control edits: the one sender an email goes out from, or a pool of senders that
// share it. At most one of them is set; a pool takes precedence over a sender on the server,
// so the control never leaves a sender behind a pool.
export interface SenderSelection {
  sender_id?: string
  sender_pool?: SenderPool
}

interface SenderControlProps {
  value: SenderSelection
  onChange: (next: SenderSelection) => void
  // The picker of "One sender": the entry for no override first, then the senders
  oneSenderOptions: SenderSelectOption[]
  // The senders a pool can draw from
  poolSenderOptions: SenderSelectOption[]
}

type SenderChoice = 'one' | 'pool'

// The sender of an email: "One sender" is today's picker, "Sender pool" spreads the
// recipients across several senders in proportion to a weight each. Switching between the
// two keeps what the other held for as long as the control is on screen, so a user who
// tries a pool and goes back finds the sender they had.
export const SenderControl: React.FC<SenderControlProps> = ({
  value,
  onChange,
  oneSenderOptions,
  poolSenderOptions
}) => {
  const { t } = useLingui()
  const describeIssue = useSenderPoolIssueMessage()
  // The radios of one control are one group of their own: an email can list several
  // variations, each with a control, and radios sharing a name would share a choice
  const groupName = useId()

  const pool = value.sender_pool
  const choice: SenderChoice = pool ? 'pool' : 'one'

  // What each choice held when it was left. A sender stored behind a pool is not the one the
  // user chose: the pool takes precedence over it on the server, so going back to one sender
  // starts from none rather than from that sender.
  const lastSenderId = useRef<string | undefined>(pool ? undefined : value.sender_id)
  const lastPool = useRef<SenderPool | undefined>(pool)
  useEffect(() => {
    if (pool) lastPool.current = pool
    else lastSenderId.current = value.sender_id
  }, [pool, value.sender_id])

  const senderOptions = flattenSenderOptions(poolSenderOptions)
  const senderLabel = (senderId: string) =>
    senderOptions.find((option) => option.value === senderId)?.label ?? senderId

  const handleChoice = (next: SenderChoice) => {
    if (next === choice) return
    if (next === 'one') {
      onChange(lastSenderId.current ? { sender_id: lastSenderId.current } : {})
      return
    }
    // A sender already chosen starts the pool, so the user adds the others to it. One no
    // integration has any more is not worth carrying into a pool the server would refuse.
    const kept = lastSenderId.current
    const seeded =
      kept && senderOptions.some((option) => option.value === kept)
        ? { sender_id: kept, weight: 100 }
        : undefined
    onChange({
      sender_pool: lastPool.current ?? {
        mode: 'sequential',
        senders: seeded ? [seeded] : []
      }
    })
  }

  const modeShortLabel: Record<SenderPoolMode, string> = {
    sequential: t`Sequential`,
    random: t`Random`,
    sticky: t`Sticky per player`
  }
  const modeHelp: Record<SenderPoolMode, string> = {
    sequential: t`Sequential - takes turns in proportion to the weights`,
    random: t`Random - picks at random in proportion to the weights`,
    sticky: t`Sticky per player - each player always gets the same sender; best for reputation`
  }

  const renderPool = (current: SenderPool) => {
    const chosen = new Set(current.senders.map((member) => member.sender_id))
    const addable = withoutSenderOptions(poolSenderOptions, chosen)
    const issues = senderPoolIssues(current)
    const total = senderPoolTotal(current)
    const hasSenders = current.senders.length > 0
    // The total is the one issue the weights column shows on its own line; the others are
    // listed below it. Too few senders is a prompt, not a fault, until the user has added
    // some.
    const totalOff = issues.some((issue) => issue.kind === 'total') && hasSenders
    const otherIssues = issues.filter((issue) => issue.kind !== 'total' && issue.kind !== 'too-few')
    const tooFew = issues.some((issue) => issue.kind === 'too-few')

    return (
      <div className="space-y-2">
        <Select
          className="w-full"
          aria-label={t`Pool mode`}
          value={current.mode}
          optionLabelProp="short"
          onChange={(mode: SenderPoolMode) => onChange({ sender_pool: { ...current, mode } })}
          options={SENDER_POOL_MODES.map((mode) => ({
            value: mode,
            label: modeHelp[mode],
            short: modeShortLabel[mode]
          }))}
          popupMatchSelectWidth={false}
        />
        <div className="text-xs text-gray-500">{modeHelp[current.mode]}</div>

        {hasSenders && (
          <ul className="m-0 p-0 list-none space-y-1">
            {current.senders.map((member) => {
              const label = senderLabel(member.sender_id)
              return (
                <li key={member.sender_id} className="flex items-center gap-2">
                  <span className="flex-1 min-w-0 truncate text-sm" title={label}>
                    {label}
                  </span>
                  <InputNumber
                    size="small"
                    min={1}
                    max={100}
                    precision={0}
                    value={member.weight}
                    aria-label={t`Weight of ${label}`}
                    onChange={(weight) =>
                      onChange({
                        sender_pool: setPoolWeight(current, member.sender_id, weight ?? 0)
                      })
                    }
                    formatter={formatWeight}
                    parser={parseWeight}
                    style={{ width: 76 }}
                  />
                  <Button
                    type="text"
                    size="small"
                    danger
                    icon={<DeleteOutlined />}
                    aria-label={t`Remove ${label} from the pool`}
                    onClick={() =>
                      onChange({ sender_pool: removePoolSender(current, member.sender_id) })
                    }
                  />
                </li>
              )
            })}
          </ul>
        )}

        {current.senders.length < SENDER_POOL_MAX_SENDERS && (
          <Select
            className="w-full"
            aria-label={t`Add a sender to the pool`}
            placeholder={t`Add a sender...`}
            value={null}
            options={addable}
            onChange={(senderId: string) =>
              onChange({ sender_pool: addPoolSender(current, senderId) })
            }
          />
        )}

        <div className="flex items-center gap-2 text-sm">
          {totalOff ? (
            <span role="alert" className="text-red-500">
              {t`Total: ${total}%. The weights must add up to 100%.`}
            </span>
          ) : (
            <span className="text-gray-600">{t`Total: ${total}%`}</span>
          )}
          {current.senders.length >= SENDER_POOL_MIN_SENDERS && (
            <Button
              type="link"
              size="small"
              className="!p-0 !h-auto"
              onClick={() => onChange({ sender_pool: splitPoolEvenly(current) })}
            >
              {t`Split evenly`}
            </Button>
          )}
        </div>
        {tooFew && <div className="text-xs text-gray-500">{describeIssue({ kind: 'too-few' })}</div>}
        {otherIssues.map((issue) => (
          <div key={issue.kind} role="alert" className="text-xs text-red-500">
            {describeIssue(issue)}
          </div>
        ))}
      </div>
    )
  }

  return (
    <div className="space-y-2">
      <Radio.Group
        name={groupName}
        size="small"
        optionType="button"
        value={choice}
        onChange={(event) => handleChoice(event.target.value as SenderChoice)}
        options={[
          { value: 'one', label: t`One sender` },
          { value: 'pool', label: t`Sender pool` }
        ]}
      />
      {pool ? (
        renderPool(pool)
      ) : (
        <Select
          className="w-full"
          aria-label={t`Sender`}
          value={value.sender_id ?? ''}
          options={oneSenderOptions}
          onChange={(senderId: string) => onChange(senderId ? { sender_id: senderId } : {})}
        />
      )}
    </div>
  )
}
