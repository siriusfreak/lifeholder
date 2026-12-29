import type { ReactNode } from 'react'
import {
  MenuItem as AriaMenuItem,
  type MenuItemProps as AriaMenuItemProps,
  MenuSection as AriaMenuSection,
  Header,
  Keyboard,
  Menu,
  type MenuProps,
  MenuTrigger,
  Separator,
} from 'react-aria-components'
import { Icon } from '../icons.tsx'
import { Button, type ButtonSize, type ButtonVariant, IconButton } from './Button.tsx'
import './Menu.css'
import { PopoverPanel } from './Popover.tsx'
import { defined } from './props.ts'

export interface MenuButtonProps<T extends object>
  extends Omit<MenuProps<T>, 'className' | 'style' | 'children'> {
  // The trigger's accessible name; also its text unless buttonText is given or it is icon-only.
  label: string
  buttonText?: string
  // Icon-only trigger (a row's «⋯»): an IconButton named by label.
  icon?: ReactNode
  iconOnly?: boolean
  variant?: ButtonVariant
  size?: ButtonSize
  placement?: 'bottom start' | 'bottom end' | 'top start' | 'top end'
  children: MenuProps<T>['children']
}

// A button that opens a list of actions (role=menu): arrow keys, Home/End, typeahead, Enter, Esc;
// focus goes to the first item and back to the button on close. Items are <MenuItem>s.
export function MenuButton<T extends object>({
  label,
  buttonText,
  icon,
  iconOnly,
  variant = 'default',
  size = 'md',
  placement = 'bottom end',
  children,
  ...menu
}: MenuButtonProps<T>) {
  return (
    <MenuTrigger>
      {iconOnly ? (
        <IconButton label={label} icon={icon ?? <Icon name="more" size={16} />} size={size} />
      ) : (
        <Button
          variant={variant}
          size={size}
          icon={icon}
          {...defined({ 'aria-label': buttonText ? label : undefined })}
        >
          {/* Its own element, so a crowded bar (the shell header beside a docked panel) can leave
              only the icon, the trigger still named by label. */}
          <span className="kit-menu-text">{buttonText ?? label}</span>
          <span className="kit-menu-caret" aria-hidden="true">
            <Icon name="chevronDown" size={14} />
          </span>
        </Button>
      )}
      <PopoverPanel placement={placement}>
        <Menu {...menu} className="kit-menu">
          {children}
        </Menu>
      </PopoverPanel>
    </MenuTrigger>
  )
}

export interface MenuItemProps extends Omit<AriaMenuItemProps, 'className' | 'style' | 'children'> {
  children: ReactNode
  icon?: ReactNode
  // A second line under the label, or why the item is disabled.
  hint?: string
  // Keyboard shortcut shown at the right («E», «⌘J»).
  shortcut?: string
  tone?: 'danger'
}

export function MenuItem({ children, icon, hint, shortcut, tone, ...rest }: MenuItemProps) {
  const textValue = rest.textValue ?? (typeof children === 'string' ? children : undefined)
  return (
    <AriaMenuItem
      {...rest}
      {...(textValue === undefined ? {} : { textValue })}
      className="kit-menu-item"
      data-tone={tone}
    >
      {({ isSelected, selectionMode }) => (
        <>
          {icon && (
            <span className="kit-menu-icon" aria-hidden="true">
              {icon}
            </span>
          )}
          <span className="kit-menu-text">
            <span>{children}</span>
            {hint && <span className="kit-menu-hint">{hint}</span>}
          </span>
          {shortcut && (
            <span className="kit-menu-end">
              <Keyboard className="kit-menu-kbd">{shortcut}</Keyboard>
            </span>
          )}
          {selectionMode !== 'none' && isSelected && (
            <span className="kit-menu-check" aria-hidden="true" />
          )}
        </>
      )}
    </AriaMenuItem>
  )
}

export function MenuSeparator() {
  return <Separator className="kit-menu-separator" />
}

export function MenuSection({ title, children }: { title?: string; children: ReactNode }) {
  return (
    <AriaMenuSection>
      {title && <Header className="kit-menu-section-title">{title}</Header>}
      {children}
    </AriaMenuSection>
  )
}
