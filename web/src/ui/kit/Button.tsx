import type { ReactNode } from 'react'
import {
  Button as AriaButton,
  type ButtonProps as AriaButtonProps,
  Link as AriaLink,
  type LinkProps as AriaLinkProps,
  ToggleButton,
  type ToggleButtonProps,
} from 'react-aria-components'
import './Button.css'

export type ButtonVariant = 'default' | 'pri' | 'ghost' | 'danger' | 'danger-soft' | 'link'
export type ButtonSize = 'sm' | 'md'

interface Look {
  variant?: ButtonVariant
  size?: ButtonSize
  // Full width (phone sheets, decision footers).
  block?: boolean
  icon?: ReactNode
  children?: ReactNode
}

function content(icon: ReactNode, children: ReactNode) {
  return (
    <>
      {icon && <span aria-hidden="true">{icon}</span>}
      {children}
    </>
  )
}

export type ButtonProps = Omit<AriaButtonProps, 'className' | 'style' | 'children'> & Look

// The kit button (ds.css .btn): default, pri (the one main action), ghost, danger (solid, for the
// confirm of a destructive dialog), danger-soft (a destructive action among others), link; sm or
// md. onPress, not onClick: React Aria unifies mouse, touch and keyboard and keeps focus right.
export function Button({
  variant = 'default',
  size = 'md',
  block,
  icon,
  children,
  type = 'button',
  ...rest
}: ButtonProps) {
  return (
    <AriaButton
      {...rest}
      type={type}
      className="kit-button"
      data-variant={variant}
      data-size={size}
      data-block={block ? '' : undefined}
    >
      {content(icon, children)}
    </AriaButton>
  )
}

export type ButtonLinkProps = Omit<AriaLinkProps, 'className' | 'style' | 'children'> & Look

// A link that looks like a button (navigation, not an action): «Открыть», «Все транзакции».
export function ButtonLink({
  variant = 'default',
  size = 'md',
  block,
  icon,
  children,
  ...rest
}: ButtonLinkProps) {
  return (
    <AriaLink
      {...rest}
      className="kit-button"
      data-variant={variant}
      data-size={size}
      data-block={block ? '' : undefined}
    >
      {content(icon, children)}
    </AriaLink>
  )
}

export type IconButtonVariant = 'ghost' | 'filled' | 'pri'

export type IconButtonProps = Omit<
  AriaButtonProps,
  'className' | 'style' | 'children' | 'aria-label'
> & {
  // Required: an icon has no text, so the label is its accessible name.
  label: string
  icon: ReactNode
  variant?: IconButtonVariant
  size?: ButtonSize
  children?: ReactNode
}

// A square icon-only button (ds.css .icon-btn); round 44px on touch.
export function IconButton({
  label,
  icon,
  variant = 'ghost',
  size = 'md',
  children,
  type = 'button',
  ...rest
}: IconButtonProps) {
  return (
    <AriaButton
      {...rest}
      type={type}
      aria-label={label}
      className="kit-button-icon-button"
      data-variant={variant}
      data-size={size}
    >
      <span aria-hidden="true">{icon}</span>
      {children}
    </AriaButton>
  )
}

export type IconToggleProps = Omit<
  ToggleButtonProps,
  'className' | 'style' | 'children' | 'aria-label'
> & {
  label: string
  icon: ReactNode
  size?: ButtonSize
}

// An icon button that stays on (aria-pressed): «Скрыть суммы», a pinned filter.
export function IconToggle({ label, icon, size = 'md', ...rest }: IconToggleProps) {
  return (
    <ToggleButton {...rest} aria-label={label} className="kit-button-icon-button" data-size={size}>
      <span aria-hidden="true">{icon}</span>
    </ToggleButton>
  )
}
