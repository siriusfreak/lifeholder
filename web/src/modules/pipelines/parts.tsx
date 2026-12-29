import { timestampDate } from '@bufbuild/protobuf/wkt'
import { pluralCategory } from '../../i18n/format.ts'
import { type TFunction, useLocale } from '../../i18n/I18nProvider.tsx'
import type { Locale, MessageKey } from '../../i18n/messages.ts'
import { Chip, type ChipTone } from '../../ui/kit/Chip.tsx'
import type { messages } from './i18n.ts'
import { actionLabel } from './labels.ts'
import s from './pipelines.module.css'
import {
  type ActionInfo,
  type DryRunResult,
  paramsSummary,
  type Rule,
  type Run,
  ruleWho,
  runStatusName,
  type Step,
} from './queries.ts'

export type T = TFunction<MessageKey<typeof messages>>

// The plural form of a count: «1 раз», «23 раза», «5 раз».
export function pluralForm(locale: Locale, n: number): 'one' | 'few' | 'many' {
  const rule = pluralCategory(locale, n)
  return rule === 'one' ? 'one' : rule === 'few' ? 'few' : 'many'
}

const RUN_TONE = { matched: 'ok', failed: 'danger', loop_cut: 'warn' } as const
const PROPOSAL_TONE: Readonly<Record<string, ChipTone>> = {
  proposed: 'warn',
  approved: 'info',
  executed: 'ok',
  rejected: 'neutral',
  reverted: 'reverted',
  failed: 'danger',
}
type ProposalStatus = 'proposed' | 'approved' | 'executed' | 'rejected' | 'reverted' | 'failed'

function isProposalStatus(v: string): v is ProposalStatus {
  return v in PROPOSAL_TONE
}

export function WhoChip({ t, rule }: { t: T; rule: Pick<Rule, 'isMine' | 'visibility'> }) {
  const who = ruleWho(rule)
  return <Chip tone={who === 'mine' ? 'private' : 'neutral'}>{t(`who.${who}`)}</Chip>
}

export function RunStatusChip({ t, run }: { t: T; run: Pick<Run, 'status'> }) {
  const name = runStatusName(run.status)
  if (!name) return null
  return <Chip tone={RUN_TONE[name]}>{t(`run.${name}`)}</Chip>
}

// What became of each proposal of a run: «Создать задачу · выполнено».
export function RunSteps({ t, run }: { t: T; run: Pick<Run, 'steps'> }) {
  const { locale } = useLocale()
  if (run.steps.length === 0) return null
  return (
    <span className={s.chips}>
      {run.steps.map((st) => (
        <Chip key={st.proposalId || st.action} tone={PROPOSAL_TONE[st.status] ?? 'neutral'}>
          {`${actionLabel(locale, st.action)} · ${isProposalStatus(st.status) ? t(`proposal.${st.status}`) : st.status}`}
        </Chip>
      ))}
    </span>
  )
}

export function runTime(run: Pick<Run, 'createdAt'>): Date | undefined {
  return run.createdAt ? timestampDate(run.createdAt) : undefined
}

// One "Тогда" step: number, action, its params and whether it needs approval.
export function StepLine({
  t,
  index,
  step,
  action,
}: {
  t: T
  index: number
  step: Pick<Step, 'action' | 'params' | 'auto'>
  action: ActionInfo | undefined
}) {
  const { locale } = useLocale()
  let meta = t('step.manual')
  if (action?.external) meta = t('step.external')
  else if (step.auto && action?.autoApprove) meta = t('step.auto')
  const params = paramsSummary(locale, step.params)
  return (
    <div className={s.step} data-testid="rule-step">
      <span className={s.stepNo}>{index + 1}</span>
      <span className={s.stepText}>
        <span title={step.action}>{actionLabel(locale, step.action)}</span>
        {params ? (
          <>
            {' · '}
            <span className={s.mono}>{params}</span>
          </>
        ) : null}
      </span>
      <span className={s.stepMeta}>{meta}</span>
    </div>
  )
}

// What a dry run found: how often the rule would have fired over the last events, the first
// evaluation error, and what the newest matches would have proposed. Nothing is changed by it.
export function DryRunSummary({ t, result }: { t: T; result: DryRunResult }) {
  const { locale } = useLocale()
  if (result.evaluated === 0) {
    return (
      <p className={s.muted} data-testid="dry-run-result">
        {t('dry.none')}
      </p>
    )
  }
  return (
    <div className={s.dry} data-testid="dry-run-result">
      <p className={s.dryLine}>
        {t(`dry.result.${pluralForm(locale, result.matched)}`, {
          matched: result.matched,
          evaluated: result.evaluated,
        })}
      </p>
      {result.failed > 0 && (
        <p className={s.error}>
          {t('dry.failed', { n: result.failed, error: result.firstError ?? '' })}
        </p>
      )}
      {result.samples.length > 0 && (
        <>
          <h4 className={s.label}>{t('dry.samples')}</h4>
          <ul className={s.samples}>
            {result.samples.slice(0, 5).map((sm) => (
              <li key={sm.eventId} className={s.mono}>
                {sm.steps
                  .map(
                    (st) => `${actionLabel(locale, st.action)}: ${JSON.stringify(st.params ?? {})}`,
                  )
                  .join('; ')}
              </li>
            ))}
          </ul>
        </>
      )}
    </div>
  )
}
