import type { ReactNode } from 'react'
import { CircleX, Info, TriangleAlert } from 'lucide-react'

export type NoticeTone = 'warn' | 'error' | 'info'

const TONES: Record<NoticeTone, { box: string; icon: string }> = {
  warn: { box: 'bg-[#fffbe6] border-[#ffe58f]', icon: 'text-[#faad14]' },
  error: { box: 'bg-[#fff1f0] border-[#ffa39e]', icon: 'text-[#ff4d4f]' },
  info: { box: 'bg-[#e6f4ff] border-[#91caff]', icon: 'text-[#1677ff]' }
}

interface NoticeProps {
  tone: NoticeTone
  title: ReactNode
  children?: ReactNode
  /** Buttons or links that belong to the message, kept under its text. */
  actions?: ReactNode
  /** False for a message drawn without the icon of its tone. */
  icon?: boolean
  'data-testid'?: string
}

/**
 * A message in the page: a title, a line saying what to do, and the buttons for it. An error is
 * announced at once, the rest are read in their turn.
 */
export function Notice({ tone, title, children, actions, icon: withIcon = true, ...rest }: NoticeProps) {
  const { box, icon } = TONES[tone]
  const Icon = tone === 'error' ? CircleX : tone === 'warn' ? TriangleAlert : Info
  return (
    <div
      role={tone === 'error' ? 'alert' : 'status'}
      data-testid={rest['data-testid']}
      className={`flex w-full items-start gap-2 rounded-md border border-solid ${withIcon ? 'px-3 py-2' : 'p-3'} ${box}`}
    >
      {withIcon ? <Icon aria-hidden size={16} strokeWidth={2} className={`mt-[3px] shrink-0 ${icon}`} /> : null}
      <div className="flex min-w-0 flex-1 flex-col gap-0.5">
        <p className="!m-0 text-sm font-medium leading-[22px] text-[#1e1e1e]">{title}</p>
        {children ? (
          <div className="text-xs leading-[18px] text-[#4b5563]">{children}</div>
        ) : null}
        {actions ? <div className="mt-2 flex flex-wrap items-center gap-2">{actions}</div> : null}
      </div>
    </div>
  )
}
