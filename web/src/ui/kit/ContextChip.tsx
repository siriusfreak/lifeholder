import type { ReactNode } from 'react'
import { Button } from 'react-aria-components'
import { useT } from '../../i18n/I18nProvider.tsx'
import { Icon } from '../icons.tsx'
import { kitMessages } from './messages.ts'
import './ContextChip.css'

// A piece of context the person can take away (agents/agent-panel.html «3 транзакции ×»): what
// the assistant will be told about the page. Without onRemove it is fixed.
export function ContextChip({
  label,
  icon,
  onRemove,
}: {
  label: string
  icon?: ReactNode
  onRemove?: () => void
}) {
  const t = useT(kitMessages)
  return (
    <span className="kit-context-chip">
      {icon && (
        <span className="kit-context-chip-icon" aria-hidden="true">
          {icon}
        </span>
      )}
      <span className="kit-context-chip-label">{label}</span>
      {onRemove && (
        <Button
          className="kit-context-chip-remove"
          aria-label={t('kit.remove', { label })}
          onPress={onRemove}
        >
          <Icon name="x" size={12} />
        </Button>
      )}
    </span>
  )
}
