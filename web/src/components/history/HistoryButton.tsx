import { useRef, useState } from 'react'
import { useT } from '../../i18n/I18nProvider.tsx'
import type { ValueLabel } from './format.ts'
import { HistoryDrawer } from './HistoryDrawer.tsx'
import { historyMessages } from './i18n.ts'
import type { HistoryTable } from './queries.ts'

// HistoryButton is the one line a module's detail view adds for «История» (§9.55): a button that
// opens the record's HistoryDrawer over the view and gives focus back to itself on close.
export function HistoryButton({
  table,
  id,
  what,
  className = 'btn ghost sm',
  valueLabel,
}: {
  table: HistoryTable
  id: string
  what?: string | undefined
  className?: string
  // The module's names for its enum values (see HistoryDrawerProps.valueLabel).
  valueLabel?: ValueLabel | undefined
}) {
  const t = useT(historyMessages)
  const [open, setOpen] = useState(false)
  const ref = useRef<HTMLButtonElement>(null)
  return (
    <>
      <button
        ref={ref}
        type="button"
        className={className}
        data-testid={`history-open-${table}`}
        aria-haspopup="dialog"
        onClick={() => setOpen(true)}
      >
        {t('button')}
      </button>
      <HistoryDrawer
        table={table}
        id={open ? id : null}
        onClose={() => setOpen(false)}
        {...(what ? { what } : {})}
        valueLabel={valueLabel}
        returnFocusTo={() => ref.current}
      />
    </>
  )
}
