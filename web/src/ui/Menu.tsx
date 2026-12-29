import type { KeyboardEvent, ReactNode } from 'react'
import { Link, type To } from 'react-router'
import './Menu.css'
import { Popover } from './Popover.tsx'

export interface MenuItem {
  id: string
  label: string
  hint?: string | undefined
  icon?: ReactNode
  disabled?: boolean
  disabledReason?: string | undefined
  onSelect?: () => void
  href?: To
  testId?: string
  // amber: something needs attention (a failed sync).
  tone?: 'amber'
}

function menuKeys(e: KeyboardEvent<HTMLDivElement>) {
  const items = [
    ...e.currentTarget.querySelectorAll<HTMLElement>('[role="menuitem"]:not([disabled])'),
  ]
  if (items.length === 0) return
  const i = items.indexOf(document.activeElement as HTMLElement)
  let j: number | null = null
  if (e.key === 'ArrowDown') j = i < 0 ? 0 : (i + 1) % items.length
  else if (e.key === 'ArrowUp') j = i <= 0 ? items.length - 1 : i - 1
  else if (e.key === 'Home') j = 0
  else if (e.key === 'End') j = items.length - 1
  else if (e.key.length === 1 && /\S/.test(e.key) && !e.metaKey && !e.ctrlKey) {
    // First-letter typeahead, starting after the current item.
    const k = e.key.toLocaleLowerCase()
    for (let n = 1; n <= items.length; n++) {
      const cand = items[(i + n) % items.length]
      if (cand?.textContent?.trim().toLocaleLowerCase().startsWith(k)) {
        j = (i + n) % items.length
        break
      }
    }
  }
  if (j !== null) {
    e.preventDefault()
    items[j]?.focus()
  }
}

// A button that opens a list of actions (role=menu). A page that is short of room may hide the
// text and keep the icon: its CSS targets .ui-menu-text (money.css does on phones).
export function Menu({
  label,
  buttonText,
  icon,
  items,
  header,
  testId,
  align = 'end',
}: {
  label: string
  buttonText?: string
  icon?: ReactNode
  items: readonly MenuItem[]
  header?: ReactNode
  testId?: string
  align?: 'start' | 'end'
}) {
  return (
    <Popover
      label={label}
      role="menu"
      align={align}
      initialFocus='[role="menuitem"]:not([disabled])'
      trigger={(p) => (
        <button
          {...p}
          type="button"
          className="btn ui-menu-button"
          aria-label={label}
          title={label}
          data-testid={testId}
        >
          {icon && <span aria-hidden="true">{icon}</span>}
          {buttonText && <span className="ui-menu-text">{buttonText}</span>}
          <span aria-hidden="true" className="ui-menu-caret">
            ▾
          </span>
        </button>
      )}
    >
      {(close) => (
        // biome-ignore lint/a11y/noStaticElementInteractions: arrow keys, Home/End and typeahead between the menu items.
        <div onKeyDown={menuKeys}>
          {header && (
            <div
              className="ui-menu-header"
              role="presentation"
              data-testid={testId && `${testId}-header`}
            >
              {header}
            </div>
          )}
          {items.map((it) => {
            const content = (
              <>
                {it.icon && (
                  <span aria-hidden="true" className="ui-menu-icon">
                    {it.icon}
                  </span>
                )}
                <span className="ui-menu-label">
                  {it.label}
                  {(it.disabled ? (it.disabledReason ?? it.hint) : it.hint) && (
                    <span className="ui-menu-hint">
                      {it.disabled ? (it.disabledReason ?? it.hint) : it.hint}
                    </span>
                  )}
                </span>
              </>
            )
            return it.href !== undefined && !it.disabled ? (
              <Link
                key={it.id}
                role="menuitem"
                className="ui-menu-item"
                data-tone={it.tone}
                to={it.href}
                data-testid={it.testId}
                onClick={() => {
                  it.onSelect?.()
                  close(false)
                }}
              >
                {content}
              </Link>
            ) : (
              <button
                key={it.id}
                type="button"
                role="menuitem"
                className="ui-menu-item"
                data-tone={it.tone}
                disabled={it.disabled}
                data-testid={it.testId}
                onClick={() => {
                  it.onSelect?.()
                  close()
                }}
              >
                {content}
              </button>
            )
          })}
        </div>
      )}
    </Popover>
  )
}
