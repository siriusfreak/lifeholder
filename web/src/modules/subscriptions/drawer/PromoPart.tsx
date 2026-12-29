import { useMutation, useQuery } from '@connectrpc/connect-query'
import { useState } from 'react'
import { enumName } from '../../../api/restShape.ts'
import { Visibility } from '../../../gen/lifeholder/common/v1/scope_pb.ts'
import {
  PromoSource,
  PromoSourceSchema,
  PromoStatus,
  type Subscription,
  type SubscriptionPromo,
} from '../../../gen/lifeholder/subscriptions/v1/subscriptions_pb.ts'
import { useDescribeError } from '../../../i18n/errors.ts'
import { useLocale } from '../../../i18n/I18nProvider.tsx'
import { Icon } from '../../../ui/icons.tsx'
import { Button } from '../../../ui/kit/Button.tsx'
import { Chip } from '../../../ui/kit/Chip.tsx'
import { PromoForm } from '../forms/PromoForm.tsx'
import type { T } from '../parts.tsx'
import { SubscriptionService, useInvalidateSubs } from '../queries.ts'
import s from './drawer.module.css'

// «Акционная цена»: an introductory price that ends («die ersten 6 Monate 19,95 €, danach 49,95 €»)
// and a Neukundenbonus. A promo read from the caller's mail is theirs alone (§9.11): the other
// member never gets it from the server, so on a shared subscription they see only the bank facts.
export function PromoPart({ t, s: x }: { t: T; s: Subscription }) {
  const q = useQuery(SubscriptionService.method.listSubscriptionPromos, { id: x.id })
  const errorText = useDescribeError()
  const [editing, setEditing] = useState(false)
  const items = q.data?.items ?? []
  const mineManual = items.find((p) => p.isMine && p.source === PromoSource.MANUAL)
  if (q.isPending) return null
  if (items.length === 0 && !x.editable && !q.isError) return null
  return (
    <section className={s.sec} aria-label={t('promo.title')} data-testid="subs-promo">
      <h3 className={s.secTitle}>{t('promo.title')}</h3>
      {q.isError && (
        <div className="notice error" role="alert">
          {errorText(q.error)}
        </div>
      )}
      {items.length === 0 && !q.isError && <p className={s.muted}>{t('promo.none')}</p>}
      {items.map((p) => (
        <PromoCard key={p.id} t={t} p={p} subId={x.id} />
      ))}
      {x.editable && (
        <Button
          size="sm"
          variant="ghost"
          {...(mineManual ? {} : { icon: <Icon name="plus" size={16} /> })}
          data-testid="subs-promo-add"
          onPress={() => setEditing(true)}
        >
          {mineManual ? t('promo.edit') : t('promo.add')}
        </Button>
      )}
      <PromoForm open={editing} s={x} initial={mineManual} onClose={() => setEditing(false)} />
    </section>
  )
}

function PromoCard({ t, p, subId }: { t: T; p: SubscriptionPromo; subId: string }) {
  const { fmt } = useLocale()
  const errorText = useDescribeError()
  const invalidate = useInvalidateSubs()
  const dismiss = useMutation(SubscriptionService.method.dismissSubscriptionPromo, {
    onSettled: () => void invalidate(),
  })
  const lines: string[] = []
  if (p.promoUntil) {
    lines.push(
      p.promoPrice
        ? t('promo.until.price', { price: fmt.money(p.promoPrice), date: fmt.date(p.promoUntil) })
        : t('promo.until', { date: fmt.date(p.promoUntil) }),
    )
  }
  if (p.regularPrice) {
    lines.push(
      p.yearlyIncrease
        ? t('promo.regular.yearly', {
            price: fmt.money(p.regularPrice),
            yearly: fmt.money(p.yearlyIncrease),
          })
        : t('promo.regular', { price: fmt.money(p.regularPrice) }),
    )
  }
  if (p.status === PromoStatus.RUNNING && p.promoUntil) {
    if (p.cancelAnytime) lines.push(t('promo.anytime'))
    else if (p.cancelBy) lines.push(t('promo.cancelBy', { date: fmt.date(p.cancelBy) }))
    else lines.push(t('promo.noTerms'))
  }
  if (p.jumpOn && p.jumpAmount) {
    lines.push(t('promo.jump', { date: fmt.date(p.jumpOn), price: fmt.money(p.jumpAmount) }))
  }
  if (p.bonusAmount) {
    lines.push(
      p.bonusPaidOn
        ? t('promo.bonus.paid', {
            amount: fmt.money(p.bonusAmount),
            date: fmt.date(p.bonusPaidOn),
          })
        : t('promo.bonus', {
            amount: fmt.money(p.bonusAmount),
            date: p.bonusExpectedOn ? fmt.date(p.bonusExpectedOn) : '—',
          }),
    )
  }
  const source = enumName(PromoSourceSchema, p.source) || 'manual'
  return (
    <div className={s.card} data-testid="subs-promo-item">
      <div className={s.line}>
        <strong className={s.grow}>
          {p.status === PromoStatus.ENDED ? t('promo.status.ended') : t('promo.status.running')}
        </strong>
        <Chip>{t(`promo.source.${source}` as Parameters<T>[0])}</Chip>
        {p.visibility === Visibility.PRIVATE && <Chip tone="private">{t('promo.private')}</Chip>}
      </div>
      <ul className={s.plainList}>
        {lines.map((l) => (
          <li key={l}>{l}</li>
        ))}
      </ul>
      {p.isMine && (
        <Button
          size="sm"
          variant="ghost"
          data-testid="subs-promo-dismiss"
          isDisabled={dismiss.isPending}
          onPress={() => dismiss.mutate({ id: subId, promoId: p.id })}
        >
          {p.source === PromoSource.MANUAL ? t('promo.delete') : t('promo.dismiss')}
        </Button>
      )}
      {dismiss.isError && (
        <div className="notice error" role="alert">
          {t('act.failed', { reason: errorText(dismiss.error) })}
        </div>
      )}
    </div>
  )
}
