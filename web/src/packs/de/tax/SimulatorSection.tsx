import { useQuery } from '@connectrpc/connect-query'
import { keepPreviousData } from '@tanstack/react-query'
import { useState } from 'react'
import {
  Assessment,
  TaxService,
  type TaxSimulation,
  TaxSimulationReasons,
} from '../../../gen/lifeholder/tax/v1/tax_pb.ts'
import { type TFunction, useLocale, useT } from '../../../i18n/I18nProvider.tsx'
import type { MessageKey } from '../../../i18n/messages.ts'
import { amt, LawLink, num, type TaxSlotProps } from '../../../modules/tax/packApi.ts'
import { Amount } from '../../../ui/kit/Amount.tsx'
import { Button } from '../../../ui/kit/Button.tsx'
import { Chip } from '../../../ui/kit/Chip.tsx'
import { MoneyInput } from '../../../ui/kit/MoneyInput.tsx'
import { parseMoneyInput } from '../../../ui/kit/money.ts'
import { ErrorState, Skeleton } from '../../../ui/kit/QueryState.tsx'
import { bescheidMessages } from './i18nBescheid.ts'
import css from './tax.module.css'

type BT = TFunction<MessageKey<typeof bescheidMessages>>

// «Налоги → Год и Bescheid → симулятор» (§9.37): the assessment, the Steuerklassen and the
// Günstigerprüfung on the caller's view of the year, with gross wages the caller may type in.
// German: the pack's section year.simulator.
export default function SimulatorSection({ ov }: TaxSlotProps) {
  const year = ov.year?.year ?? 0
  const t = useT(bescheidMessages)
  const { fmt } = useLocale()
  const [gross, setGross] = useState<{ userId: string; gross: string }[]>([])
  const [draft, setDraft] = useState<Record<string, string>>({})
  const sim = useQuery(
    TaxService.method.simulateTaxYear,
    { year, gross },
    { placeholderData: keepPreviousData },
  )
  const data = sim.data?.simulation
  const apply = () => {
    const next = Object.entries(draft).flatMap(([userId, v]) => {
      const g = parseMoneyInput(v, { allowNegative: false })
      return g === null ? [] : [{ userId, gross: g }]
    })
    setGross(next)
  }
  return (
    <section data-testid="tax-simulator" aria-labelledby="tax-sim-title" className={css.stack}>
      <h2 id="tax-sim-title" className={css.h2}>
        {t('s.title', { year })}
      </h2>
      <p className={css.muted}>{t('s.intro')}</p>
      {sim.isError ? (
        <ErrorState error={sim.error} onRetry={() => void sim.refetch()} />
      ) : !data ? (
        <Skeleton rows={6} label={t('s.loading')} />
      ) : (
        <>
          <form
            className={css.simForm}
            onSubmit={(e) => {
              e.preventDefault()
              apply()
            }}
          >
            {data.persons.map((p) => (
              <div key={p.userId} className={css.simField} data-testid="tax-sim-gross">
                <MoneyInput
                  label={t('s.gross', { name: p.name })}
                  value={draft[p.userId] ?? fmt.number(num(p.gross), 2)}
                  onChange={(v) => setDraft((d) => ({ ...d, [p.userId]: v }))}
                />
              </div>
            ))}
            <div className={css.simActions}>
              <Button type="submit" variant="pri" data-testid="tax-sim-apply">
                {t('s.apply')}
              </Button>
              <Button
                onPress={() => {
                  setDraft({})
                  setGross([])
                }}
              >
                {t('s.reset')}
              </Button>
            </div>
          </form>
          <SimAssessment t={t} s={data} />
          <Classes t={t} s={data} />
          <Guenstiger t={t} s={data} />
          <details className={css.details}>
            <summary>{t('s.assumptions')}</summary>
            <ul>
              <li>{t('s.assume.1')}</li>
              <li>{t('s.assume.2')}</li>
              <li>{t('s.assume.3')}</li>
            </ul>
          </details>
          <details className={css.details}>
            <summary>{t('s.params')}</summary>
            <ul>
              {data.params.map((p) => (
                <li key={p.key}>
                  {p.key} = {p.value} {p.unit} —{' '}
                  {p.source?.url ? (
                    <LawLink href={p.source.url}>{p.source.label}</LawLink>
                  ) : (
                    p.source?.label
                  )}
                </li>
              ))}
            </ul>
          </details>
        </>
      )}
    </section>
  )
}

function SimAssessment({ t, s: sim }: { t: BT; s: TaxSimulation }) {
  if (!sim.jointTotal) return null
  return (
    <>
      <h3 className={css.h3}>{t('s.assessment')}</h3>
      <div className={css.simKpis} data-testid="tax-sim-assessment">
        <SimKpi
          label={t('s.joint')}
          value={amt(sim.jointTotal)}
          best={sim.best === Assessment.JOINT}
          bestLabel={t('s.best')}
        />
        <SimKpi
          label={t('s.separate')}
          value={amt(sim.separateTotal)}
          best={sim.best === Assessment.SEPARATE}
          bestLabel={t('s.best')}
        />
      </div>
    </>
  )
}

function SimKpi({
  label,
  value,
  best,
  bestLabel,
}: {
  label: string
  value: string
  best: boolean
  bestLabel?: string
}) {
  return (
    <div className={css.simKpi} data-best={best ? '' : undefined}>
      <div className={css.muted}>{label}</div>
      <div className={css.simValue}>
        <Amount value={value} size="lg" />
      </div>
      {best && bestLabel && <Chip tone="ok">{bestLabel}</Chip>}
    </div>
  )
}

const REASON_KEY: Record<number, 'classes_v' | 'faktor'> = {
  [TaxSimulationReasons.CLASSES_V]: 'classes_v',
  [TaxSimulationReasons.FAKTOR]: 'faktor',
}

function Classes({ t, s: sim }: { t: BT; s: TaxSimulation }) {
  const { fmt } = useLocale()
  const name = (id: string) => sim.persons.find((p) => p.userId === id)?.name ?? ''
  return (
    <>
      <h3 className={css.h3}>{t('s.classes')}</h3>
      <p className={css.line} data-testid="tax-sim-obliged">
        {sim.obliged
          ? `${t('s.obliged')} (${sim.reasons.map((r) => t(`s.reason.${REASON_KEY[r] ?? 'classes_v'}`)).join(', ')})`
          : t('s.notObliged')}
      </p>
      {sim.classes.length === 0 ? (
        <p className={css.muted}>{t('s.none')}</p>
      ) : (
        <ul className={css.classes} data-testid="tax-sim-classes">
          {sim.classes.map((c) => {
            const settlement = amt(c.settlement)
            const refund = !settlement.startsWith('-')
            const amount = fmt.money(settlement.replace(/^-/, ''))
            const current = c.class === sim.current
            return (
              <li
                key={c.class}
                className={css.classRow}
                data-current={current ? '' : undefined}
                data-testid="tax-sim-class"
              >
                <div className={css.classHead}>
                  <strong>{c.label}</strong>
                  {c.faktor && (
                    <span className={css.muted}> · {t('s.faktor', { f: c.faktor })}</span>
                  )}
                  {current && <Chip tone="info">{t('s.current')}</Chip>}
                  {c.mandatory && <Chip>{t('s.mandatory')}</Chip>}
                  <span className={css.grow} />
                  <span className={refund ? css.pos : css.neg}>
                    {refund ? t('s.refund', { amount }) : t('s.backpay', { amount })}
                  </span>
                </div>
                {c.persons.length > 0 && (
                  <div className={css.rowSub}>
                    {c.persons
                      .map((w) =>
                        t('s.person', {
                          name: name(w.userId),
                          cls: w.class,
                          lst: fmt.money(amt(w.lohnsteuer)),
                        }),
                      )
                      .join(' · ')}
                  </div>
                )}
                <dl className={css.facts}>
                  <div>
                    <dt>{t('s.withheld')}</dt>
                    <dd>{fmt.money(amt(c.withheld))}</dd>
                  </div>
                  <div>
                    <dt>{t('s.final')}</dt>
                    <dd>{fmt.money(amt(c.final))}</dd>
                  </div>
                  <div>
                    <dt>{t('s.monthly')}</dt>
                    <dd>{fmt.money(amt(c.monthlyNet))}</dd>
                  </div>
                </dl>
              </li>
            )
          })}
        </ul>
      )}
    </>
  )
}

function Guenstiger({ t, s: sim }: { t: BT; s: TaxSimulation }) {
  const { fmt } = useLocale()
  const saving = (num(sim.abgeltungTotal) - num(sim.tariffTotal)).toFixed(2)
  return (
    <>
      <h3 className={css.h3}>{t('s.guenstiger')}</h3>
      {num(sim.capitalTaxable) <= 0 ? (
        <p className={css.muted} data-testid="tax-sim-guenstiger">
          {t('s.guenstiger.none')}
        </p>
      ) : (
        <>
          <div className={css.simKpis}>
            <SimKpi
              label={t('s.abgeltung')}
              value={amt(sim.abgeltungTotal)}
              best={!sim.tariffBetter}
            />
            <SimKpi label={t('s.tariff')} value={amt(sim.tariffTotal)} best={sim.tariffBetter} />
          </div>
          <p className={css.line} data-testid="tax-sim-guenstiger">
            {sim.tariffBetter
              ? t('s.guenstiger.better', { amount: fmt.money(saving) })
              : t('s.guenstiger.worse')}
          </p>
        </>
      )}
    </>
  )
}
