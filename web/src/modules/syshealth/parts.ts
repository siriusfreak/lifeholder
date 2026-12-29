import type { TFunction } from '../../i18n/I18nProvider.tsx'
import type { MessageKey } from '../../i18n/messages.ts'
import type { IconName } from '../../ui/icons.tsx'
import type { StatusTone } from '../../ui/kit/Chip.tsx'
import type { messages } from './i18n.ts'
import { errorKind } from './labels.ts'
import { type Source, type SourceName, type StatusName, sourceName, statusName } from './queries.ts'

// The page's shared pieces: the message function, the state tones and icons, and what to do
// about a source.

export type T = TFunction<MessageKey<typeof messages>>

export const STATUS_TONE: Record<StatusName, StatusTone> = {
  ok: 'ok',
  failing: 'danger',
  stale: 'warn',
  idle: 'neutral',
}

const ICON: Record<SourceName, IconName> = {
  gmail: 'mail',
  drive: 'folder',
  calendar: 'calendar',
  bank: 'card',
  ibkr: 'trend',
  dhl: 'box',
  embeddings: 'search',
  ecb: 'percent',
  llm: 'spark',
  jobs: 'clock',
}
export const sourceIcon = (n: SourceName) => ICON[n]

// The connections a person manages in Settings: there a failing one is reconnected or renewed.
const IN_SETTINGS: ReadonlySet<SourceName> = new Set(['gmail', 'drive', 'calendar', 'bank', 'ibkr'])

export type TodoKey =
  | 'todo.ok'
  | 'todo.idle'
  | 'todo.reconnect'
  | 'todo.bankAccess'
  | 'todo.calendarSetup'
  | 'todo.wait'
  | 'todo.retry'
  | 'todo.staleBank'
  | 'todo.stale'

// What the person can do about a source, from its state and the kind of its last error; settings:
// the fix is in the connection's Settings card.
export function todo(src: Source): { key: TodoKey; settings: boolean } {
  const name = sourceName(src.key)
  const inSettings = IN_SETTINGS.has(name)
  switch (statusName(src.status)) {
    case 'ok':
      return { key: 'todo.ok', settings: false }
    case 'idle':
      return { key: 'todo.idle', settings: false }
    case 'stale':
      return name === 'bank' && src.staleAccounts > 0
        ? { key: 'todo.staleBank', settings: true }
        : { key: 'todo.stale', settings: inSettings }
  }
  switch (errorKind(src.lastError)) {
    case 'auth':
      return { key: 'todo.reconnect', settings: inSettings }
    case 'account':
      return { key: 'todo.bankAccess', settings: inSettings }
    case 'calendarSetup':
      return { key: 'todo.calendarSetup', settings: inSettings }
    case 'timeout':
    case 'rateLimit':
    case 'network':
    case 'upstream':
      return { key: 'todo.wait', settings: false }
    default:
      return { key: 'todo.retry', settings: false }
  }
}
