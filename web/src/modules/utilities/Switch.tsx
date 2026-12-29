import { useMutation } from '@connectrpc/connect-query'
import { useState } from 'react'
import { enumName, enumOf } from '../../api/restShape.ts'
import {
  ApplyFieldSchema,
  type ContractView,
  EvidenceKind,
  type GetUtilitiesResponse,
  type LetterView,
  type Step,
  SupplyType,
  SwitchStateSchema,
  type SwitchView,
} from '../../gen/lifeholder/utilities/v1/utilities_pb.ts'
import { useDescribeError } from '../../i18n/errors.ts'
import { type TFunction, useLocale, useT } from '../../i18n/I18nProvider.tsx'
import type { MessageKey } from '../../i18n/messages.ts'
import { Button } from '../../ui/kit/Button.tsx'
import { StatusChip } from '../../ui/kit/Chip.tsx'
import { FormDrawer } from '../../ui/kit/FormDrawer.tsx'
import { Checkbox } from '../../ui/kit/Toggle.tsx'
import { DocLink } from '../../ui/viewer/docLink.tsx'
import { messages } from './i18n.ts'
import { formatDiffValue } from './letterDiff.ts'
import { openStep, UtilityService, useInvalidateUtilities } from './queries.ts'
import s from './utilities.module.css'

type T = TFunction<MessageKey<typeof messages>>

const ICON: Record<string, string> = {
  done: '✓',
  due: '●',
  overdue: '!',
  waiting: '○',
  dismissed: '–',
  'n/a': '–',
}

type StateName = 'waiting' | 'due' | 'overdue' | 'done' | 'dismissed' | 'n/a'
const stepState = (st: string): StateName =>
  (['waiting', 'due', 'overdue', 'done', 'dismissed', 'n/a'].includes(st)
    ? st
    : 'waiting') as StateName

type SwitchStateName =
  | 'in_basic_supply'
  | 'requested'
  | 'confirmed'
  | 'supplying'
  | 'settling'
  | 'done'
  | 'cancelled'

function contractOf(o: GetUtilitiesResponse, id?: string): ContractView | undefined {
  return id ? o.contracts.find((c) => c.contract?.id === id) : undefined
}

// A switch of supplier (§9.71) on its meter: the old contract, the basic supply in between and
// the new one, the state, the steps with their days, and the expected final bills. A switch found
// in a letter waits to be confirmed. A reading a step asks for opens the reading form.
export function SwitchTimeline({
  sv,
  o,
  onReading,
}: {
  sv: SwitchView
  o: GetUtilitiesResponse
  onReading: (meterId: string, day: string) => void
}) {
  const t = useT(messages)
  const { fmt } = useLocale()
  const errorText = useDescribeError(messages)
  const invalidate = useInvalidateUtilities()
  const done = { onSettled: () => invalidate() }
  const confirm = useMutation(UtilityService.method.confirmUtilitySwitch, done)
  const reject = useMutation(UtilityService.method.deleteUtilitySwitch, done)
  const mark = useMutation(UtilityService.method.markUtilitySwitchStep, done)
  const sw = sv.switch
  if (!sw) return null
  const from = contractOf(o, sw.fromContractId)
  const via = contractOf(o, sw.viaContractId)
  const to = contractOf(o, sw.toContractId)
  const period = (c?: ContractView) => {
    const k = c?.contract
    if (!k) return ''
    return `${k.supplyFrom ? fmt.date(k.supplyFrom) : '…'} — ${k.supplyTo ? fmt.date(k.supplyTo) : '…'}`
  }
  // The expected final balance of each contract that settles: the old one and the basic supply's.
  const estimates = [from, via].filter((c): c is ContractView => !!c?.estimate)
  const failed = mark.error ?? confirm.error ?? reject.error
  return (
    <div className={s.timeline} data-testid="utl-switch">
      <div className={s.strip} data-testid="utl-strip">
        {[from, via, to].map((c, i) =>
          c?.contract ? (
            <div
              key={c.contract.id}
              className={s.stripItem}
              data-basic={c.contract.supplyType !== SupplyType.NORMAL ? '' : undefined}
            >
              <span className={s.muted}>
                {i === 0 ? t('switch.old') : i === 1 ? t('switch.via') : t('switch.new')}
              </span>
              <strong>{c.contract.provider}</strong>
              <span className={s.muted}>{period(c)}</span>
            </div>
          ) : i === 2 ? (
            <div key="none" className={s.stripItem} data-empty="">
              <span className={s.muted}>{t('switch.new')}</span>
              <span>{t('switch.noNew')}</span>
            </div>
          ) : null,
        )}
      </div>
      <p className={s.line}>
        <StatusChip tone="info">
          <span data-testid="utl-switch-state">
            {t(
              `switch.state.${(enumName(SwitchStateSchema, sv.state) || 'requested') as SwitchStateName}`,
            )}
          </span>
        </StatusChip>
        {sv.nextStep && (
          <span data-testid="utl-next">{t('switch.next', { title: sv.nextStep.title })}</span>
        )}
      </p>
      {estimates.map((c) => (
        <p className={s.muted} data-testid="utl-estimate" key={c.contract?.id}>
          {t('switch.estimate', {
            amount: fmt.money(Math.abs(Number(c.estimate?.balance?.amount ?? 0))),
            sign: Number(c.estimate?.balance?.amount ?? 0) >= 0 ? '+' : '−',
            provider: c.contract?.provider ?? '',
          })}
        </p>
      ))}
      {sw.suggested && (
        <div className={s.actions}>
          <span>{t('switch.suggested')}</span>
          <Button
            variant="pri"
            size="sm"
            onPress={() => confirm.mutate({ id: sw.id })}
            data-testid="utl-switch-confirm"
          >
            {t('switch.confirm')}
          </Button>
          <Button size="sm" variant="ghost" onPress={() => reject.mutate({ id: sw.id })}>
            {t('switch.reject')}
          </Button>
        </div>
      )}
      <ol className={s.steps}>
        {sv.steps.map((x) => (
          <StepRow
            key={x.name}
            t={t}
            x={x}
            onMark={(dismissed) => mark.mutate({ id: sw.id, step: x.name, dismissed })}
            onReading={() => onReading(sw.meterId, x.due ?? '')}
          />
        ))}
      </ol>
      {failed && (
        <p className={s.warn} role="alert">
          {t('failed', { reason: errorText(failed) })}
        </p>
      )}
    </div>
  )
}

function StepRow({
  t,
  x,
  onMark,
  onReading,
}: {
  t: T
  x: Step
  onMark: (dismissed: boolean) => void
  onReading: () => void
}) {
  const { fmt } = useLocale()
  const st = stepState(x.state)
  return (
    <li className={s.step} data-state={st} data-testid={`utl-step-${x.name}`}>
      <span className={s.stepIcon} title={t(`step.state.${st}`)} aria-hidden="true">
        {ICON[st]}
      </span>
      <div className={s.stepBody}>
        <span>{x.title}</span>
        <span className={s.muted}>
          {t(`step.state.${st}`)}
          {x.due && ` · ${t('step.due', { date: fmt.date(x.due) })}`}
          {x.doneOn && ` · ${t('step.doneOn', { date: fmt.date(x.doneOn) })}`}
          {x.escalated && ` · ${t('step.escalated')}`}
        </span>
        {openStep(x) && x.notes && <span className={s.muted}>{x.notes}</span>}
        {x.evidence
          .filter((e) => e.kind === EvidenceKind.DOCUMENT)
          .map((e) => (
            <DocLink key={e.id} id={e.id}>
              {t('step.evidence')}
            </DocLink>
          ))}
        {st !== 'done' && st !== 'n/a' && st !== 'dismissed' && (
          <span className={s.actions}>
            {!x.receivableKey && (
              <Button
                size="sm"
                variant="ghost"
                onPress={() => onMark(false)}
                data-testid={`utl-mark-${x.name}`}
              >
                {t('step.mark')}
              </Button>
            )}
            <Button size="sm" variant="ghost" onPress={() => onMark(true)}>
              {t('step.na')}
            </Button>
            {x.name.startsWith('reading') && (
              <Button size="sm" variant="ghost" onPress={onReading}>
                {t('step.reading')}
              </Button>
            )}
          </span>
        )}
      </div>
    </li>
  )
}

// A supplier's letter (§9.71): what it says, field by field against the contract; nothing is
// written before the person picks the fields and applies them to the contract or to a new one.
// The same letter received again is settled with it.
export function LetterForm({
  item,
  o,
  onClose,
}: {
  item: { lv: LetterView; copies: string[] } | null
  o: GetUtilitiesResponse
  onClose: () => void
}) {
  const t = useT(messages)
  const { fmt, locale } = useLocale()
  const errorText = useDescribeError(messages)
  const invalidate = useInvalidateUtilities()
  const applyM = useMutation(UtilityService.method.applyUtilityLetter)
  const ignoreM = useMutation(UtilityService.method.ignoreUtilityLetter)
  const lv = item?.lv
  const [picked, setPicked] = useState<string[] | null>(null)
  const chosen = picked ?? lv?.diffs.map((d) => d.field) ?? []
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<unknown>(null)
  const close = () => {
    setPicked(null)
    setError(null)
    onClose()
  }
  const run = async (fn: () => Promise<unknown>) => {
    setBusy(true)
    setError(null)
    try {
      await fn()
      close()
    } catch (err) {
      setError(err)
    } finally {
      setBusy(false)
      void invalidate()
    }
  }
  const apply = (target: string) =>
    run(async () => {
      if (!lv?.letter) return
      await applyM.mutateAsync({
        id: lv.letter.id,
        fields: chosen.map((f) => enumOf(ApplyFieldSchema, f) ?? 0),
        ...(target ? { target } : {}),
      })
      for (const id of item?.copies ?? []) await ignoreM.mutateAsync({ id })
    })
  const ignore = () =>
    run(async () => {
      for (const id of [lv?.letter?.id ?? '', ...(item?.copies ?? [])])
        if (id) await ignoreM.mutateAsync({ id })
    })
  const l = lv?.letter
  const contract = contractOf(o, l?.contractId)
  const kindKey = `letter.kind.${l?.kind ?? 'other'}`
  const label = (field: string) => {
    const key = `field.${field}`
    return key in messages.ru ? t(key as never) : field
  }
  return (
    <FormDrawer
      open={item !== null}
      onClose={close}
      kind={t('letters.title')}
      icon="mail"
      title={`${kindKey in messages.ru ? t(kindKey as never) : (l?.kind ?? '')}${l?.supplier ? ` · ${l.supplier}` : ''}`}
      submitLabel={lv?.newContract ? t('letters.newContract') : t('letters.apply')}
      submitting={busy || chosen.length === 0}
      onSubmit={() => void apply(lv?.newContract ? 'new' : '')}
      footerStart={
        <span className={s.actions}>
          {!lv?.newContract && (
            <Button
              variant="ghost"
              isDisabled={busy || chosen.length === 0}
              onPress={() => void apply('new')}
              data-testid="utl-letter-new"
            >
              {t('letters.newContract')}
            </Button>
          )}
          <Button
            variant="ghost"
            isDisabled={busy}
            onPress={() => void ignore()}
            data-testid="utl-letter-ignore"
          >
            {t('letters.ignore')}
          </Button>
        </span>
      }
      error={error ? t('failed', { reason: errorText(error) }) : undefined}
      width={560}
      testId="utl-letter"
    >
      {l && (
        <p className={s.muted}>
          {l.letterDate && fmt.date(l.letterDate)}
          {l.documentId && (
            <>
              {l.letterDate ? ' · ' : ''}
              <DocLink id={l.documentId}>{l.title || t('letters.document')}</DocLink>
            </>
          )}
        </p>
      )}
      {l?.quote && <blockquote className={s.quote}>{l.quote}</blockquote>}
      <p className={s.muted}>
        {lv?.newContract
          ? l?.meterId
            ? t('letters.newOnMeter')
            : t('letters.unmatched')
          : t('letters.for', { provider: contract?.contract?.provider ?? '' })}
        {l?.conflict && ` · ${t('letters.conflict')}`}
        {(item?.copies.length ?? 0) > 0 && (
          <span data-testid="utl-letter-copies">
            {' · '}
            {t('letters.copies', { n: (item?.copies.length ?? 0) + 1 })}
          </span>
        )}
      </p>
      {lv && lv.diffs.length > 0 && (
        <div className={s.tableWrap}>
          <table className={s.table} data-testid="utl-diff">
            <thead>
              <tr>
                <th>{t('diff.field')}</th>
                <th>{t('diff.current')}</th>
                <th>{t('diff.proposed')}</th>
              </tr>
            </thead>
            <tbody>
              {lv.diffs.map((d) => (
                <tr key={d.field}>
                  <td>
                    <Checkbox
                      isSelected={chosen.includes(d.field)}
                      onChange={(on) =>
                        setPicked(on ? [...chosen, d.field] : chosen.filter((f) => f !== d.field))
                      }
                    >
                      {label(d.field)}
                    </Checkbox>
                  </td>
                  <td className={s.mutedCell}>
                    {formatDiffValue(t, fmt, locale, d.field, d.current) || '—'}
                  </td>
                  <td>{formatDiffValue(t, fmt, locale, d.field, d.proposed)}</td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
    </FormDrawer>
  )
}
