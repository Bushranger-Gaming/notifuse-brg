import { useEffect, useRef } from 'react'
import { Button, Modal } from 'antd'
import { useLingui } from '@lingui/react/macro'
import { plural } from '@lingui/core/macro'
import { joinNames, useProviderName } from '../import_validation/job/labels'
import type { Provider } from './providerChoices'
import { waitingAt, type Waiting } from './useWaitingPeople'

/** What can take the focus inside the question: its buttons that are not disabled. */
const FOCUSABLE = 'button:not([disabled]), [href], input:not([disabled]), [tabindex]:not([tabindex="-1"])'

/**
 * Tab and Shift+Tab walk round inside the question and never leave it for the page behind. Written here because the
 * trap of the modal does not hold when the question opens over a drawer: the first Tab left it in a real browser.
 */
function keepFocusInside(event: KeyboardEvent, dialog: HTMLElement | null | undefined) {
  if (event.key !== 'Tab' || !dialog) return
  const inside = Array.from(dialog.querySelectorAll<HTMLElement>(FOCUSABLE))
  const first = inside[0]
  const last = inside[inside.length - 1]
  if (!first || !last) return
  const active = document.activeElement
  const onTheEdge = event.shiftKey ? active === first : active === last
  if (onTheEdge || !inside.includes(active as HTMLElement)) {
    event.preventDefault()
    ;(event.shiftKey ? last : first).focus()
  }
}

interface ProviderOffQuestionProps {
  /** The providers whose people would be added: Off newly chosen, and somebody waiting or the number not known. */
  providers: Provider[]
  waiting: Waiting
  /** Nothing is saved; the form stays as it is. */
  onCancel: () => void
  /** Save with Off as chosen. */
  onSwitchOff: () => void
  /** Save with Pause for these providers instead. */
  onPause: () => void
}

/**
 * The question Save asks when Off is newly chosen and people are waiting (or how many is not known): what happens to
 * them, and Pause as the way to stop asking without adding anybody. While the number loads, Switch off waits. Both
 * providers Off: one question that names both, each with its own number. Focus is trapped while it is open and goes
 * back to the button that opened it.
 */
export function ProviderOffQuestion({ providers, waiting, onCancel, onSwitchOff, onPause }: ProviderOffQuestionProps) {
  const { t, i18n } = useLingui()
  const nameOf = useProviderName()
  const names = joinNames(providers.map(nameOf), i18n.locale)
  const several = providers.length > 1
  // Yahoo is never asked, so for it (and for both at once) the way out is said without "asking".
  const waitInstead = t`If they should wait instead, pause ${names}. Then everybody waits and nobody is added.`

  // Focus goes back to what had it when the question opened (the Save button), however the question is answered.
  const opener = useRef(document.activeElement)
  useEffect(() => () => (opener.current as HTMLElement | null)?.focus?.(), [])
  // Tab stays inside the question: the listener is on the document, since the focus starts on the dialog itself.
  const content = useRef<HTMLDivElement>(null)
  useEffect(() => {
    const onKeyDown = (event: KeyboardEvent) => keepFocusInside(event, content.current?.closest<HTMLElement>('.ant-modal'))
    document.addEventListener('keydown', onKeyDown, true)
    return () => document.removeEventListener('keydown', onKeyDown, true)
  }, [])

  return (
    <Modal
      open
      title={t`Switch ${names} off?`}
      onCancel={onCancel}
      width={480}
      centered
      closable={false}
      modalRender={(dialog) => <div ref={content}>{dialog}</div>}
      destroyOnHidden
      footer={
        // The same order for the keyboard everywhere; on a narrow screen Pause instead stands on top and Cancel last.
        <div className="flex flex-col-reverse gap-2 min-[520px]:flex-row min-[520px]:justify-end [&_.ant-btn]:!ms-0">
          <Button onClick={onCancel}>{t`Cancel`}</Button>
          <Button danger disabled={waiting.kind === 'loading'} onClick={onSwitchOff}>
            {t`Switch ${names} off`}
          </Button>
          <Button type="primary" onClick={onPause}>
            {t`Pause instead`}
          </Button>
        </div>
      }
    >
      <div className="flex flex-col gap-3 text-sm leading-[22px] text-[#4b5563]" data-testid="providers-question">
        {providers.map((provider) => {
          const name = nameOf(provider)
          const people = waitingAt(waiting, provider)
          return (
            <div key={provider} className="flex flex-col gap-3">
              {several ? <p className="!m-0 font-medium text-[#1e1e1e]">{name}</p> : null}
              <p className="!m-0">
                {waiting.kind === 'loading'
                  ? t`Counting the waiting people…`
                  : people === null
                    ? t`We couldn't read how many people are waiting. All of them are added without a check, starting about five minutes after you switch it off. People in a paused upload are added once you resume it. Nobody is checked later, so emails to some of them can bounce.`
                    : t`${plural(people, {
                        one: '# waiting person is added without a check, starting about five minutes after you switch it off. People in a paused upload are added once you resume it. Nobody is checked later, so an email to this person can bounce.',
                        other: '# waiting people are added without a check, starting about five minutes after you switch it off. People in a paused upload are added once you resume it. Nobody is checked later, so emails to some of them can bounce.'
                      })}`}
              </p>
              {several ? null : (
                <p className="!m-0">
                  {provider === 'microsoft'
                    ? t`If you only want to stop asking ${name}, pause it. Then everybody waits and nobody is added.`
                    : waitInstead}
                </p>
              )}
              <p className="!m-0">
                {provider === 'yahoo'
                  ? t`Set back to Pause within five minutes, and the people still waiting are not added.`
                  : t`Set back to Check within five minutes, and the people still waiting are checked after all.`}
              </p>
            </div>
          )
        })}
        {several ? <p className="!m-0">{waitInstead}</p> : null}
      </div>
    </Modal>
  )
}
