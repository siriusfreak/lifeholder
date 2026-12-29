import { useMutation, useQuery } from '@connectrpc/connect-query'
import { useQueryClient } from '@tanstack/react-query'
import { lazy, Suspense, useState } from 'react'
import { Link } from 'react-router'
import { svcKey } from '../../api/rpcKeys.ts'
import { links } from '../../app/links.ts'
import { usePageScopeMode } from '../../app/nav.tsx'
import { type Bundle, BundleStatus, ShareService } from '../../gen/lifeholder/share/v1/share_pb.ts'
import { useDescribeError } from '../../i18n/errors.ts'
import { type TFunction, useLocale, useT } from '../../i18n/I18nProvider.tsx'
import type { MessageKey } from '../../i18n/messages.ts'
import { Icon } from '../../ui/icons.tsx'
import { Button } from '../../ui/kit/Button.tsx'
import { Chip, type ChipTone } from '../../ui/kit/Chip.tsx'
import { useConfirm } from '../../ui/kit/Dialog.tsx'
import { EmptyState, ErrorState, Skeleton } from '../../ui/kit/QueryState.tsx'
import { RecordDrawer } from '../../ui/kit/RecordDrawer.tsx'
import { RecordList } from '../../ui/kit/RecordTracker.tsx'
import { Select } from '../../ui/kit/Select.tsx'
import { PageHeader } from '../../ui/PageHeader.tsx'
import { messages } from './i18n.ts'
import s from './share.module.css'
import { actionName, DAY_CHOICES, DEFAULT_DAYS, type StatusName, statusName } from './view.ts'

const ShareDrawer = lazy(() => import('./ShareDrawer.tsx'))

type T = TFunction<MessageKey<typeof messages>>

const TONE: Readonly<Record<StatusName, ChipTone>> = {
  active: 'ok',
  expired: 'neutral',
  revoked: 'danger',
  locked: 'warn',
}

const iso = (ts: { seconds: bigint; nanos: number } | undefined) =>
  ts ? new Date(Number(ts.seconds) * 1000 + Math.floor(ts.nanos / 1e6)).toISOString() : ''

// «Документы → Ссылки» (PLAN §2.2: share is an action «Поделиться…» plus this subpage): the
// caller's links for outside parties — who got what, until when, how often it was opened — with
// a new link, a longer expiry, revoking and deleting with the access log. Only their creator sees
// them.
export function SharePage() {
  const t = useT(messages)
  const { fmt } = useLocale()
  usePageScopeMode('private')
  const list = useQuery(ShareService.method.listShareBundles, {})
  const [creating, setCreating] = useState(false)
  const [openId, setOpenId] = useState<string | null>(null)
  const items = list.data?.items ?? []
  const status = list.isPending ? (
    <Skeleton rows={3} label={t('loading')} />
  ) : list.isError ? (
    <ErrorState error={list.error} onRetry={() => void list.refetch()} />
  ) : items.length === 0 ? (
    <EmptyState inline title={t('list.empty')} />
  ) : undefined

  return (
    <div className={s.page} data-testid="share-page">
      <div className={s.head}>
        <Link to={links.hub('papers', { tab: 'documents' })} className={s.back}>
          <Icon name="back" size={16} /> {t('links.back')}
        </Link>
        <PageHeader title={t('links.title')}>
          <Button
            variant="pri"
            size="sm"
            icon={<Icon name="plus" size={14} />}
            onPress={() => setCreating(true)}
            data-testid="share-new-open"
          >
            {t('links.new')}
          </Button>
        </PageHeader>
        <p className={s.lead}>{t('page.lead')}</p>
      </div>
      <RecordList<Bundle>
        label={t('list.title')}
        testId="share-bundles"
        rowTestId="share-bundle"
        rows={items}
        rowKey={(b) => b.id}
        titleLabel={t('links.col.recipient')}
        title={(b) => b.recipient}
        sub={(b) => `${b.title} · ${t('list.hint', { hint: b.tokenHint })}`}
        rowName={(b) => b.recipient}
        columns={[
          {
            id: 'status',
            label: t('links.col.status'),
            width: 'sm',
            render: (b) => {
              const st = statusName(b.status)
              return (
                <span data-testid="share-status">
                  <Chip tone={TONE[st]}>{t(`status.${st}`)}</Chip>
                </span>
              )
            },
          },
          {
            id: 'until',
            label: t('links.col.until'),
            width: 'md',
            render: (b) =>
              b.status === BundleStatus.ACTIVE
                ? t('list.until', { date: fmt.dateTime(iso(b.expiresAt)) })
                : t('list.ended', { date: fmt.dateTime(iso(b.revokedAt ?? b.expiresAt)) }),
          },
          {
            id: 'stats',
            label: t('links.col.stats'),
            width: 'md',
            priority: 'low',
            render: (b) =>
              `${t('list.items', { n: b.items })} · ${t('list.stats', { views: b.views, downloads: b.downloads })}${b.hasPin ? ` · ${t('list.pin')}` : ''}`,
          },
        ]}
        openId={openId}
        onOpen={(id) => setOpenId(id)}
        {...(status ? { status } : {})}
      />
      <BundleDrawer t={t} id={openId} onClose={() => setOpenId(null)} />
      {creating && (
        <Suspense fallback={null}>
          <ShareDrawer open={creating} onClose={() => setCreating(false)} />
        </Suspense>
      )}
    </div>
  )
}

// One link: what it hands out, who opened it when, and its expiry, revoking or deleting.
function BundleDrawer({ t, id, onClose }: { t: T; id: string | null; onClose: () => void }) {
  const { fmt } = useLocale()
  const { confirm, dialog } = useConfirm()
  const errorText = useDescribeError(messages)
  const qc = useQueryClient()
  const [days, setDays] = useState(DEFAULT_DAYS)
  const q = useQuery(ShareService.method.getShareBundle, { id: id ?? '' }, { enabled: id !== null })
  const done = () => void qc.invalidateQueries({ queryKey: svcKey(ShareService) })
  const revoke = useMutation(ShareService.method.revokeShareBundle, { onSuccess: done })
  const extend = useMutation(ShareService.method.updateShareBundle, { onSuccess: done })
  const remove = useMutation(ShareService.method.deleteShareBundle, {
    onSuccess: () => {
      done()
      onClose()
    },
  })
  const d = q.data?.bundle
  const failure = revoke.error ?? extend.error ?? remove.error
  const st = d ? statusName(d.status) : 'active'
  return (
    <RecordDrawer
      open={id !== null}
      onClose={onClose}
      kind={t('drawer.kind')}
      icon="link"
      {...(d ? { title: d.recipient } : {})}
      meta={
        d && (
          <span className={s.meta}>
            <Chip tone={TONE[st]}>{t(`status.${st}`)}</Chip>
            <span>{d.title}</span>
          </span>
        )
      }
      testId="share-detail"
      {...(q.isPending
        ? { status: <Skeleton rows={3} /> }
        : q.isError
          ? { status: <ErrorState error={q.error} onRetry={() => void q.refetch()} /> }
          : {})}
      footer={
        d && (
          <div className={s.footer}>
            {d.status === BundleStatus.ACTIVE ? (
              <>
                <Select
                  label={t('detail.extend')}
                  value={days}
                  onChange={(v) => v !== null && setDays(v)}
                  options={DAY_CHOICES.map((n) => ({ id: n, label: t('new.daysN', { n }) }))}
                />
                <Button
                  size="sm"
                  isDisabled={extend.isPending}
                  onPress={() => extend.mutate({ id: d.id, days })}
                >
                  {t('detail.extendDo')}
                </Button>
                <Button
                  size="sm"
                  variant="danger"
                  isDisabled={revoke.isPending}
                  onPress={() =>
                    confirm({
                      title: t('detail.confirmRevoke'),
                      message: t('detail.confirmRevokeText'),
                      confirmLabel: t('detail.revoke'),
                      onConfirm: () => revoke.mutateAsync({ id: d.id }),
                    })
                  }
                  data-testid="share-revoke"
                >
                  {t('detail.revoke')}
                </Button>
              </>
            ) : (
              <Button
                size="sm"
                variant="ghost"
                isDisabled={remove.isPending}
                onPress={() =>
                  confirm({
                    title: t('detail.confirmRemove'),
                    message: t('detail.confirmRemoveText'),
                    confirmLabel: t('detail.remove'),
                    onConfirm: () => remove.mutateAsync({ id: d.id }),
                  })
                }
                data-testid="share-remove"
              >
                {t('detail.remove')}
              </Button>
            )}
            {dialog}
          </div>
        )
      }
      {...(d
        ? {
            tabs: [
              {
                id: 'link',
                label: t('detail.tab'),
                render: () => (
                  <div className={s.detail}>
                    <p className={s.sub}>
                      {d.status === BundleStatus.ACTIVE
                        ? t('list.until', { date: fmt.dateTime(iso(d.expiresAt)) })
                        : t('list.ended', { date: fmt.dateTime(iso(d.revokedAt ?? d.expiresAt)) })}
                      {' · '}
                      {t('list.stats', { views: d.views, downloads: d.downloads })}
                      {d.hasPin ? ` · ${t('list.pin')}` : ''}
                    </p>
                    <h3 className={s.legend}>{t('detail.items')}</h3>
                    <ul className={s.list}>
                      {d.entries.map((e) => (
                        <li key={e.id} data-available={e.available ? '' : undefined}>
                          <span className={s.name}>
                            {e.title}
                            <span className={s.sub}>
                              {[
                                e.filename,
                                fmt.bytes(Number(e.size)),
                                e.fromMail ? t('new.mail') : '',
                                e.available
                                  ? t('detail.downloads', { n: e.downloads })
                                  : t('detail.unavailable'),
                              ]
                                .filter(Boolean)
                                .join(' · ')}
                            </span>
                          </span>
                        </li>
                      ))}
                    </ul>
                    <h3 className={s.legend}>{t('detail.log')}</h3>
                    {d.log.length === 0 ? (
                      <p className={s.sub}>{t('detail.noLog')}</p>
                    ) : (
                      <ul className={s.log} data-testid="share-log">
                        {d.log.map((l, i) => (
                          // biome-ignore lint/suspicious/noArrayIndexKey: log rows have no id; the list is read-only, newest first.
                          <li key={i}>
                            <span>{fmt.dateTime(iso(l.at))}</span>
                            <span>
                              {t(`action.${actionName(l.action)}`)}
                              {l.itemTitle ? ` — ${l.itemTitle}` : ''}
                              {l.watermarked === false ? ` (${t('log.unstamped')})` : ''}
                            </span>
                            <span className={s.sub}>{l.ipPrefix}</span>
                          </li>
                        ))}
                      </ul>
                    )}
                    {failure != null && (
                      <p className={s.warn} role="alert">
                        {t('failed', { reason: errorText(failure) })}
                      </p>
                    )}
                  </div>
                ),
              },
            ],
          }
        : {})}
    />
  )
}
