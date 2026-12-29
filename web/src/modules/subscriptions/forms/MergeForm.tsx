import { useMutation, useQuery } from '@connectrpc/connect-query'
import { useEffect, useState } from 'react'
import { listScope } from '../../../api/listScope.ts'
import { enumName } from '../../../api/restShape.ts'
import {
  MergeCopySchema,
  type Subscription,
  SubscriptionOriginSchema,
} from '../../../gen/lifeholder/subscriptions/v1/subscriptions_pb.ts'
import { useDescribeError } from '../../../i18n/errors.ts'
import { useLocale, useT } from '../../../i18n/I18nProvider.tsx'
import { FormDrawer } from '../../../ui/kit/FormDrawer.tsx'
import { Select } from '../../../ui/kit/Select.tsx'
import { messages } from '../i18n.ts'
import type { T } from '../parts.tsx'
import {
  cadenceName,
  displayName,
  moneyOf,
  SubscriptionService,
  statusName,
  useInvalidateSubs,
} from '../queries.ts'

// «Объединить с…»: a subscription the detection did not recognise as this one (the bank changed
// the purpose text, a second card). The likely twin (the same amount) comes first; the preview
// says what moves before anything does. The merge keeps the older one, which may be the other.
export function MergeForm({
  open,
  s: x,
  onClose,
  onMerged,
}: {
  open: boolean
  s: Subscription
  onClose: () => void
  onMerged: (survivorId: string) => void
}) {
  const t = useT(messages)
  const { fmt, locale } = useLocale()
  const errorText = useDescribeError()
  const invalidate = useInvalidateSubs()
  const [other, setOther] = useState<string | null>(null)
  useEffect(() => {
    if (open) setOther(null)
  }, [open])
  const candidates = useQuery(
    SubscriptionService.method.listSubscriptions,
    { scope: listScope.all, lang: locale },
    { enabled: open },
  )
  const preview = useQuery(
    SubscriptionService.method.mergeSubscription,
    { id: x.id, otherId: other ?? '', dryRun: true },
    { enabled: open && other !== null },
  )
  const merge = useMutation(SubscriptionService.method.mergeSubscription, {
    onSuccess: (p) => {
      void invalidate()
      onClose()
      if (p.survivor && p.survivor.id !== x.id) onMerged(p.survivor.id)
    },
  })
  // The price once: a name made of the price («Patreon · 5,50 € в месяц») does not get it again.
  const label = (y: Subscription) => {
    const name = displayName(y)
    const a = moneyOf(y.amount, y.currency)
    const price = `${fmt.money(a.amount, a.currency)} ${t(`per.${cadenceName(y.cadence)}`)}`
    const flat = (v: string) => v.replace(/\s/g, ' ')
    const parts = flat(name).includes(flat(price)) ? [name] : [name, price]
    const origin = enumName(SubscriptionOriginSchema, y.origin) || 'bank'
    return [...parts, t(`merge.origin.${origin}` as Parameters<T>[0])].join(' · ')
  }
  const same = (y: Subscription) => Number(y.amount?.amount) === Number(x.amount?.amount)
  const options = (candidates.data?.items ?? [])
    .filter((y) => y.id !== x.id && y.editable && !y.mergedInto)
    .sort(
      (a, b) => Number(!same(a)) - Number(!same(b)) || displayName(a).localeCompare(displayName(b)),
    )
  const p = other !== null ? preview.data : undefined
  return (
    <FormDrawer
      open={open}
      onClose={onClose}
      kind={displayName(x)}
      icon="repeat"
      title={t('merge.open')}
      onSubmit={() => p && other && merge.mutate({ id: x.id, otherId: other })}
      submitLabel={t('merge.confirm')}
      submitting={!p || merge.isPending}
      error={
        (preview.isError || merge.isError) &&
        t('act.failed', { reason: errorText(preview.error ?? merge.error) })
      }
      testId="subs-merge-form"
    >
      <p className="muted small">{t('merge.hint')}</p>
      <Select
        label={t('merge.pick')}
        placeholder={
          candidates.isSuccess && options.length === 0 ? t('merge.none') : t('merge.pickNone')
        }
        value={other}
        onChange={setOther}
        options={options.map((y) => ({ id: y.id, label: label(y) }))}
        data-testid="subs-merge-select"
      />
      {other !== null && preview.isPending && (
        <p className="muted small">{t('merge.previewing')}</p>
      )}
      {p?.survivor && p.absorbed && (
        <div className="notice" data-testid="subs-merge-preview">
          <p>
            {t('merge.preview', {
              survivor: displayName(p.survivor),
              absorbed: displayName(p.absorbed),
            })}
          </p>
          <p>
            {t('merge.moves', { charges: p.charges, signals: p.signals, documents: p.documents })}{' '}
            {t('merge.status', { status: t(`status.${statusName(p.status)}`) })}
            {p.copies.length > 0
              ? ` ${t('merge.copies', {
                  list: p.copies
                    .map((c) => t(`merge.copy.${enumName(MergeCopySchema, c)}` as Parameters<T>[0]))
                    .join(', '),
                })}`
              : ''}
          </p>
        </div>
      )}
    </FormDrawer>
  )
}
