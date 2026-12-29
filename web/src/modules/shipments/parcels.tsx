import { timestampDate } from '@bufbuild/protobuf/wkt'
import { useMutation, useQuery } from '@connectrpc/connect-query'
import { useEffect, useState } from 'react'
import { Visibility } from '../../gen/lifeholder/common/v1/scope_pb.ts'
import {
  ClosedReason,
  type Shipment,
  ShipmentService,
  Status,
} from '../../gen/lifeholder/shipments/v1/shipments_pb.ts'
import { useDescribeError } from '../../i18n/errors.ts'
import type { Formatters } from '../../i18n/format.ts'
import { pluralCategory } from '../../i18n/format.ts'
import { type TFunction, useLocale, useT } from '../../i18n/I18nProvider.tsx'
import type { MessageKey } from '../../i18n/messages.ts'
import { Icon } from '../../ui/icons.tsx'
import { Button } from '../../ui/kit/Button.tsx'
import { Chip, StatusChip, type StatusTone } from '../../ui/kit/Chip.tsx'
import { question, useConfirm } from '../../ui/kit/Dialog.tsx'
import { RecordDrawer } from '../../ui/kit/RecordDrawer.tsx'
import { Select } from '../../ui/kit/Select.tsx'
import { parcelMessages } from './parcelMessages.ts'
import s from './parcels.module.css'
import {
  isActive,
  parcelTitle,
  shopLabel,
  shortNumber,
  showsNoNews,
  statusName,
  statusStep,
  useInvalidateShipments,
} from './queries.ts'

export type PT = TFunction<MessageKey<typeof parcelMessages>>

export const STATUS_TONE: Record<Status, StatusTone> = {
  [Status.UNSPECIFIED]: 'neutral',
  [Status.PENDING]: 'neutral',
  [Status.IN_TRANSIT]: 'info',
  [Status.OUT_FOR_DELIVERY]: 'accent',
  [Status.READY_FOR_PICKUP]: 'warn',
  [Status.DELIVERED]: 'ok',
  [Status.EXCEPTION]: 'danger',
  [Status.RETURNED]: 'neutral',
  [Status.EXPIRED]: 'neutral',
}

function sameDay(a: Date, b: Date): boolean {
  return (
    a.getFullYear() === b.getFullYear() &&
    a.getMonth() === b.getMonth() &&
    a.getDate() === b.getDate()
  )
}

// «нет новостей 15 дней» with the language's plural.
export function noNewsText(t: PT, locale: string, n: number): string {
  const rule = pluralCategory(locale, n)
  return t(rule === 'one' ? 'news.none.one' : rule === 'few' ? 'news.none.few' : 'news.none.many', {
    n,
  })
}

// «сегодня 10:00–13:00», «завтра», «ожидается 21.11.2026»; "" without an ETA.
export function etaText(x: Shipment, t: PT, fmt: Formatters, now = new Date()): string {
  if (!x.etaFrom) return ''
  const from = timestampDate(x.etaFrom)
  const tomorrow = new Date(now)
  tomorrow.setDate(now.getDate() + 1)
  const day = sameDay(from, now)
    ? t('parcels.today')
    : sameDay(from, tomorrow)
      ? t('parcels.tomorrow')
      : fmt.date(from)
  if (x.etaTo && sameDay(from, timestampDate(x.etaTo))) {
    return t('parcels.etaRange', {
      day,
      from: fmt.time(from),
      to: fmt.time(timestampDate(x.etaTo)),
    })
  }
  return t('parcels.eta', { when: day })
}

export function ParcelStatus({ t, s: x }: { t: PT; s: Shipment }) {
  return <StatusChip tone={STATUS_TONE[x.status]}>{t(`status.${statusName(x.status)}`)}</StatusChip>
}

// The five steps from «announced» to «delivered».
export function ParcelProgress({ t, s: x }: { t: PT; s: Shipment }) {
  const step = statusStep(x.status)
  return (
    <span className={s.steps} role="img" aria-label={t('parcels.progress', { step })}>
      {[1, 2, 3, 4, 5].map((i) => (
        <span key={i} data-done={i <= step ? '' : undefined} />
      ))}
    </span>
  )
}

// The line under a parcel: no news for long, the pickup point or the ETA, the short number.
export function parcelSub(x: Shipment, t: PT, fmt: Formatters, locale: string): string {
  const eta = isActive(x.status) ? etaText(x, t, fmt) : ''
  return [
    showsNoNews(x) ? noNewsText(t, locale, x.daysSinceNews) : '',
    x.status === Status.READY_FOR_PICKUP && x.pickupPoint ? x.pickupPoint : eta,
    shortNumber(x.trackingNumber),
    x.apiTracking ? '' : t('parcels.fromMail'),
  ]
    .filter(Boolean)
    .join(' · ')
}

// One parcel (?open=shipment:<id>): its state and the five steps, the facts (number, carrier,
// ETA, pickup point, order, how it updates), the link to its own carrier's tracking page and its
// history. The owner refreshes it, shares it, picks another carrier or stops tracking it. The
// tracking number goes to its carrier only: the link is the one the server built for it.
export function ParcelDrawer({
  id,
  ids,
  onMove,
  onClose,
}: {
  id: string | null
  ids: readonly string[]
  onMove: (id: string) => void
  onClose: () => void
}) {
  const t = useT(parcelMessages)
  const { fmt, locale } = useLocale()
  const errorText = useDescribeError()
  const { confirm, dialog } = useConfirm()
  const invalidate = useInvalidateShipments()
  const q = useQuery(ShipmentService.method.getShipment, { id: id ?? '' }, { enabled: id !== null })
  const carriers = useQuery(
    ShipmentService.method.listCarriers,
    {},
    { staleTime: Number.POSITIVE_INFINITY },
  )
  const done = { onSettled: () => invalidate() }
  const refresh = useMutation(ShipmentService.method.refreshShipment, done)
  const update = useMutation(ShipmentService.method.updateShipment, done)
  const remove = useMutation(ShipmentService.method.deleteShipment, {
    ...done,
    onSuccess: () => onClose(),
  })
  const [tab, setTab] = useState<'main' | 'history'>('main')
  useEffect(() => {
    if (id !== null) setTab('main')
  }, [id])
  const index = id ? ids.indexOf(id) : -1
  const prev = index > 0 ? ids[index - 1] : undefined
  const next = index >= 0 ? ids[index + 1] : undefined
  const common = {
    open: id !== null,
    onClose,
    kind: t('list.label'),
    icon: 'box' as const,
    testId: 'parcel-drawer',
    nav: {
      onPrev: prev ? () => onMove(prev) : undefined,
      onNext: next ? () => onMove(next) : undefined,
      ...(index >= 0 ? { index, total: ids.length } : {}),
    },
  }
  const x = q.data?.shipment
  if (!x)
    return (
      <RecordDrawer
        {...common}
        status={
          q.isError ? (
            <div className="notice error" role="alert">
              {t('parcels.error', { reason: errorText(q.error) })}
            </div>
          ) : (
            <p className={s.muted}>{t('parcels.loading')}</p>
          )
        }
      />
    )
  const rows: [string, string][] = [
    [t('detail.number'), x.trackingNumber],
    [t('detail.carrier'), x.carrierName],
    [
      t('detail.status'),
      [
        t(`status.${statusName(x.status)}`),
        x.statusText,
        showsNoNews(x) ? noNewsText(t, locale, x.daysSinceNews) : '',
      ]
        .filter(Boolean)
        .join(' · '),
    ],
  ]
  if (x.closedReason)
    rows.push([
      t('detail.closed'),
      t(
        `closed.${x.closedReason === ClosedReason.STALE ? 'stale' : x.closedReason === ClosedReason.UNKNOWN_NUMBER ? 'unknown_number' : 'pickup_expired'}`,
      ),
    ])
  const eta = isActive(x.status) ? etaText(x, t, fmt) : ''
  if (eta) rows.push([t('detail.eta'), eta])
  if (x.pickupPoint) rows.push([t('detail.pickup'), x.pickupPoint])
  if (x.order?.orderRef)
    rows.push([t('detail.order'), `${shopLabel(x.order.shopName)} · ${x.order.orderRef}`])
  rows.push([t('detail.updates'), x.apiTracking ? t('detail.updatesApi') : t('detail.updatesMail')])
  if (x.lastCheckedAt)
    rows.push([t('detail.checked'), fmt.dateTime(timestampDate(x.lastCheckedAt))])
  const household = x.visibility === Visibility.HOUSEHOLD
  rows.push([
    t('detail.visibility'),
    household ? t('visibility.household') : t('visibility.private'),
  ])
  const busy = refresh.isPending || update.isPending || remove.isPending
  const failed = refresh.error ?? update.error ?? remove.error
  const carrierOptions = (carriers.data?.items ?? []).map((c) => ({ id: c.id, label: c.name }))
  return (
    <>
      <RecordDrawer
        {...common}
        title={x.label || parcelTitle(x)}
        meta={
          <>
            <ParcelStatus t={t} s={x} />
            <Chip>{x.carrierName}</Chip>
            <Chip tone={household ? 'neutral' : 'private'}>
              {household ? t('visibility.household') : t('visibility.private')}
            </Chip>
          </>
        }
        footer={
          <div className={s.actions}>
            {x.trackingUrl && (
              <a
                className="btn pri"
                href={x.trackingUrl}
                target="_blank"
                rel="noopener noreferrer"
                data-testid="shipment-carrier-link"
              >
                <Icon name="ext" size={16} />
                {t('detail.openCarrier')}
              </a>
            )}
            {x.isMine ? (
              <>
                {x.apiTracking && (isActive(x.status) || x.status === Status.EXPIRED) && (
                  <Button
                    isDisabled={busy}
                    onPress={() => refresh.mutate({ id: x.id })}
                    data-testid="shipment-refresh"
                  >
                    {t('detail.refresh')}
                  </Button>
                )}
                <Button
                  isDisabled={busy}
                  onPress={() =>
                    update.mutate({
                      id: x.id,
                      visibility: household ? Visibility.PRIVATE : Visibility.HOUSEHOLD,
                    })
                  }
                  data-testid="shipment-share"
                >
                  {household ? t('detail.unshare') : t('detail.share')}
                </Button>
                <Button
                  variant="danger-soft"
                  isDisabled={busy}
                  data-testid="shipment-delete"
                  onPress={() =>
                    confirm({
                      ...question(t('detail.confirmDelete')),
                      icon: <Icon name="trash" />,
                      onConfirm: () => remove.mutateAsync({ id: x.id }),
                    })
                  }
                >
                  {t('detail.delete')}
                </Button>
              </>
            ) : (
              <span className={s.muted} data-testid="shipment-not-mine">
                {t('detail.notMine')}
              </span>
            )}
          </div>
        }
        tabs={[
          {
            id: 'main',
            label: t('detail.main'),
            render: () => (
              <div className={s.col}>
                <ParcelProgress t={t} s={x} />
                <dl className={s.kv}>
                  {rows.map(([k, v]) => (
                    <div key={k}>
                      <dt>{k}</dt>
                      <dd>{v}</dd>
                    </div>
                  ))}
                </dl>
                {x.isMine && carrierOptions.length > 0 && (
                  <Select
                    label={t('detail.wrongCarrier')}
                    value={x.carrier}
                    isDisabled={busy}
                    onChange={(c) =>
                      c !== null && c !== x.carrier && update.mutate({ id: x.id, carrier: c })
                    }
                    options={carrierOptions}
                  />
                )}
                {failed && (
                  <div className="notice error" role="alert" data-testid="shipment-action-error">
                    {t('detail.actionFailed', { reason: errorText(failed) })}
                  </div>
                )}
              </div>
            ),
          },
          {
            id: 'history',
            label: t('detail.history'),
            count: x.events.length,
            render: () => (
              <div className={s.col}>
                {x.events.length > 0 ? (
                  <ol className={s.timeline} data-testid="shipment-history">
                    {x.events.map((e) => (
                      <li key={`${e.at?.seconds}-${e.status}-${e.description}`}>
                        <span className={s.date}>
                          {e.at ? fmt.dateTime(timestampDate(e.at)) : ''}
                        </span>
                        <span>{e.description || t(`status.${statusName(e.status)}`)}</span>
                        {e.location && <span className={s.muted}>{e.location}</span>}
                      </li>
                    ))}
                  </ol>
                ) : (
                  <p className={s.muted}>{t('detail.noHistory')}</p>
                )}
              </div>
            ),
          },
        ]}
        tab={tab}
        onTabChange={setTab}
      />
      {dialog}
    </>
  )
}
