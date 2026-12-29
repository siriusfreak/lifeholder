import {
  type KeyboardEvent,
  type ReactNode,
  type Ref,
  useEffect,
  useId,
  useMemo,
  useRef,
  useState,
} from 'react'
import { Dialog as AriaDialog, Modal, ModalOverlay } from 'react-aria-components'
import { Icon } from '../icons.tsx'
import './CommandPalette.css'

export interface PaletteItem {
  id: string
  title: ReactNode
  subtitle?: ReactNode
  // A 28px tile (ds.css .pal-ico) or a bare icon.
  icon?: ReactNode
  tone?: 'agent' | 'private'
  // Chips, amounts and shortcut caps at the right end.
  end?: ReactNode
  // The «Спросить агента» rows, set a little apart.
  ask?: boolean
}

export interface PaletteSection {
  id: string
  title?: string
  items: readonly PaletteItem[]
}

export interface CommandPaletteProps {
  // The dialog's name («Командная палитра», «Спросить агента»).
  label: string
  isOpen: boolean
  onOpenChange: (open: boolean) => void
  value: string
  onValueChange: (value: string) => void
  inputLabel: string
  placeholder?: string
  // Left of the field, after the search icon (the «Агент» chip in agent mode).
  prefix?: ReactNode
  // A row under the field (the context chips of agent mode).
  below?: ReactNode
  sections: readonly PaletteSection[]
  // Enter or a click on an option; alt is ⌘/Ctrl+Enter (ask the agent about it).
  onAction: (item: PaletteItem, opts: { alt: boolean }) => void
  // Keys the field handles before the list (Backspace on an empty field leaves agent mode).
  onInputKeyDown?: (e: KeyboardEvent<HTMLInputElement>) => void
  // Under the list: loading, empty and coverage notes.
  status?: ReactNode
  footer?: ReactNode
  // The field, for a caller that takes the focus back to it (after removing a context chip).
  inputRef?: Ref<HTMLInputElement>
}

const markModal = (el: HTMLElement | null) => el?.setAttribute('aria-modal', 'true')

// The ⌘K palette (ds.css .pal on .dialog-layer): a modal dialog with one field and a list of
// grouped options under it. The field keeps the focus; ↑↓ move the active option
// (aria-activedescendant), Enter runs it, ⌘Enter its alternative, Esc and the scrim close the
// dialog and focus returns to what opened it. Options are role=option in role=group sections of
// one listbox, so a screen reader hears «Записи, Netflix Standard, 1 из 4».
export function CommandPalette({
  label,
  isOpen,
  onOpenChange,
  value,
  onValueChange,
  inputLabel,
  placeholder,
  prefix,
  below,
  sections,
  onAction,
  onInputKeyDown,
  status,
  footer,
  inputRef,
}: CommandPaletteProps) {
  const id = useId()
  const flat = useMemo(() => sections.flatMap((s) => s.items), [sections])
  const signature = flat.map((i) => i.id).join('\n')
  const [active, setActive] = useState(0)
  const list = useRef<HTMLDivElement>(null)

  // A new list starts at its first option.
  // biome-ignore lint/correctness/useExhaustiveDependencies: keyed on the option ids only
  useEffect(() => setActive(0), [signature])

  const current = flat[Math.min(active, flat.length - 1)]
  const optionId = (item: PaletteItem) => `${id}-${item.id}`

  useEffect(() => {
    if (!current) return
    const el = list.current?.querySelector<HTMLElement>(`[data-key="${CSS.escape(current.id)}"]`)
    el?.scrollIntoView?.({ block: 'nearest' })
  }, [current])

  function onKey(e: KeyboardEvent<HTMLInputElement>) {
    onInputKeyDown?.(e)
    if (e.defaultPrevented) return
    if (e.key === 'ArrowDown' && flat.length > 0) {
      e.preventDefault()
      setActive((a) => (a + 1) % flat.length)
    } else if (e.key === 'ArrowUp' && flat.length > 0) {
      e.preventDefault()
      setActive((a) => (a - 1 + flat.length) % flat.length)
    } else if (e.key === 'Enter' && !e.nativeEvent.isComposing && current) {
      e.preventDefault()
      onAction(current, { alt: e.metaKey || e.ctrlKey })
    }
  }

  return (
    <ModalOverlay
      isOpen={isOpen}
      onOpenChange={onOpenChange}
      isDismissable
      className="kit-command-palette-overlay"
    >
      <Modal className="kit-command-palette-modal">
        <AriaDialog ref={markModal} aria-label={label} className="kit-command-palette">
          <div className="kit-command-palette-input">
            <Icon name="search" size={18} />
            {prefix}
            <input
              ref={inputRef}
              // biome-ignore lint/a11y/noAutofocus: the palette exists to be typed into
              autoFocus
              role="combobox"
              aria-label={inputLabel}
              aria-expanded={flat.length > 0}
              aria-controls={`${id}-list`}
              aria-autocomplete="list"
              aria-activedescendant={current ? optionId(current) : undefined}
              placeholder={placeholder}
              value={value}
              onChange={(e) => onValueChange(e.target.value)}
              onKeyDown={onKey}
              autoComplete="off"
              spellCheck={false}
            />
          </div>
          {below && <div className="kit-command-palette-below">{below}</div>}
          <div
            ref={list}
            id={`${id}-list`}
            role="listbox"
            aria-label={label}
            className="kit-command-palette-list"
          >
            {sections.map((s) =>
              s.items.length === 0 ? null : (
                // biome-ignore lint/a11y/useSemanticElements: a group of options inside the listbox
                <div key={s.id} role="group" aria-label={s.title ?? label}>
                  {s.title && (
                    <div className="kit-command-palette-section" aria-hidden="true">
                      {s.title}
                    </div>
                  )}
                  {s.items.map((item) => {
                    const on = item === current
                    return (
                      // biome-ignore lint/a11y/useKeyWithClickEvents: ↑↓ and Enter are handled by the field for the whole list
                      <div
                        key={item.id}
                        id={optionId(item)}
                        data-key={item.id}
                        role="option"
                        tabIndex={-1}
                        aria-selected={on}
                        aria-labelledby={`${optionId(item)}-t`}
                        {...(item.subtitle ? { 'aria-describedby': `${optionId(item)}-s` } : {})}
                        className="kit-command-palette-item"
                        data-ask={item.ask ? '' : undefined}
                        onMouseMove={() => {
                          if (!on) setActive(flat.indexOf(item))
                        }}
                        onClick={(e) => onAction(item, { alt: e.metaKey || e.ctrlKey })}
                      >
                        {item.icon && (
                          <span className="kit-command-palette-icon" data-tone={item.tone}>
                            {item.icon}
                          </span>
                        )}
                        <span className="kit-command-palette-body">
                          <span id={`${optionId(item)}-t`} className="kit-command-palette-title">
                            {item.title}
                          </span>
                          {item.subtitle && (
                            <span
                              id={`${optionId(item)}-s`}
                              className="kit-command-palette-subtitle"
                            >
                              {item.subtitle}
                            </span>
                          )}
                        </span>
                        {item.end && <span className="kit-command-palette-end">{item.end}</span>}
                      </div>
                    )
                  })}
                </div>
              ),
            )}
            {status && <div className="kit-command-palette-status">{status}</div>}
          </div>
          {footer && <div className="kit-command-palette-foot">{footer}</div>}
        </AriaDialog>
      </Modal>
    </ModalOverlay>
  )
}
