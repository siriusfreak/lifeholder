import type { ReactNode } from 'react'
import {
  Dialog as AriaDialog,
  Popover as AriaPopover,
  type PopoverProps as AriaPopoverProps,
  DialogTrigger as PopoverTrigger,
} from 'react-aria-components'
import './Popover.css'

export { PopoverTrigger }

type Placement = NonNullable<AriaPopoverProps['placement']>

// The floating panel of the kit, without a role of its own: Menu, Select, ComboBox and the date
// pickers put their listbox, menu or calendar in it. `trigger` makes it at least as wide as the
// field that opened it.
export function PopoverPanel({
  children,
  placement = 'bottom start',
  width,
  className,
}: {
  children: ReactNode
  placement?: Placement
  width?: 'trigger'
  className?: string
}) {
  return (
    <AriaPopover
      placement={placement}
      offset={6}
      className={className ? `kit-popover ${className}` : 'kit-popover'}
      data-width={width}
    >
      {children}
    </AriaPopover>
  )
}

export interface PopoverProps {
  // The dialog's accessible name (a popover has no visible title).
  label: string
  children: ReactNode | ((close: () => void) => ReactNode)
  placement?: Placement
  padding?: 'none'
  // Controlled; inside <PopoverTrigger> the trigger button opens it.
  isOpen?: boolean
  onOpenChange?: (open: boolean) => void
}

// A non-modal panel anchored to its trigger (help, a small form): focus moves in, Esc and a click
// outside close it, focus returns to the trigger. Use inside <PopoverTrigger> with a kit Button.
export function Popover({
  label,
  children,
  placement = 'bottom start',
  padding,
  isOpen,
  onOpenChange,
}: PopoverProps) {
  return (
    <AriaPopover
      placement={placement}
      offset={6}
      className="kit-popover"
      {...(isOpen === undefined ? {} : { isOpen })}
      {...(onOpenChange ? { onOpenChange } : {})}
    >
      <AriaDialog aria-label={label} className="kit-popover-dialog" data-padding={padding}>
        {({ close }) => (typeof children === 'function' ? children(close) : children)}
      </AriaDialog>
    </AriaPopover>
  )
}
