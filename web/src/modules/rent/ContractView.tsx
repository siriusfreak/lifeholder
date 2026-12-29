import { useMutation } from '@connectrpc/connect-query'
import { useState } from 'react'
import type { Letter } from '../../components/obligations/LetterSheet.tsx'
import {
  type Lease,
  LeaseAction,
  LeaseStatus,
  RentKind,
} from '../../gen/lifeholder/rent/v1/rent_pb.ts'
import { useDescribeError } from '../../i18n/errors.ts'
import { useLocale } from '../../i18n/I18nProvider.tsx'
import { Icon } from '../../ui/icons.tsx'
import { Amount } from '../../ui/kit/Amount.tsx'
import { Button } from '../../ui/kit/Button.tsx'
import { Card } from '../../ui/kit/Card.tsx'
import { StatusChip } from '../../ui/kit/Chip.tsx'
import { useConfirm } from '../../ui/kit/Dialog.tsx'
import { type Kpi, KpiStrip } from '../../ui/kit/KpiStrip.tsx'
import { RecordTracker } from '../../ui/kit/RecordTracker.tsx'
import { LeaseForm, StepForm } from './forms.tsx'
import { leaseName, num, RentService, rentKindName, useInvalidateRent, warm } from './queries.ts'
import type { T } from './RentPage.tsx'
import s from './rent.module.css'

// «Договор»: Warmmiete and its parts, the Mietvertrag with its facts and actions, the rent
// payments the bank shows, and the checks of the tenancy itself (the next increase, the
// Mietpreisbremse at its start).
export function ContractView({
  t,
  lease: l,
  onLetter,
}: {
  t: T
  lease: Lease
  onLetter: (l: Letter) => void
}) {
  return (
    <RecordTracker
      testId="rent-contract"
      kpis={<ContractKpis t={t} l={l} />}
      list={<LeaseCard t={t} l={l} />}
      aside={
        <div className={s.col}>
          <Payments t={t} l={l} />
          <Checks t={t} l={l} onLetter={onLetter} />
        </div>
      }
    />
  )
}

function ContractKpis({ t, l }: { t: T; l: Lease }) {
  const { fmt } = useLocale()
  const o = l.outlook
  const w = warm(l)
  const next =
    l.rentKind === RentKind.STAFFEL ? o?.nextStaffelFrom : (o?.earliestEffective ?? undefined)
  const items: Kpi[] = [
    {
      id: 'warm',
      label: t('kpi.warm'),
      value: (
        <span data-testid="rent-warm">
          {w === null ? '—' : <Amount value={w} currency="EUR" tone="none" />}
        </span>
      ),
      sub: t('kpi.warmSub', {
        cold: o?.current ? fmt.money(o.current.amount) : '—',
        nk: fmt.money(num(l.prepayOperating) + num(l.prepayHeating)),
      }),
    },
    {
      id: 'cold',
      label: t('lease.current'),
      value: (
        <span data-testid="rent-current">
          {o?.current ? <Amount value={o.current.amount} currency="EUR" tone="none" /> : '—'}
        </span>
      ),
      ...(o?.perM2 ? { sub: t('lease.perM2', { value: fmt.amount(Number(o.perM2), 2) }) } : {}),
    },
    {
      id: 'area',
      label: t('lease.area'),
      value: l.areaM2 ? t('lease.areaValue', { value: fmt.number(Number(l.areaM2), 2) }) : '—',
      ...(l.startOn ? { sub: t('lease.since', { date: fmt.date(l.startOn) }) } : {}),
    },
    {
      id: 'next',
      label: t('kpi.next'),
      value: next ? fmt.date(next) : '—',
      sub:
        l.rentKind === RentKind.STAFFEL && o?.nextStaffelNet
          ? fmt.money(o.nextStaffelNet.amount)
          : t(`kind.${rentKindName(l.rentKind)}`),
    },
  ]
  return <KpiStrip label={t('kpi.label')} items={items} />
}

function LeaseCard({ t, l }: { t: T; l: Lease }) {
  const { fmt } = useLocale()
  const errorText = useDescribeError()
  const { confirm, dialog } = useConfirm()
  const invalidate = useInvalidateRent()
  const [editing, setEditing] = useState(false)
  const status = useMutation(RentService.method.setLeaseStatus, { onSettled: () => invalidate() })
  const remove = useMutation(RentService.method.deleteLease, { onSettled: () => invalidate() })
  const name = leaseName(l, t('page.title'))
  const ms = l.mietspiegel
  const rows: [string, string][] = [
    [t('form.landlord'), l.landlord],
    [t('lease.iban'), l.landlordIban],
    [t('form.property'), l.propertyAddress],
    [t('form.tenants'), l.tenantNames],
    [
      t('lease.area'),
      l.areaM2 ? t('lease.areaValue', { value: fmt.number(Number(l.areaM2), 2) }) : '',
    ],
    [
      t('form.start'),
      [
        l.startOn ? fmt.date(l.startOn) : '',
        l.endOn ? t('lease.until', { date: fmt.date(l.endOn) }) : t('lease.open'),
      ]
        .filter(Boolean)
        .join(' · '),
    ],
    [t('form.kind'), t(`kind.${rentKindName(l.rentKind)}`)],
    [t('lease.current'), l.outlook?.current ? fmt.money(l.outlook.current.amount) : ''],
    [
      t('lease.prepay'),
      l.prepayOperating || l.prepayHeating
        ? t('lease.prepayParts', {
            total: fmt.money(num(l.prepayOperating) + num(l.prepayHeating)),
            operating: fmt.money(num(l.prepayOperating)),
            heating: fmt.money(num(l.prepayHeating)),
          })
        : '',
    ],
    [
      t('form.ms'),
      ms && (ms.mid || ms.own)
        ? [
            ms.edition,
            ms.field,
            ms.mid ? t('lease.msMid', { v: fmt.amount(Number(ms.mid), 2) }) : '',
          ]
            .filter(Boolean)
            .join(' · ')
        : '',
    ],
    [t('lease.contractRef'), l.contract?.name ?? ''],
    [t('form.note'), l.note],
  ]
  const busy = status.isPending || remove.isPending
  const failed = status.error ?? remove.error
  return (
    <div data-testid={`rent-lease-${l.id}`}>
      <Card
        title={name}
        actions={
          <>
            <StatusChip tone={l.status === LeaseStatus.ACTIVE ? 'ok' : 'neutral'}>
              {t(
                `status.${l.status === LeaseStatus.ACTIVE ? 'active' : l.status === LeaseStatus.ENDED ? 'ended' : 'proposed'}`,
              )}
            </StatusChip>
            <Button size="sm" onPress={() => setEditing(true)} data-testid="rent-edit">
              <Icon name="file" size={16} />
              {t('form.edit')}
            </Button>
          </>
        }
        footer={
          <div className={s.actions}>
            {l.status === LeaseStatus.ACTIVE && (
              <Button
                size="sm"
                variant="ghost"
                isDisabled={busy}
                onPress={() => status.mutate({ id: l.id, action: LeaseAction.END })}
              >
                {t('action.end')}
              </Button>
            )}
            {l.status === LeaseStatus.ENDED && (
              <Button
                size="sm"
                variant="ghost"
                isDisabled={busy}
                onPress={() => status.mutate({ id: l.id, action: LeaseAction.REOPEN })}
              >
                {t('form.reopen')}
              </Button>
            )}
            {l.isMine && (
              <Button
                size="sm"
                variant="danger-soft"
                isDisabled={busy}
                data-testid="rent-delete"
                onPress={() =>
                  confirm({
                    title: t('confirm.lease', { name }),
                    message: t('confirm.leaseText'),
                    icon: <Icon name="trash" />,
                    onConfirm: () => remove.mutateAsync({ id: l.id }),
                  })
                }
              >
                {t('form.delete')}
              </Button>
            )}
            <span className={s.muted}>
              {!l.isMine ? t('chip.partner') : l.isShared ? t('chip.shared') : t('chip.private')}
            </span>
          </div>
        }
      >
        <dl className={s.kv}>
          {rows
            .filter(([, v]) => v)
            .map(([k, v]) => (
              <div key={k}>
                <dt>{k}</dt>
                <dd>{v}</dd>
              </div>
            ))}
        </dl>
        {failed && (
          <div className="notice error" role="alert">
            {t('failed', { reason: errorText(failed) })}
          </div>
        )}
      </Card>
      {dialog}
      <LeaseForm open={editing} lease={l} onClose={() => setEditing(false)} />
    </div>
  )
}

// «Платежи аренды»: the months the bank shows paid to the landlord, newest first, with the
// changes the series shows.
function Payments({ t, l }: { t: T; l: Lease }) {
  const { fmt } = useLocale()
  const series = l.series
  if (!series || series.points.length === 0)
    return (
      <Card title={t('series.title')}>
        <p className={s.muted}>{t('series.none')}</p>
      </Card>
    )
  const points = [...series.points].reverse().slice(0, 6)
  return (
    <Card
      title={t('series.title')}
      count={series.points.length}
      footer={
        <span className={s.muted}>
          {series.name} ·{' '}
          {t('series.months', { n: series.points.length, date: fmt.date(series.last) })}
        </span>
      }
    >
      <ul className={s.plain} data-testid="rent-series">
        {points.map((p) => (
          <li key={p.month} className={s.payment}>
            <span className={s.date}>{fmt.date(p.month).slice(3)}</span>
            <span>{p.count > 1 ? t('series.count', { n: p.count }) : series.name}</span>
            <Amount value={-num(p.amount)} currency="EUR" />
          </li>
        ))}
      </ul>
      {series.steps.map((x) => (
        <p key={x.from} className={s.muted}>
          {t('series.step', {
            date: fmt.date(x.from),
            old: fmt.money(x.old?.amount ?? '0'),
            new: fmt.money(x.new?.amount ?? '0'),
          })}
        </p>
      ))}
    </Card>
  )
}

// The tenancy's own checks: when the next increase may come and the Mietpreisbremse at its start.
function Checks({ t, l, onLetter }: { t: T; l: Lease; onLetter: (l: Letter) => void }) {
  const [addingRent, setAddingRent] = useState(false)
  const { fmt } = useLocale()
  const ruege = useMutation(RentService.method.buildRuegeLetter, {
    onSuccess: (r) => r.letter && onLetter(r.letter),
  })
  const o = l.outlook
  const m = l.mpb
  return (
    <Card title={t('checks.title')}>
      <div className={s.col}>
        {l.rentKind === RentKind.STANDARD && o?.earliestEffective && (
          <div className={s.box} data-testid="rent-outlook">
            <strong>{t('outlook.title')}</strong>
            {o.earliestRequest && (
              <span className={s.muted}>
                {t('outlook.request', { date: fmt.date(o.earliestRequest) })}
              </span>
            )}
            <span>{t('outlook.effective', { date: fmt.date(o.earliestEffective) })}</span>
            {o.capLimit && (
              <span className={s.muted}>
                {t('outlook.cap', {
                  pct: fmt.number(Number(o.capPct)),
                  amount: fmt.money(o.capLimit.amount),
                })}
              </span>
            )}
            {o.refLimit && (
              <span className={s.muted}>
                {t('outlook.ref', { amount: fmt.money(o.refLimit.amount) })}
              </span>
            )}
          </div>
        )}
        {l.rentKind === RentKind.STAFFEL && (
          <div className={s.box} data-testid="rent-outlook">
            {o?.nextStaffelFrom && o.nextStaffelNet && (
              <span>
                {t('outlook.staffel', {
                  date: fmt.date(o.nextStaffelFrom),
                  amount: fmt.money(o.nextStaffelNet.amount),
                })}
              </span>
            )}
            {o?.issues.includes('staffel_gap') && (
              <span className={s.warn}>{t('outlook.staffelGap')}</span>
            )}
          </div>
        )}
        {l.rentKind === RentKind.INDEX && <p className={s.muted}>{t('outlook.indexHint')}</p>}
        {m && m.reason !== '' && m.reason !== 'no_start' ? (
          <div className={s.box}>
            <strong>{t('mpb.title')}</strong>
            <span className={s.muted}>{mpbReason(t, m.reason)}</span>
          </div>
        ) : (
          m?.applies && (
            <div className={s.box} data-tone={m.over ? 'danger' : undefined} data-testid="rent-mpb">
              <strong>{t('mpb.title')}</strong>
              {m.startRent && m.limit ? (
                <span>
                  {m.over && m.excess
                    ? t('mpb.over', {
                        start: fmt.money(m.startRent.amount),
                        limit: fmt.money(m.limit.amount),
                        excess: fmt.money(m.excess.amount),
                      })
                    : t('mpb.ok', {
                        start: fmt.money(m.startRent.amount),
                        limit: fmt.money(m.limit.amount),
                      })}
                </span>
              ) : (
                <span className={s.muted}>{t('mpb.needRef')}</span>
              )}
              {m.over && m.ruegeBy && (
                <span className={s.muted}>
                  {m.issues.includes('ruege_late')
                    ? t('mpb.ruegeLate')
                    : t('mpb.ruegeBy', { date: fmt.date(m.ruegeBy) })}
                </span>
              )}
              {m.over && (
                <span>
                  <Button
                    size="sm"
                    isDisabled={ruege.isPending}
                    onPress={() => ruege.mutate({ id: l.id })}
                    data-testid="rent-ruege"
                  >
                    {t('mpb.letter')}
                  </Button>
                </span>
              )}
            </div>
          )
        )}
        {!l.outlook?.current && (
          <p className={s.muted} data-testid="rent-no-kalt">
            {t('lease.noRent')}{' '}
            <Button
              size="sm"
              icon={<Icon name="plus" size={16} />}
              onPress={() => setAddingRent(true)}
              data-testid="rent-kalt-add"
            >
              {t('lease.addRent')}
            </Button>
          </p>
        )}
        <StepForm open={addingRent} leaseId={l.id} onClose={() => setAddingRent(false)} />
      </div>
    </Card>
  )
}

function mpbReason(t: T, reason: string): string {
  switch (reason) {
    case 'new_build':
      return t('mpb.reason.new_build')
    case 'modernised':
      return t('mpb.reason.modernised')
    case 'outside':
      return t('mpb.reason.outside')
    default:
      return t('mpb.reason.not_berlin')
  }
}
