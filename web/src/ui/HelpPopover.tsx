import type { ReactNode } from 'react'
import { useT } from '../i18n/I18nProvider.tsx'
import { shellMessages } from '../i18n/shell.ts'
import './HelpPopover.css'
import { Popover } from './Popover.tsx'

export interface Shortcut {
  keys: readonly string[]
  label: string
}

// «?» at the end of a filter bar: what the page does and its keyboard shortcuts. The page's "?"
// key opens it too (controlled through open/onOpenChange).
export function HelpPopover({
  title,
  children,
  shortcuts,
  open,
  onOpenChange,
  testId,
}: {
  title: string
  children: ReactNode
  shortcuts?: readonly Shortcut[]
  open?: boolean
  onOpenChange?: (open: boolean) => void
  testId?: string
}) {
  const t = useT(shellMessages)
  return (
    <Popover
      label={t('ui.help.label')}
      sheetHead={false}
      align="end"
      panelClassName={'ui-help-popover-panel'}
      {...(open !== undefined ? { open } : {})}
      {...(onOpenChange ? { onOpenChange } : {})}
      trigger={(p) => (
        <button
          {...p}
          type="button"
          className="btn icon ghost"
          aria-label={t('ui.help.label')}
          title={t('ui.help.label')}
          data-testid={testId}
        >
          ?
        </button>
      )}
    >
      <h2 className="ui-help-popover-title">{title}</h2>
      <div className="ui-help-popover-text">{children}</div>
      {shortcuts && shortcuts.length > 0 && (
        <>
          <h3 className="ui-help-popover-sub">{t('ui.help.shortcuts')}</h3>
          <dl className="ui-help-popover-keys">
            {shortcuts.map((sc) => (
              <div key={sc.label} className={`kv ui-help-popover-key`}>
                <dt>{sc.label}</dt>
                <dd>
                  {sc.keys.map((k, i) => (
                    <span key={k}>
                      {i > 0 && ' '}
                      <kbd>{k}</kbd>
                    </span>
                  ))}
                </dd>
              </div>
            ))}
          </dl>
        </>
      )}
    </Popover>
  )
}
