import { useMutation } from '@connectrpc/connect-query'
import { useState } from 'react'
import {
  type BillCheck,
  BillFinding,
  ContractFinding,
  type ContractView,
  type GetUtilitiesResponse,
  Kind,
  NoProjection,
  type Projection,
  SupplyType,
  Unit,
} from '../../gen/lifeholder/utilities/v1/utilities_pb.ts'
import { useDescribeError } from '../../i18n/errors.ts'
import { useLocale, useT } from '../../i18n/I18nProvider.tsx'
import { Icon } from '../../ui/icons.tsx'
import { Amount } from '../../ui/kit/Amount.tsx'
import { Button, IconButton } from '../../ui/kit/Button.tsx'
import { Chip, StatusChip } from '../../ui/kit/Chip.tsx'
import { useConfirm } from '../../ui/kit/Dialog.tsx'
import { RecordDrawer, type RecordTab } from '../../ui/kit/RecordDrawer.tsx'
import { DocLink } from '../../ui/viewer/docLink.tsx'
import { ContractForm, PriceForm } from './forms.tsx'
import { messages } from './i18n.ts'
import {
  currentContract,
  kindName,
  lastReading,
  type MeterRow,
  num,
  sourceName,
  statusName,
  UtilityService,
  unitName,
  useInvalidateUtilities,
  yearUnits,
} from './queries.ts'
import { SwitchTimeline } from './Switch.tsx'
import type { T } from './UtilitiesPage.tsx'
import s from './utilities.module.css'

export type MeterTab = 'readings' | 'tariff' | 'switch'

// One meter (?meter=<id>): the last reading and the contract's Abschlag in the head, then
// Показания (the years and every reading with who entered it), Тариф (each contract with its
// prices, the forecast, the bills and its payments) and Смена поставщика when one runs. J/K move
// through the list.
export function MeterDrawer({
  data,
  rows,
  id,
  tab,
  onTab,
  onMove,
  onClose,
  onReading,
}: {
  data: GetUtilitiesResponse
  rows: MeterRow[]
  id: string | null
  tab: MeterTab
  onTab: (t: MeterTab) => void
  onMove: (id: string) => void
  onClose: () => void
  onReading: (meterId: string, day?: string) => void
}) {
  const t = useT(messages)
  const { fmt } = useLocale()
  const r = id ? rows.find((x) => x.id === id) : undefined
  const ids = rows.map((x) => x.id)
  const index = id ? ids.indexOf(id) : -1
  const prev = index > 0 ? ids[index - 1] : undefined
  const next = index >= 0 ? ids[index + 1] : undefined
  const common = {
    open: id !== null,
    onClose,
    kind: t('dr.kind'),
    icon: 'bolt' as const,
    testId: 'utl-drawer',
    closeTestId: 'utl-drawer-close',
    nav: {
      onPrev: prev ? () => onMove(prev) : undefined,
      onNext: next ? () => onMove(next) : undefined,
      ...(index >= 0 ? { index, total: ids.length } : {}),
    },
  }
  if (!r) return <RecordDrawer {...common} status={<p className={s.muted}>{t('loading')}</p>} />
  const c = currentContract(r)
  const last = lastReading(r)
  const unit = t(`unit.${unitName(r.unit)}`)
  const switches = data.switches.filter((x) => x.switch?.meterId === r.id)
  const tabs: RecordTab<MeterTab>[] = [
    {
      id: 'readings',
      label: t('readings.title'),
      count: r.readings.length,
      render: () => <Readings t={t} r={r} onAdd={() => onReading(r.id)} />,
    },
    {
      id: 'tariff',
      label: t('dr.tariff'),
      attn: c?.projection?.overThreshold === true && num(c.projection.balance) < 0,
      render: () => (
        <div className={s.col}>
          {[...r.contracts].reverse().map((v) => (
            <ContractBlock key={v.contract?.id} t={t} v={v} data={data} />
          ))}
          {r.contracts.length === 0 && <p className={s.muted}>{t('dr.noContract')}</p>}
        </div>
      ),
    },
    ...(switches.length > 0
      ? [
          {
            id: 'switch' as const,
            label: t('switch.title'),
            render: () => (
              <div className={s.col}>
                {switches.map((sv) => (
                  <SwitchTimeline key={sv.switch?.id} sv={sv} o={data} onReading={onReading} />
                ))}
              </div>
            ),
          },
        ]
      : []),
  ]
  return (
    <RecordDrawer<MeterTab>
      {...common}
      title={`${t(`kind.${kindName(r.kind)}`)}${r.number ? ` · ${r.number}` : ''}`}
      amount={
        last ? (
          <span className={s.mono}>
            {fmt.number(Number(last.value))} {unit}
          </span>
        ) : undefined
      }
      meta={
        <>
          {last && <Chip tone="date">{t('dr.on', { date: fmt.date(last.readOn) })}</Chip>}
          {c?.contract && <Chip>{c.contract.provider}</Chip>}
          {c?.contract?.abschlag && (
            <Chip>{t('dr.abschlag', { amount: fmt.money(c.contract.abschlag.amount) })}</Chip>
          )}
          {c?.contract && c.contract.supplyType !== SupplyType.NORMAL && (
            <Chip tone="warn">
              {t(
                `card.supply.${c.contract.supplyType === SupplyType.BASIC_SUPPLY ? 'basic_supply' : 'substitute_supply'}`,
              )}
            </Chip>
          )}
          {r.meter?.meter && (
            <Chip tone={r.meter.meter.shared ? 'neutral' : 'private'}>
              {r.meter.meter.shared ? t('card.shared') : t('card.private')}
            </Chip>
          )}
        </>
      }
      tabs={tabs}
      tab={tabs.some((x) => x.id === tab) ? tab : 'readings'}
      onTabChange={onTab}
      footer={
        r.meter ? (
          <Button
            variant="pri"
            icon={<Icon name="plus" size={16} />}
            onPress={() => onReading(r.id)}
            data-testid="utl-reading-add"
          >
            {t('reading.new')}
          </Button>
        ) : undefined
      }
    />
  )
}

// The years of the meter as bars, then every reading newest first with its rise, who entered it
// and how; a reading can be deleted.
function Readings({ t, r, onAdd }: { t: T; r: MeterRow; onAdd: () => void }) {
  const { fmt } = useLocale()
  const errorText = useDescribeError()
  const { confirm, dialog } = useConfirm()
  const invalidate = useInvalidateUtilities()
  const del = useMutation(UtilityService.method.deleteUtilityReading, {
    onSettled: () => invalidate(),
  })
  const unit = t(`unit.${unitName(r.unit)}`)
  const years = [...(r.meter?.years ?? [])].sort((a, b) =>
    a.rolling === b.rolling ? a.year - b.year : a.rolling ? 1 : -1,
  )
  const top = Math.max(1, ...years.map((y) => Number(y.units)))
  const y = yearUnits(r)
  const readings = [...r.readings].reverse()
  return (
    <div className={s.col}>
      {years.length > 0 && (
        <section className={s.sec} data-testid="utl-years">
          <h3 className={s.secTitle}>{t('meter.years')}</h3>
          <ul className={s.bars}>
            {years.map((x) => (
              <li key={`${x.year}-${x.rolling}`} className={s.bar}>
                <span className={s.barLabel}>{x.rolling ? t('meter.rolling') : x.year}</span>
                <span className={s.barTrack} aria-hidden="true">
                  <span
                    className={s.barFill}
                    data-rolling={x.rolling ? '' : undefined}
                    style={{ width: `${Math.round((Number(x.units) / top) * 100)}%` }}
                  />
                </span>
                <span className={s.mono}>
                  {x.estimated ? '≈ ' : ''}
                  {fmt.number(Number(x.units), 0)} {unit}
                </span>
              </li>
            ))}
          </ul>
          {y?.before && (
            <p className={s.muted}>
              {t('kpi.vsYear', {
                pct: `${y.units >= y.before ? '+' : ''}${fmt.number(((y.units - y.before) / y.before) * 100, 0)}`,
              })}
            </p>
          )}
        </section>
      )}
      <section className={s.sec}>
        <h3 className={s.secTitle}>{t('readings.title')}</h3>
        {readings.length === 0 ? (
          <p className={s.muted}>{t('readings.empty')}</p>
        ) : (
          <ul className={s.plain} data-testid="utl-readings">
            {readings.map((x, i) => {
              const before = readings[i + 1]
              const rise = before ? Number(x.value) - Number(before.value) : null
              return (
                <li key={x.id} className={s.reading}>
                  <span className={s.date}>{fmt.date(x.readOn)}</span>
                  <span className={s.grow}>
                    <span className={s.muted}>
                      {t(`readings.src.${sourceName(x.source)}`)}
                      {!x.byMe && ` · ${t('readings.byPartner')}`}
                    </span>
                  </span>
                  <span className={s.cell} data-align="end">
                    <span className={s.mono}>
                      {fmt.number(Number(x.value), 1)} {unit}
                    </span>
                    {rise !== null && (
                      <span className={s.muted}>
                        {rise >= 0 ? '+' : ''}
                        {fmt.number(rise, 1)}
                      </span>
                    )}
                  </span>
                  <IconButton
                    size="sm"
                    label={t('readings.delete')}
                    icon={<Icon name="trash" size={14} />}
                    onPress={() =>
                      confirm({
                        title: t('readings.confirmDelete', {
                          value: fmt.number(Number(x.value), 1),
                          date: fmt.date(x.readOn),
                        }),
                        icon: <Icon name="trash" />,
                        onConfirm: () => del.mutateAsync({ id: x.id }),
                      })
                    }
                  />
                </li>
              )
            })}
          </ul>
        )}
        {r.meter && (
          <span>
            <Button size="sm" variant="ghost" icon={<Icon name="plus" size={14} />} onPress={onAdd}>
              {t('reading.new')}
            </Button>
          </span>
        )}
      </section>
      {del.error && (
        <p className={s.warn} role="alert">
          {t('failed', { reason: errorText(del.error) })}
        </p>
      )}
      {dialog}
    </div>
  )
}

// One contract on the meter: its tariff and terms, the forecast of the billing year, the prices
// with their days, the bills checked against the readings and the bookings, the Abschläge paid.
function ContractBlock({ t, v, data }: { t: T; v: ContractView; data: GetUtilitiesResponse }) {
  const { fmt } = useLocale()
  const errorText = useDescribeError()
  const { confirm, dialog } = useConfirm()
  const invalidate = useInvalidateUtilities()
  const [editing, setEditing] = useState(false)
  const [pricing, setPricing] = useState(false)
  const remove = useMutation(UtilityService.method.deleteUtilityContract, {
    onSettled: () => invalidate(),
  })
  const delPrice = useMutation(UtilityService.method.deleteUtilityPrice, {
    onSettled: () => invalidate(),
  })
  const c = v.contract
  if (!c) return null
  const unit = t(`unit.${c.unit === Unit.M3 && c.kind === Kind.GAS ? 'kwh' : unitName(c.unit)}`)
  const e = v.estimate
  const facts: string[] = []
  if (c.supplyFrom || c.supplyTo)
    facts.push(
      t('card.period', {
        from: c.supplyFrom ? fmt.date(c.supplyFrom) : '…',
        to: c.supplyTo ? fmt.date(c.supplyTo) : '…',
      }),
    )
  if (c.minTermUntil) facts.push(t('card.minTerm', { date: fmt.date(c.minTermUntil) }))
  if (c.bonus?.amount) facts.push(t('card.bonus', { amount: fmt.money(c.bonus.amount.amount) }))
  if (c.finalBill?.on && c.finalBill.balance)
    facts.push(
      t('card.finalBill', {
        date: fmt.date(c.finalBill.on),
        balance: fmt.money(c.finalBill.balance.amount),
      }),
    )
  return (
    <section className={s.contract} data-testid="utl-contract">
      <div className={s.contractHead}>
        <strong>{c.provider}</strong>
        <StatusChip tone={statusName(c.status) === 'active' ? 'ok' : 'neutral'}>
          <span data-testid="utl-status">{t(`card.status.${statusName(c.status)}`)}</span>
        </StatusChip>
      </div>
      <p className={s.muted}>
        {t('card.tariff', {
          price: c.unitPriceCt ? fmt.number(Number(c.unitPriceCt), 2) : '—',
          unit,
          base: c.basePriceYear ? fmt.money(c.basePriceYear.amount) : '—',
          abschlag: c.abschlag ? fmt.money(c.abschlag.amount) : '—',
        })}
        {c.priceGuaranteeUntil && (
          <>
            {' · '}
            <strong>{t('card.guarantee', { date: fmt.date(c.priceGuaranteeUntil) })}</strong>
          </>
        )}
      </p>
      {facts.length > 0 && <p className={s.muted}>{facts.join(' · ')}</p>}
      {e && (
        <p className={s.muted} data-testid="utl-contract-estimate">
          {t('card.estimate', {
            sign: num(e.balance) >= 0 ? '+' : '−',
            amount: fmt.money(Math.abs(num(e.balance))),
          })}
        </p>
      )}
      {v.findings.includes(ContractFinding.FINAL_BILL_DEVIATES) && (
        <p className={s.warn}>{t('card.finding.final_bill_deviates')}</p>
      )}
      {v.projection ? (
        <ProjectionBox
          t={t}
          p={v.projection}
          unit={unit}
          meterUnit={t(`unit.${unitName(c.unit)}`)}
        />
      ) : (
        v.noProjection !== undefined && (
          <p className={s.muted} data-testid="utl-noproj">
            {t(
              `proj.none.${v.noProjection === NoProjection.TARIFF ? 'tariff' : v.noProjection === NoProjection.ENDED ? 'ended' : 'readings'}`,
            )}
          </p>
        )
      )}
      {v.prices.length > 0 && (
        <section className={s.sec} data-testid="utl-prices">
          <h3 className={s.secTitle}>{t('card.prices')}</h3>
          <ul className={s.plain}>
            {v.prices.map((p) => (
              <li key={p.id} className={s.reading}>
                <span className={s.grow}>
                  {t('card.priceRow', {
                    from: fmt.date(p.validFrom),
                    price: p.unitPriceCt ? fmt.number(Number(p.unitPriceCt), 2) : '—',
                    base: p.basePriceMonth ? fmt.money(p.basePriceMonth.amount) : '—',
                  })}
                </span>
                {c.mine && (
                  <IconButton
                    size="sm"
                    label={t('price.delete')}
                    icon={<Icon name="trash" size={14} />}
                    onPress={() => delPrice.mutate({ id: c.id, priceId: p.id })}
                  />
                )}
              </li>
            ))}
          </ul>
        </section>
      )}
      {v.bills.length > 0 && (
        <section className={s.sec} data-testid="utl-bills">
          <h3 className={s.secTitle}>{t('bills.title')}</h3>
          {v.bills.map((b) => (
            <Bill key={b.documentId} t={t} b={b} unit={unit} />
          ))}
        </section>
      )}
      {v.payments.length > 0 && (
        <section className={s.sec}>
          <h3 className={s.secTitle}>{t('pay.title')}</h3>
          <ul className={s.plain}>
            {v.payments
              .slice(-12)
              .reverse()
              .map((m) => (
                <li key={m.month} className={s.reading}>
                  <span className={s.date}>{fmt.date(m.month).slice(3)}</span>
                  <span className={s.grow}>
                    {!m.mine && <span className={s.muted}>{t('pay.partner')}</span>}
                  </span>
                  <Amount value={-num(m.amount)} currency="EUR" />
                </li>
              ))}
          </ul>
        </section>
      )}
      <div className={s.actions}>
        <Button size="sm" onPress={() => setEditing(true)}>
          {t('card.edit')}
        </Button>
        <Button
          size="sm"
          variant="ghost"
          icon={<Icon name="plus" size={14} />}
          onPress={() => setPricing(true)}
        >
          {t('card.addPrice')}
        </Button>
        {c.mine && (
          <Button
            size="sm"
            variant="danger-soft"
            isDisabled={remove.isPending}
            data-testid="utl-delete"
            onPress={() =>
              confirm({
                title: t('card.deleteConfirm'),
                icon: <Icon name="trash" />,
                onConfirm: () => remove.mutateAsync({ id: c.id }),
              })
            }
          >
            {t('card.delete')}
          </Button>
        )}
      </div>
      {(remove.error ?? delPrice.error) && (
        <p className={s.warn} role="alert">
          {t('failed', { reason: errorText(remove.error ?? delPrice.error) })}
        </p>
      )}
      {dialog}
      <ContractForm open={editing} data={data} view={v} onClose={() => setEditing(false)} />
      <PriceForm open={pricing} contract={v} onClose={() => setPricing(false)} />
    </section>
  )
}

function ProjectionBox({
  t,
  p,
  unit,
  meterUnit,
}: {
  t: T
  p: Projection
  unit: string
  meterUnit: string
}) {
  const { fmt } = useLocale()
  const balance = num(p.balance)
  const amount = fmt.money(Math.abs(balance))
  return (
    <div
      className={s.box}
      data-tone={p.overThreshold ? (balance < 0 ? 'danger' : 'ok') : undefined}
      data-testid="utl-projection"
    >
      <span className={s.muted}>
        {t('proj.title', { from: fmt.date(p.periodFrom), to: fmt.date(p.periodTo) })}
      </span>
      <strong data-testid="utl-balance">
        {balance < 0 ? t('proj.nachzahlung', { amount }) : t('proj.guthaben', { amount })}
      </strong>
      <span>
        {t('proj.gap', { pct: fmt.number(Number(p.gapPct), 1) })} ·{' '}
        {t('proj.cost', {
          cost: fmt.money(p.cost?.amount ?? '0'),
          units: fmt.number(Number(p.annualBilled), 0),
          unit,
        })}
      </span>
      <span className={s.muted}>
        {t('proj.daily', {
          daily: fmt.number(Number(p.dailyUnits), 2),
          unit: meterUnit,
          from: fmt.date(p.from),
          to: fmt.date(p.to),
        })}
      </span>
      <span className={s.muted}>
        {p.planned
          ? t('proj.planned', { total: fmt.money(p.abschlaege?.amount ?? '0') })
          : t('proj.paid', {
              paid: fmt.money(p.paidSoFar?.amount ?? '0'),
              months: p.paidMonths,
              total: fmt.money(p.abschlaege?.amount ?? '0'),
            })}
      </span>
      {p.overThreshold && (
        <strong>
          {t('proj.suggest', { amount: fmt.money(p.suggestedAbschlag?.amount ?? '0') })}
        </strong>
      )}
      {p.conversionEstimated && <span className={s.muted}>{t('proj.conversion')}</span>}
    </div>
  )
}

function Bill({ t, b, unit }: { t: T; b: BillCheck; unit: string }) {
  const { fmt } = useLocale()
  const balance = b.balance ? num(b.balance) : null
  return (
    <div className={s.bill} data-testid="utl-bill">
      <DocLink id={b.documentId}>{b.title}</DocLink>
      <span className={s.muted}>
        {b.periodFrom && b.periodTo
          ? t('bills.period', { from: fmt.date(b.periodFrom), to: fmt.date(b.periodTo) })
          : ''}
        {balance !== null &&
          ` · ${
            balance > 0
              ? t('bills.nachzahlung', { amount: fmt.money(balance) })
              : t('bills.guthaben', { amount: fmt.money(-balance) })
          }`}
      </span>
      {b.abschlaege && b.paid && (
        <span className={s.muted}>
          {t('bills.abschlaege', {
            bill: fmt.money(b.abschlaege.amount),
            paid: fmt.money(b.paid.amount),
          })}
        </span>
      )}
      {b.consumption && b.measured && (
        <span className={s.muted}>
          {t('bills.consumption', {
            bill: `${fmt.number(Number(b.consumption), 0)} ${t(`unit.${b.consumptionUnit === Unit.M3 ? 'm3' : 'kwh'}`)}`,
            measured: `${fmt.number(Number(b.measured), 0)} ${unit}`,
          })}
        </span>
      )}
      {b.findings.length === 0 && (b.paid || b.measured) ? (
        <span className={s.muted}>{t('bills.ok')}</span>
      ) : (
        b.findings.map((f) => (
          <span key={f} className={s.warn} data-testid="utl-bill-finding">
            {t(
              f === BillFinding.CONSUMPTION_MISMATCH
                ? 'bills.consumption_mismatch'
                : 'bills.abschlag_mismatch',
            )}
          </span>
        ))
      )}
    </div>
  )
}
