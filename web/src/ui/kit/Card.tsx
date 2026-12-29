import { type ReactNode, useId } from 'react'
import './Card.css'

export interface CardProps {
  title?: ReactNode
  // The heading level in the page outline (h2 under the page title by default).
  level?: 2 | 3 | 4
  count?: number
  // Actions at the right of the head («Все», a menu).
  actions?: ReactNode
  footer?: ReactNode
  flat?: boolean
  // Lists and tables run to the card's edges.
  padding?: 'none'
  children?: ReactNode
}

// A surface with an optional head (title · count · actions), body and footer. With a title it is
// a region named by it.
export function Card({
  title,
  level = 2,
  count,
  actions,
  footer,
  flat,
  padding,
  children,
}: CardProps) {
  const id = useId()
  const H = `h${level}` as const
  return (
    <section
      className="kit-card"
      data-flat={flat ? '' : undefined}
      aria-labelledby={title ? id : undefined}
    >
      {(title || actions) && (
        <div className="kit-card-head">
          {title && (
            <H id={id} className="kit-card-title">
              {title}
            </H>
          )}
          {count !== undefined && <span className="kit-card-count">{count}</span>}
          {actions && <div className="kit-card-end">{actions}</div>}
        </div>
      )}
      {children !== undefined && (
        <div className="kit-card-body" data-padding={padding}>
          {children}
        </div>
      )}
      {footer && <div className="kit-card-foot">{footer}</div>}
    </section>
  )
}
