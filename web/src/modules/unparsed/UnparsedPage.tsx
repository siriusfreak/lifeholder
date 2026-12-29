import { useMutation } from '@connectrpc/connect-query'
import { useQueryClient } from '@tanstack/react-query'
import { useId } from 'react'
import { useNavigate } from 'react-router'
import { svcKey } from '../../api/rpcKeys.ts'
import { InboxHeader } from '../../components/inbox/InboxHeader.tsx'
import {
  type Document,
  DocumentService,
  DocumentStatus,
  DuplexConfidence,
  DuplexOrder,
  type DuplexPair,
} from '../../gen/lifeholder/documents/v1/documents_pb.ts'
import { useDescribeError } from '../../i18n/errors.ts'
import { type TFunction, useT } from '../../i18n/I18nProvider.tsx'
import type { MessageKey } from '../../i18n/messages.ts'
import { Icon } from '../../ui/icons.tsx'
import { Button, ButtonLink } from '../../ui/kit/Button.tsx'
import { Chip, type ChipTone } from '../../ui/kit/Chip.tsx'
import { useConfirm } from '../../ui/kit/Dialog.tsx'
import { EmptyState, ErrorState, Skeleton } from '../../ui/kit/QueryState.tsx'
import { toast } from '../../ui/kit/Toast.tsx'
import { documentPath } from '../../ui/viewer/docLink.tsx'
import { messages } from './i18n.ts'
import { useDuplexPairs, useOwnDocuments } from './queries.ts'
import s from './unparsed.module.css'

type T = TFunction<MessageKey<typeof messages>>

function useRefresh(): () => Promise<void> {
  const qc = useQueryClient()
  return () => qc.invalidateQueries({ queryKey: svcKey(DocumentService) })
}

// «Входящие → Не распознано / дубли» (papers/inbox-mail.html, «Входящие → Не распознано»): on
// the left the scans that look like one paper (fronts and backs of a duplex stack) to merge or keep
// apart, on the right the caller's own files whose reading failed — read again, or unlocked with a
// password on the document's page. Everything here is the caller's own and private.
export function UnparsedPage() {
  const t = useT(messages)
  const pairs = useDuplexPairs()
  const failed = useOwnDocuments(DocumentStatus.FAILED)
  const locked = useOwnDocuments(DocumentStatus.NEEDS_PASSWORD)
  const pending = pairs.isPending || failed.isPending || locked.isPending
  const pairList = pairs.data?.items ?? []
  const docs = [...(failed.data?.items ?? []), ...(locked.data?.items ?? [])]
  const nothing = !pending && pairList.length === 0 && docs.length === 0
  return (
    <div className={s.page}>
      <InboxHeader />
      {pending ? (
        <Skeleton rows={4} />
      ) : nothing && !pairs.isError && !failed.isError ? (
        <EmptyState tone="ok" title={t('empty')} />
      ) : (
        <div className={s.frame}>
          <div className={s.cols}>
            <div className={s.col}>
              <GroupHead title={t('duplex.title')} n={pairList.length} hint={t('duplex.hint')} />
              {pairs.isError ? (
                <ErrorState error={pairs.error} onRetry={() => void pairs.refetch()} inline />
              ) : (
                pairList.map((p) => <PairCard key={p.id} t={t} pair={p} />)
              )}
            </div>
            <div className={s.col}>
              <GroupHead title={t('failed.title')} n={docs.length} />
              {failed.isError ? (
                <ErrorState error={failed.error} onRetry={() => void failed.refetch()} inline />
              ) : (
                docs.length > 0 && <FailedList t={t} docs={docs} />
              )}
              <p className={s.private}>
                <Icon name="lock" size={14} />
                {t('private')}
              </p>
            </div>
          </div>
        </div>
      )}
    </div>
  )
}

function GroupHead({ title, n, hint }: { title: string; n: number; hint?: string }) {
  return (
    <div className={s.group}>
      <h2 className={s.groupTitle}>{title}</h2>
      <span className={s.badge}>{n}</span>
      {hint && <span className={s.hint}>{hint}</span>}
    </div>
  )
}

const CONF: Readonly<Record<DuplexConfidence, { key: 'high' | 'medium' | 'low'; tone: ChipTone }>> =
  {
    [DuplexConfidence.UNSPECIFIED]: { key: 'low', tone: 'warn' },
    [DuplexConfidence.HIGH]: { key: 'high', tone: 'ok' },
    [DuplexConfidence.MEDIUM]: { key: 'medium', tone: 'info' },
    [DuplexConfidence.LOW]: { key: 'low', tone: 'warn' },
  }

// One proposed pair (the mockup's decision card): the two scans, what the merge makes of them,
// how sure the order is, and «Склеить» (as proposed) or «Это разные…». Turning pages, dropping
// blank backs or flipping the order is the document page's full editor («Открыть»).
function PairCard({ t, pair }: { t: T; pair: DuplexPair }) {
  const titleId = useId()
  const refresh = useRefresh()
  const navigate = useNavigate()
  const errorText = useDescribeError()
  const { confirm, dialog } = useConfirm()
  const accept = useMutation(DocumentService.method.acceptDuplexPair, {
    onSuccess: (r) => {
      void refresh()
      const d = r.document
      if (d) {
        toast({ message: t('duplex.merged', { name: d.label || d.filename }), tone: 'ok' })
        navigate(documentPath(d.id))
      }
    },
  })
  const dismiss = useMutation(DocumentService.method.dismissDuplexPair, { onSuccess: refresh })
  const conf = CONF[pair.confidence]
  const order = pair.order === DuplexOrder.SAME ? 'same' : 'reversed'
  const err = accept.error ?? dismiss.error
  const busy = accept.isPending || dismiss.isPending
  const fronts = pair.fronts
  const backs = pair.backs
  return (
    <article className={s.card} aria-labelledby={titleId} data-testid="duplex-pair">
      <div className={s.cardHead}>
        <h3 id={titleId} className={s.cardTitle}>
          {t('duplex.card')}
        </h3>
        <Chip tone={conf.tone}>{t(`duplex.conf.${conf.key}`)}</Chip>
      </div>
      <div className={s.pair}>
        {[fronts, backs].map((d, i) =>
          d ? (
            <figure key={d.id} className={s.mini}>
              <span className={s.paper} aria-hidden="true">
                <i data-head={i === 0 ? '' : undefined} />
                <i />
                <i data-short="" />
                <i />
                <i />
              </span>
              <figcaption className={s.cap}>
                {t('duplex.page', { name: d.filename || d.title, n: d.pageCount })}
              </figcaption>
            </figure>
          ) : null,
        )}
      </div>
      <dl className={s.diff}>
        <dt>{t('duplex.files')}</dt>
        <dd>
          <span className={s.old}>{t('duplex.was')}</span>
          <Icon name="right" size={14} />
          <span className={s.new}>{t('duplex.will', { n: pair.pages })}</span>
        </dd>
        <dt>{t('duplex.order')}</dt>
        <dd>{t(`duplex.${order}`)}</dd>
        <dt>{t('duplex.sources')}</dt>
        <dd>{t('duplex.sourcesWill')}</dd>
      </dl>
      <div className={s.actions}>
        <Button
          variant="pri"
          isDisabled={busy}
          onPress={() =>
            accept.mutate({
              id: pair.id,
              order: pair.order === DuplexOrder.UNSPECIFIED ? DuplexOrder.REVERSED : pair.order,
              frontsSha256: fronts?.sha256 ?? '',
              backsSha256: backs?.sha256 ?? '',
            })
          }
          data-testid="duplex-merge"
        >
          {t('duplex.merge')}
        </Button>
        <Button
          isDisabled={busy}
          onPress={async () => {
            const ok = await confirm({
              title: t('duplex.apartTitle'),
              message: t('duplex.apartText'),
              confirmLabel: t('duplex.apartOk'),
            })
            if (ok) dismiss.mutate({ id: pair.id })
          }}
          data-testid="duplex-apart"
        >
          {t('duplex.apart')}
        </Button>
        {fronts && (
          <ButtonLink variant="ghost" href={documentPath(fronts.id)}>
            {t('duplex.open')}
          </ButtonLink>
        )}
      </div>
      {err && (
        <p className={s.error} role="alert">
          {t('act.failed', { reason: errorText(err) })}
        </p>
      )}
      {dialog}
    </article>
  )
}

// The caller's files that could not be read: «Повторить» queues the reading again; a locked PDF
// waits for its password, entered on the document's page.
function FailedList({ t, docs }: { t: T; docs: readonly Document[] }) {
  const refresh = useRefresh()
  const errorText = useDescribeError()
  const retry = useMutation(DocumentService.method.retryDocumentExtraction, {
    onSuccess: (r) => {
      void refresh()
      if (r.document)
        toast({ message: t('failed.retried', { name: r.document.label || r.document.filename }) })
    },
  })
  const failed = docs.filter((d) => d.status === DocumentStatus.FAILED)
  return (
    <section className={s.list} aria-label={t('failed.title')}>
      <ul className={s.rows}>
        {docs.map((d) => {
          const locked = d.status === DocumentStatus.NEEDS_PASSWORD
          return (
            <li key={d.id} className={s.row} data-testid="failed-doc">
              <span className={s.ico} data-tone={locked ? undefined : 'danger'} aria-hidden="true">
                <Icon name={locked ? 'lock' : 'alert'} size={16} />
              </span>
              <span className={s.body}>
                <span className={s.title}>{d.filename || d.label}</span>
                <span className={s.meta}>{t(locked ? 'failed.password' : 'failed.read')}</span>
              </span>
              <Chip tone={locked ? 'neutral' : 'danger'}>
                {t(locked ? 'failed.chipPassword' : 'failed.chipError')}
              </Chip>
              <span className={s.rowActions}>
                {locked ? (
                  <ButtonLink size="sm" href={documentPath(d.id)}>
                    {t('failed.password.enter')}
                  </ButtonLink>
                ) : (
                  <>
                    <Button
                      size="sm"
                      icon={<Icon name="refresh" size={14} />}
                      isDisabled={retry.isPending}
                      onPress={() => retry.mutate({ id: d.id })}
                      data-testid="failed-retry"
                    >
                      {t('failed.retry')}
                    </Button>
                    <ButtonLink size="sm" variant="ghost" href={documentPath(d.id)}>
                      {t('failed.open')}
                    </ButtonLink>
                  </>
                )}
              </span>
            </li>
          )
        })}
      </ul>
      {failed.length > 1 && (
        <div className={s.foot}>
          <Button
            size="sm"
            variant="ghost"
            isDisabled={retry.isPending}
            onPress={async () => {
              for (const d of failed) await retry.mutateAsync({ id: d.id }).catch(() => undefined)
            }}
            data-testid="failed-retry-all"
          >
            {t('failed.retryAll')}
          </Button>
        </div>
      )}
      {retry.error && (
        <p className={s.error} role="alert">
          {t('act.failed', { reason: errorText(retry.error) })}
        </p>
      )}
    </section>
  )
}
