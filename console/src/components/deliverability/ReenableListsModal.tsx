import { useState } from 'react'
import { Checkbox, Modal, Typography } from 'antd'
import { useLingui } from '@lingui/react/macro'
import { plural } from '@lingui/core/macro'
import type { SuppressedAddress } from '../../services/api/deliverability'
import { bouncedLists, restorableLists } from './bouncedLists'

const { Text } = Typography

interface ReenableListsModalProps {
  /** The address whose bounced lists are offered. */
  address: SuppressedAddress
  /** True while the request is in flight. */
  confirming: boolean
  onCancel: () => void
  /** The ids of the lists the operator left ticked. */
  onConfirm: (listIds: string[]) => void
}

/**
 * Asks which of an address's bounced lists to re-enable. All are ticked to begin
 * with, because the usual case is one bounce that marked them all; the operator
 * unticks the lists the contact should stay off. Mount it with the address as its
 * key so its ticks start over for each address.
 */
export function ReenableListsModal({
  address,
  confirming,
  onCancel,
  onConfirm
}: ReenableListsModalProps) {
  const { t } = useLingui()
  const lists = bouncedLists(address)
  // Only the lists the server can bring back are offered as choices. A bounce once overwrote an
  // unsubscribe with "bounced", so a list whose history does not show it was subscribed or
  // awaiting confirmation is shown, unticked and locked, with the reason: re-enabling it would
  // risk subscribing someone who opted out.
  const restorable = restorableLists(address)
  const [selected, setSelected] = useState<string[]>(() => restorable.map((list) => list.list_id))

  const allSelected = restorable.length > 0 && selected.length === restorable.length
  const count = selected.length

  return (
    <Modal
      open
      centered
      width={420}
      title={t`Re-enable ${address.email}`}
      okText={t`${plural(count, { one: 'Re-enable # list', other: 'Re-enable # lists' })}`}
      cancelText={t`Cancel`}
      okButtonProps={{ disabled: count === 0, 'data-testid': 'reenable-confirm' }}
      confirmLoading={confirming}
      onOk={() => onConfirm(selected)}
      onCancel={onCancel}
    >
      <Text type="secondary" className="block mb-3">
        {t`They will receive emails again on the lists you leave ticked.`}
      </Text>
      {restorable.length > 0 && (
        <Checkbox
          className="mb-2"
          checked={allSelected}
          indeterminate={count > 0 && !allSelected}
          onChange={(e) =>
            setSelected(e.target.checked ? restorable.map((list) => list.list_id) : [])
          }
        >
          {t`Select all`}
        </Checkbox>
      )}
      <Checkbox.Group
        className="flex flex-col gap-2 pl-6"
        value={selected}
        onChange={(values) => setSelected(values as string[])}
      >
        {lists.map((list) => {
          const name = list.list_name || list.list_id
          const canRestore = list.restore_status !== undefined
          return (
            <div key={list.list_id}>
              <Checkbox value={list.list_id} disabled={!canRestore}>
                {name}
                {list.restore_status === 'pending' && (
                  <Text type="secondary" className="ml-2 text-xs">
                    {t`comes back as pending`}
                  </Text>
                )}
              </Checkbox>
              {!canRestore && (
                <div className="ml-6 text-xs text-gray-500">
                  {t`Not re-enabled automatically: nothing shows this contact was subscribed before the bounce, so they may have unsubscribed.`}
                </div>
              )}
            </div>
          )
        })}
      </Checkbox.Group>
    </Modal>
  )
}
