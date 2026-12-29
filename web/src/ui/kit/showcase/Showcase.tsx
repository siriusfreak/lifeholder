import { type ReactNode, useId } from 'react'
import './Showcase.css'

// Layout for the kit's stories (*.stories.tsx): sections of variants with a small caption. Not
// part of the kit; the app never imports it.

export function Showcase({ children }: { children: ReactNode }) {
  return <div className="kit-showcase-stack">{children}</div>
}

export function Variant({
  title,
  children,
  layout = 'row',
  align,
}: {
  title: string
  children: ReactNode
  // row: side by side, wrapping; grid: equal columns (fields, cards); stack: one per line.
  layout?: 'row' | 'grid' | 'stack'
  align?: 'start'
}) {
  const id = useId()
  const cls =
    layout === 'grid'
      ? 'kit-showcase-grid'
      : layout === 'stack'
        ? 'kit-showcase-stack'
        : 'kit-showcase-row'
  return (
    <section className="kit-showcase-group" aria-labelledby={id}>
      <p id={id} className="kit-showcase-title">
        {title}
      </p>
      <div className={cls} data-align={align}>
        {children}
      </div>
    </section>
  )
}
