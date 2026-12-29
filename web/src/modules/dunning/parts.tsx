import { type Finding, type Letter, Stage } from '../../gen/lifeholder/dunning/v1/dunning_pb.ts'
import type { TFunction, useLocale } from '../../i18n/I18nProvider.tsx'
import type { MessageKey } from '../../i18n/messages.ts'
import { StatusChip, type StatusTone } from '../../ui/kit/Chip.tsx'
import type { messages } from './i18n.ts'
import {
  findingName,
  isCourt,
  LetterStatusOpen,
  settled,
  stageName,
  statusName,
} from './queries.ts'

export type T = TFunction<MessageKey<typeof messages>>
type Fmt = ReturnType<typeof useLocale>['fmt']

const MONEY_PARAMS = ['amount', 'charged', 'usual', 'max', 'simple', 'value', 'allowed', 'limit']
const DATE_PARAMS = ['date', 'deadline', 'end', 'claim_date', 'since']

// findingText words a finding in the UI language, its figures formatted for the locale. A settled
// letter's findings are a record, not a call to act: «paid before the letter» then says what
// happened instead of asking for a «bereits bezahlt» reply.
export function findingText(t: T, fmt: Fmt, f: Finding, isSettled = false): string {
  const code = findingName(f.code)
  const vars: Record<string, string> = {}
  for (const [k, v] of Object.entries(f.params)) {
    if (code === 'interest_high' && (k === 'max' || k === 'rate')) vars[k] = v.replace('.', ',')
    else if (MONEY_PARAMS.includes(k)) vars[k] = fmt.money(v)
    else if (DATE_PARAMS.includes(k)) vars[k] = fmt.date(v)
    else vars[k] = v
  }
  if (code === 'court_deadline') {
    return t(
      f.params.kind === 'einspruch' ? 'f.court_deadline.einspruch' : 'f.court_deadline.widerspruch',
      vars,
    )
  }
  if (code === 'paid_before' && isSettled) return t('f.paid_before.settled', vars)
  return t(`f.${code}` as MessageKey<typeof messages>, vars)
}

// Who the letter is from: the collector, else the creditor, else its title or stage.
export function letterName(t: T, l: Letter): string {
  return l.collector || l.creditor || l.title || t(`stage.${stageName(l.stage)}`)
}

export function stageLabel(t: T, l: Pick<Letter, 'stage' | 'level'>): string {
  return l.stage === Stage.MAHNUNG && l.level > 0
    ? t('level', { n: l.level })
    : t(`stage.${stageName(l.stage)}`)
}

export function LetterStatusChip({ t, l }: { t: T; l: Letter }) {
  let tone: StatusTone = 'ok'
  if (l.status === LetterStatusOpen) tone = isCourt(l.stage) ? 'danger' : 'warn'
  else if (!settled(l.status)) tone = 'info'
  else if (statusName(l.status) === 'stale' || statusName(l.status) === 'dismissed')
    tone = 'neutral'
  return <StatusChip tone={tone}>{t(`status.${statusName(l.status)}`)}</StatusChip>
}
