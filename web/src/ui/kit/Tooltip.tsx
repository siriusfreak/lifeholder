import type { ReactElement, ReactNode } from 'react'
import { Tooltip as AriaTooltip, TooltipTrigger } from 'react-aria-components'
import './Tooltip.css'

export interface TooltipProps {
  content: ReactNode
  // A kit Button / IconButton (or another React Aria focusable): the tooltip shows on hover after
  // a short delay and at once on keyboard focus, Esc hides it. It describes the trigger and never
  // holds the only copy of something the person needs: touch has no hover.
  children: ReactElement
  placement?: 'top' | 'bottom' | 'start' | 'end'
  delay?: number
}

export function Tooltip({ content, children, placement = 'top', delay = 600 }: TooltipProps) {
  return (
    <TooltipTrigger delay={delay} closeDelay={200}>
      {children}
      <AriaTooltip placement={placement} offset={6} className="kit-tooltip">
        {content}
      </AriaTooltip>
    </TooltipTrigger>
  )
}
