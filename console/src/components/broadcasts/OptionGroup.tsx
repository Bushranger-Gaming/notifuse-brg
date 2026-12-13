import type { ReactNode, RefObject } from 'react'

const TITLE_CLASS = 'text-xs mb-4 font-bold border-b border-solid pb-2 border-gray-400 text-gray-900'

/** A part of the broadcast page: its title, then its fields. */
export function PageSection({ title, children }: { title: string; children: ReactNode }) {
  return (
    <section className="mt-8">
      <div className={TITLE_CLASS}>{title}</div>
      {children}
    </section>
  )
}

/** A group inside "More options". `groupRef` lets the page scroll to it. */
export function OptionGroup({
  title,
  groupRef,
  children
}: {
  title: string
  groupRef?: RefObject<HTMLDivElement>
  children: ReactNode
}) {
  return (
    <div ref={groupRef} className="mb-8 last:mb-0">
      <div className={TITLE_CLASS}>{title}</div>
      {children}
    </div>
  )
}
