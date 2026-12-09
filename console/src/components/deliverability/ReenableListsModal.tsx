import { useState } from 'react'
import { Checkbox, Modal, Typography } from 'antd'
import { useLingui } from '@lingui/react/macro'
import { plural } from '@lingui/core/macro'
import type { SuppressedAddress } from '../../services/api/deliverability'
import { bouncedLists } from './bouncedLists'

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
  const [selected, setSelected] = useState<string[]>(() => lists.map((list) => list.list_id))

  const allSelected = selected.length === lists.length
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
      <Checkbox
        className="mb-2"
        checked={allSelected}
        indeterminate={count > 0 && !allSelected}
        onChange={(e) => setSelected(e.target.checked ? lists.map((list) => list.list_id) : [])}
      >
        {t`Select all`}
      </Checkbox>
      <Checkbox.Group
        className="flex flex-col gap-2 pl-6"
        value={selected}
        onChange={(values) => setSelected(values as string[])}
        options={lists.map((list) => ({
          value: list.list_id,
          label: list.list_name || list.list_id
        }))}
      />
    </Modal>
  )
}
