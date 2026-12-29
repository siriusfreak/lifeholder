import type { TFunction } from '../../i18n/I18nProvider.tsx'
import type { MessageKey } from '../../i18n/messages.ts'
import type { StatusTone } from '../../ui/kit/Chip.tsx'
import { messages } from './i18n.ts'
import { className, type OutcomeName, type RedactionClass } from './queries.ts'

export type T = TFunction<MessageKey<typeof messages>>

// taskLabel names a task in the reader's language; an unknown task id shows as it is.
export function taskLabel(t: T, task: string): string {
  const key = `task.${task}`
  return key in messages.ru ? t(key as MessageKey<typeof messages>) : task
}

export function classLabel(t: T, c: RedactionClass): string {
  return t(`class.${className(c)}`)
}

export const OUTCOME_TONE: Record<OutcomeName, StatusTone> = {
  ok: 'ok',
  error: 'danger',
  refused: 'warn',
}
