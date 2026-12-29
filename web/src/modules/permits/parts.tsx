import type { TFunction } from '../../i18n/I18nProvider.tsx'
import type { MessageKey } from '../../i18n/messages.ts'
import { StatusChip, type StatusTone } from '../../ui/kit/Chip.tsx'
import type { messages } from './i18n.ts'
import { DocState, type Document, RESIDENCE, stateName } from './queries.ts'

export type T = TFunction<MessageKey<typeof messages>>

const TONES: Partial<Record<DocState, StatusTone>> = {
  [DocState.VALID]: 'ok',
  [DocState.UNLIMITED]: 'ok',
  [DocState.EXPIRING]: 'warn',
  [DocState.EXPIRED]: 'danger',
  [DocState.PROPOSED]: 'agent',
}

// A document's state in words with its colour: valid, to renew, expired, found in a scan.
export function StateChip({ t, state }: { t: T; state: DocState }) {
  return (
    <span data-testid="permits-doc-state">
      <StatusChip tone={TONES[state] ?? 'neutral'}>{t(`state.${stateName(state)}`)}</StatusChip>
    </span>
  )
}

// untilText is how long a document is valid: a residence title's validity (or «бессрочно»), the
// card's own date when it differs, else the card's.
export function untilText(t: T, d: Document, date: (v: string) => string): string {
  if (RESIDENCE.has(d.kind)) {
    const parts: string[] = []
    if (d.unlimited) parts.push(t('state.unlimited'))
    else if (d.titleValidUntil) parts.push(date(d.titleValidUntil))
    if (d.expiresOn && (d.unlimited || d.expiresOn !== d.titleValidUntil))
      parts.push(t('doc.cardUntil', { date: date(d.expiresOn) }))
    return parts.join(' · ') || '—'
  }
  return d.expiresOn ? date(d.expiresOn) : '—'
}
