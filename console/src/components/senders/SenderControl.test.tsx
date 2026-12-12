import { useState } from 'react'
import { describe, it, expect, vi } from 'vitest'
import { render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { i18n } from '@lingui/core'
import { I18nProvider } from '@lingui/react'
import { SenderControl, type SenderSelection } from './SenderControl'
import type { SenderPoolMember } from '../../services/api/senderPool'
import type { SenderSelectOption } from '../../utils/marketingSenders'

const HELLO = 'Hello <hello@example.com>'
const NEWS = 'News <news@example.com>'
const OPS = 'Ops <ops@example.com>'

// The senders of two integrations, grouped by integration as the pickers offer them
const poolSenderOptions: SenderSelectOption[] = [
  {
    label: 'Marketing',
    options: [
      { value: 'sender-hello', label: HELLO },
      { value: 'sender-news', label: NEWS }
    ]
  },
  { label: 'Other', options: [{ value: 'sender-ops', label: OPS }] }
]
const oneSenderOptions: SenderSelectOption[] = [
  { value: '', label: 'Template sender' },
  ...poolSenderOptions
]

// The control is controlled: this keeps its value the way a form does, and reports each change
const Harness = ({
  initial,
  onChange,
  byProvider
}: {
  initial: SenderSelection
  byProvider?: boolean
  onChange: (value: SenderSelection) => void
}) => {
  const [value, setValue] = useState<SenderSelection>(initial)
  return (
    <SenderControl
      value={value}
      onChange={(next) => {
        setValue(next)
        onChange(next)
      }}
      oneSenderOptions={oneSenderOptions}
      poolSenderOptions={poolSenderOptions}
      byProvider={byProvider}
    />
  )
}

const renderControl = (initial: SenderSelection = {}, byProvider?: boolean) => {
  const onChange = vi.fn()
  render(
    <I18nProvider i18n={i18n}>
      <Harness initial={initial} onChange={onChange} byProvider={byProvider} />
    </I18nProvider>
  )
  return onChange
}

const lastValue = (onChange: { mock: { calls: unknown[][] } }) =>
  onChange.mock.calls[onChange.mock.calls.length - 1][0] as SenderSelection

const optionContents = () =>
  Array.from(document.querySelectorAll<HTMLElement>('.ant-select-item-option-content'))

const choice = (name: string) => screen.getByRole('radio', { name })

// Opens the select called `name` and clicks the option with this text
const pick = async (name: string, option: string) => {
  await userEvent.click(screen.getByRole('combobox', { name }))
  await waitFor(() => expect(optionContents().length).toBeGreaterThan(0))
  await userEvent.click(optionContents().find((o) => o.textContent === option) as HTMLElement)
}

const addToPool = (option: string) => pick('Add a sender to the pool', option)

const weightInput = (sender: string) => screen.getByRole('spinbutton', { name: `Weight of ${sender}` })
const weights = () =>
  screen.getAllByRole('spinbutton').map((input) => (input as HTMLInputElement).value)

const setWeight = async (sender: string, weight: number) => {
  const input = weightInput(sender)
  await userEvent.clear(input)
  await userEvent.type(input, String(weight))
  await userEvent.tab()
}

describe('SenderControl one sender', () => {
  it('is the picker of today by default, with the choice between one sender and a pool above it', () => {
    renderControl({ sender_id: 'sender-news' })

    expect(choice('One sender')).toBeChecked()
    expect(choice('Sender pool')).not.toBeChecked()
    const select = screen.getByRole('combobox', { name: 'Sender' }).closest('.ant-select')
    expect(within(select as HTMLElement).getByText(NEWS)).toBeInTheDocument()
  })

  it('shows "Template sender" for no override, and reports a chosen sender', async () => {
    const onChange = renderControl({})
    const select = screen.getByRole('combobox', { name: 'Sender' }).closest('.ant-select')
    expect(within(select as HTMLElement).getByText('Template sender')).toBeInTheDocument()

    await pick('Sender', OPS)

    expect(lastValue(onChange)).toEqual({ sender_id: 'sender-ops' })
  })

  it('reports no sender and no pool when "Template sender" is chosen again', async () => {
    const onChange = renderControl({ sender_id: 'sender-news' })

    await pick('Sender', 'Template sender')

    expect(lastValue(onChange)).toEqual({})
  })

  it('groups the senders by integration', async () => {
    renderControl({})

    await userEvent.click(screen.getByRole('combobox', { name: 'Sender' }))

    await waitFor(() => expect(optionContents().length).toBeGreaterThan(0))
    const groups = Array.from(document.querySelectorAll<HTMLElement>('.ant-select-item-group'))
    expect(groups.map((group) => group.textContent)).toEqual(['Marketing', 'Other'])
  })
})

describe('SenderControl switching between one sender and a pool', () => {
  it('starts the pool with the sender already chosen, at 100', async () => {
    const onChange = renderControl({ sender_id: 'sender-news' })

    await userEvent.click(choice('Sender pool'))

    expect(lastValue(onChange)).toEqual({
      sender_pool: { mode: 'sequential', senders: [{ sender_id: 'sender-news', weight: 100 }] }
    })
    expect(choice('Sender pool')).toBeChecked()
    expect(weights()).toEqual(['100%'])
  })

  it('gives back the one sender when the user goes back from the pool, and drops the pool', async () => {
    const onChange = renderControl({ sender_id: 'sender-news' })

    await userEvent.click(choice('Sender pool'))
    await addToPool(HELLO)
    await userEvent.click(choice('One sender'))

    expect(lastValue(onChange)).toEqual({ sender_id: 'sender-news' })
    expect('sender_pool' in lastValue(onChange)).toBe(false)
    const select = screen.getByRole('combobox', { name: 'Sender' }).closest('.ant-select')
    expect(within(select as HTMLElement).getByText(NEWS)).toBeInTheDocument()
  })

  it('gives the pool back when the user returns to it, with its weights', async () => {
    const onChange = renderControl({ sender_id: 'sender-news' })

    await userEvent.click(choice('Sender pool'))
    await addToPool(HELLO)
    await setWeight(NEWS, 70)
    await setWeight(HELLO, 30)
    await userEvent.click(choice('One sender'))
    await userEvent.click(choice('Sender pool'))

    expect(lastValue(onChange)).toEqual({
      sender_pool: {
        mode: 'sequential',
        senders: [
          { sender_id: 'sender-news', weight: 70 },
          { sender_id: 'sender-hello', weight: 30 }
        ]
      }
    })
  })

  it('starts an empty pool when no sender was chosen', async () => {
    const onChange = renderControl({})

    await userEvent.click(choice('Sender pool'))

    expect(lastValue(onChange)).toEqual({ sender_pool: { mode: 'sequential', senders: [] } })
  })

  it('does not carry a sender no integration has into the pool', async () => {
    const onChange = renderControl({ sender_id: 'sender-gone' })

    await userEvent.click(choice('Sender pool'))

    expect(lastValue(onChange)).toEqual({ sender_pool: { mode: 'sequential', senders: [] } })
    await userEvent.click(choice('One sender'))
    expect(lastValue(onChange)).toEqual({ sender_id: 'sender-gone' })
  })

  // The pool takes precedence over a sender stored behind it, so that sender is not what the user
  // chose and does not come back when they leave the pool
  it('starts from no sender when the user leaves a pool that had a sender stored behind it', async () => {
    const onChange = renderControl({
      sender_id: 'sender-ops',
      sender_pool: {
        mode: 'sequential',
        senders: [
          { sender_id: 'sender-hello', weight: 50 },
          { sender_id: 'sender-news', weight: 50 }
        ]
      }
    })

    await userEvent.click(choice('One sender'))

    expect(lastValue(onChange)).toEqual({})
    const select = screen.getByRole('combobox', { name: 'Sender' }).closest('.ant-select')
    expect(within(select as HTMLElement).getByText('Template sender')).toBeInTheDocument()
  })

  it('opens on the pool when the value has one', () => {
    renderControl({
      sender_pool: {
        mode: 'sticky',
        senders: [
          { sender_id: 'sender-hello', weight: 40 },
          { sender_id: 'sender-news', weight: 60 }
        ]
      }
    })

    expect(choice('Sender pool')).toBeChecked()
    expect(weights()).toEqual(['40%', '60%'])
  })
})

describe('SenderControl pool', () => {
  const twoSenders = {
    sender_pool: {
      mode: 'sequential' as const,
      senders: [
        { sender_id: 'sender-hello', weight: 50 },
        { sender_id: 'sender-news', weight: 50 }
      ]
    }
  }

  it('offers the senders not yet in the pool, grouped by integration', async () => {
    renderControl(twoSenders)
    expect(screen.getByText('Add a sender...')).toBeInTheDocument()

    await userEvent.click(screen.getByRole('combobox', { name: 'Add a sender to the pool' }))

    await waitFor(() => expect(optionContents().length).toBeGreaterThan(0))
    expect(optionContents().map((option) => option.textContent)).toEqual([OPS])
    const groups = Array.from(document.querySelectorAll<HTMLElement>('.ant-select-item-group'))
    expect(groups.map((group) => group.textContent)).toEqual(['Other'])
  })

  it('splits evenly as senders are added: 2 senders 50/50, 3 senders 34/33/33', async () => {
    const onChange = renderControl({})

    await userEvent.click(choice('Sender pool'))
    await addToPool(HELLO)
    await addToPool(NEWS)
    expect(weights()).toEqual(['50%', '50%'])
    await addToPool(OPS)

    expect(weights()).toEqual(['34%', '33%', '33%'])
    expect(lastValue(onChange).sender_pool?.senders).toEqual([
      { sender_id: 'sender-hello', weight: 34 },
      { sender_id: 'sender-news', weight: 33 },
      { sender_id: 'sender-ops', weight: 33 }
    ])
  })

  it('removes a sender with its remove button, named after the sender', async () => {
    const onChange = renderControl({
      sender_pool: {
        mode: 'random',
        senders: [
          { sender_id: 'sender-hello', weight: 34 },
          { sender_id: 'sender-news', weight: 33 },
          { sender_id: 'sender-ops', weight: 33 }
        ]
      }
    })

    await userEvent.click(screen.getByRole('button', { name: `Remove ${NEWS} from the pool` }))

    expect(lastValue(onChange).sender_pool).toEqual({
      mode: 'random',
      senders: [
        { sender_id: 'sender-hello', weight: 50 },
        { sender_id: 'sender-ops', weight: 50 }
      ]
    })
    expect(screen.queryByText(NEWS)).not.toBeInTheDocument()
  })

  it('shows the weights as percents and takes a typed weight', async () => {
    const onChange = renderControl(twoSenders)

    await setWeight(HELLO, 40)

    expect(lastValue(onChange).sender_pool?.senders[0]).toEqual({
      sender_id: 'sender-hello',
      weight: 40
    })
    expect(weights()).toEqual(['40%', '50%'])
  })

  it('shows nothing odd in a weight box the user clears, and reports a whole number', async () => {
    const onChange = renderControl(twoSenders)

    const input = weightInput(HELLO)
    await userEvent.clear(input)

    expect((input as HTMLInputElement).value).not.toMatch(/undefined|NaN|null/)
    for (const [value] of onChange.mock.calls as [SenderSelection][]) {
      for (const member of value.sender_pool?.senders ?? []) {
        expect(Number.isInteger(member.weight), String(member.weight)).toBe(true)
      }
    }
  })

  it('shows "Total: 100%" in grey while the weights add up to 100', () => {
    renderControl(twoSenders)

    const total = screen.getByText('Total: 100%')
    expect(total).toHaveClass('text-gray-600')
    expect(screen.queryByRole('alert')).not.toBeInTheDocument()
  })

  it('turns the total into an error message the moment it is not 100, and back when it is', async () => {
    renderControl(twoSenders)

    await setWeight(HELLO, 40)

    const alert = screen.getByRole('alert')
    expect(alert).toHaveTextContent('Total: 90%. The weights must add up to 100%.')
    expect(screen.queryByText('Total: 100%')).not.toBeInTheDocument()

    await setWeight(NEWS, 60)

    expect(screen.queryByRole('alert')).not.toBeInTheDocument()
    expect(screen.getByText('Total: 100%')).toHaveClass('text-gray-600')
  })

  it('has "Split evenly" as a link button that resets the weights, 34/33/33 for three senders', async () => {
    const onChange = renderControl({
      sender_pool: {
        mode: 'random',
        senders: [
          { sender_id: 'sender-hello', weight: 10 },
          { sender_id: 'sender-news', weight: 10 },
          { sender_id: 'sender-ops', weight: 10 }
        ]
      }
    })
    expect(screen.getByRole('alert')).toHaveTextContent('Total: 30%')

    const split = screen.getByRole('button', { name: 'Split evenly' })
    expect(split).toHaveClass('ant-btn-variant-link')
    await userEvent.click(split)

    expect(weights()).toEqual(['34%', '33%', '33%'])
    expect(lastValue(onChange).sender_pool?.senders.map((member) => member.weight)).toEqual([
      34, 33, 33
    ])
    expect(screen.getByText('Total: 100%')).toBeInTheDocument()
  })

  it('has nothing to split with fewer than two senders', async () => {
    renderControl({})

    await userEvent.click(choice('Sender pool'))
    expect(screen.queryByRole('button', { name: 'Split evenly' })).not.toBeInTheDocument()

    await addToPool(HELLO)
    expect(screen.queryByRole('button', { name: 'Split evenly' })).not.toBeInTheDocument()
  })

  it('asks for a second sender while the pool has fewer than two, without calling it an error', async () => {
    renderControl({})

    await userEvent.click(choice('Sender pool'))
    expect(screen.getByText('A sender pool needs at least 2 senders')).toBeInTheDocument()
    expect(screen.queryByRole('alert')).not.toBeInTheDocument()

    await addToPool(HELLO)
    expect(screen.getByText('A sender pool needs at least 2 senders')).toBeInTheDocument()

    await addToPool(NEWS)
    expect(screen.queryByText('A sender pool needs at least 2 senders')).not.toBeInTheDocument()
  })

  it('says so when a stored pool lists a weight that is not a whole number from 1 to 100', () => {
    renderControl({
      sender_pool: {
        mode: 'random',
        senders: [
          { sender_id: 'sender-hello', weight: 0 },
          { sender_id: 'sender-news', weight: 100 }
        ]
      }
    })

    expect(screen.getByText('Each weight must be a whole number from 1 to 100')).toBeInTheDocument()
  })

  it('shows the id of a sender no integration has any more', () => {
    renderControl({
      sender_pool: {
        mode: 'random',
        senders: [
          { sender_id: 'sender-gone', weight: 50 },
          { sender_id: 'sender-news', weight: 50 }
        ]
      }
    })

    expect(screen.getByText('sender-gone')).toBeInTheDocument()
  })
})

describe('SenderControl pool mode', () => {
  const modeHelp = {
    sequential: 'Sequential - takes turns in proportion to the weights',
    random: 'Random - picks at random in proportion to the weights',
    sticky:
      'Sticky per player - each player always gets the same sender; best for reputation'
  }
  const pool = (mode: 'sequential' | 'random' | 'sticky') => ({
    sender_pool: {
      mode,
      senders: [
        { sender_id: 'sender-hello', weight: 50 },
        { sender_id: 'sender-news', weight: 50 }
      ]
    }
  })

  it.each([
    ['sequential', 'Sequential'],
    ['random', 'Random'],
    ['sticky', 'Sticky per player']
  ] as const)('shows the one-line help of the %s mode under the select', (mode, short) => {
    renderControl(pool(mode))

    const select = screen.getByRole('combobox', { name: 'Pool mode' }).closest('.ant-select')
    expect(within(select as HTMLElement).getByText(short)).toBeInTheDocument()
    expect(screen.getByText(modeHelp[mode], { selector: 'div.text-xs' })).toBeInTheDocument()
  })

  it('lists the three modes with their help, and changes the mode of the pool', async () => {
    const onChange = renderControl(pool('sequential'))

    await userEvent.click(screen.getByRole('combobox', { name: 'Pool mode' }))
    await waitFor(() => expect(optionContents().length).toBeGreaterThan(0))
    expect(optionContents().map((option) => option.textContent)).toEqual([
      modeHelp.sequential,
      modeHelp.random,
      modeHelp.sticky
    ])
    await userEvent.click(optionContents()[2])

    expect(lastValue(onChange).sender_pool?.mode).toBe('sticky')
    expect(lastValue(onChange).sender_pool?.senders).toHaveLength(2)
    expect(screen.getByText(modeHelp.sticky, { selector: 'div.text-xs' })).toBeInTheDocument()
  })
})

describe('who each sender of a pool sends to', () => {
  const twoSenders = (
    hello: Partial<SenderPoolMember> = {},
    news: Partial<SenderPoolMember> = {}
  ): SenderSelection => ({
    sender_pool: {
      mode: 'sequential',
      senders: [
        { sender_id: 'sender-hello', weight: 50, ...hello },
        { sender_id: 'sender-news', weight: 50, ...news }
      ]
    }
  })
  const select = (label: string) =>
    screen.getByRole('combobox', { name: `Providers ${label} sends to` }).closest('.ant-select')

  it('offers the choice only where the server takes it', () => {
    renderControl(twoSenders())
    expect(screen.queryByRole('combobox', { name: /^Providers/ })).not.toBeInTheDocument()
    expect(screen.queryByText(/Microsoft/)).not.toBeInTheDocument()
  })

  it('starts at all providers and stores one list for the sender picked, not the others', async () => {
    const onChange = renderControl(twoSenders(), true)
    expect(select(HELLO)).toHaveTextContent('All providers')
    expect(screen.getByText('Microsoft means Outlook, Hotmail, Live and MSN addresses.')).toBeInTheDocument()

    await pick(`Providers ${HELLO} sends to`, 'Only Microsoft')

    expect(lastValue(onChange)).toEqual(twoSenders({ only_groups: ['microsoft'] }))
    expect(select(HELLO)).toHaveTextContent('Only Microsoft')
    expect(screen.queryByTestId('pool-no-microsoft')).not.toBeInTheDocument()
  })

  it('warns, and still lets the pool be saved, when no sender is left for Microsoft addresses', async () => {
    const onChange = renderControl(twoSenders({ except_groups: ['microsoft'] }), true)
    expect(screen.queryByTestId('pool-no-microsoft')).not.toBeInTheDocument()

    await pick(`Providers ${NEWS} sends to`, 'Not Microsoft')

    expect(screen.getByTestId('pool-no-microsoft')).toHaveTextContent(
      'No sender here is set for Microsoft addresses, so all of them will send to those people.'
    )
    expect(lastValue(onChange)).toEqual(
      twoSenders({ except_groups: ['microsoft'] }, { except_groups: ['microsoft'] })
    )
  })

  it('names a choice made through the API as it is, and keeps it when a weight changes', async () => {
    const onChange = renderControl(twoSenders({ only_groups: ['gmail', 'yahoo'] }), true)
    expect(select(HELLO)).toHaveTextContent('Only Gmail, Yahoo')

    const weight = screen.getByRole('spinbutton', { name: `Weight of ${HELLO}` })
    await userEvent.clear(weight)
    await userEvent.type(weight, '40')

    expect(lastValue(onChange).sender_pool?.senders[0]).toEqual({
      sender_id: 'sender-hello',
      weight: 40,
      only_groups: ['gmail', 'yahoo']
    })
  })
})
