import { useMutation, useQuery } from '@connectrpc/connect-query'
import type { ReactNode } from 'react'
import { useNavigate } from 'react-router'
import { useDescribeError } from '../../i18n/errors.ts'
import { type TFunction, useLocale, useT } from '../../i18n/I18nProvider.tsx'
import type { MessageKey } from '../../i18n/messages.ts'
import { Chip } from '../../ui/kit/Chip.tsx'
import { question, useConfirm } from '../../ui/kit/Dialog.tsx'
import { type Kpi, KpiStrip } from '../../ui/kit/KpiStrip.tsx'
import { ErrorState, Skeleton } from '../../ui/kit/QueryState.tsx'
import { type RecordColumn, type RecordDecision, RecordList } from '../../ui/kit/RecordTracker.tsx'
import { documentPath, useDocState } from '../../ui/viewer/docLink.tsx'
import { DataHeader } from '../export/DataHeader.tsx'
import { messages } from './i18n.ts'
import {
  Condition,
  conditionName,
  type Item,
  type Overview,
  RetentionService,
  ruleName,
  useInvalidateRetention,
} from './queries.ts'
import s from './retention.module.css'

type T = TFunction<MessageKey<typeof messages>>
type Fmt = ReturnType<typeof useLocale>['fmt']

// «Система → Экспорт и хранение → Хранить до» (§9.52) on lifeholder.retention.v1: the counts on
// top, then the papers that may be shredded now (each marked after a confirmation), those never to
// shred, those to keep until a day, the shredded ones (with undo) and the rules with their laws.
// A row opens the document. Only papers with a digital copy and a recorded place are offered.
export function RetentionPage() {
  const t = useT(messages)
  const q = useQuery(RetentionService.method.getRetention, {})
  const o = q.data
  return (
    <div className={s.page} data-testid="retention-page">
      <DataHeader title={t('page.title')} lead={t('page.lead')} />
      {q.isPending ? (
        <Skeleton rows={5} label={t('loading')} />
      ) : q.isError ? (
        <ErrorState error={q.error} onRetry={() => void q.refetch()} />
      ) : o ? (
        <Body t={t} o={o} />
      ) : null}
    </div>
  )
}

function Body({ t, o }: { t: T; o: Overview }) {
  const { fmt } = useLocale()
  const navigate = useNavigate()
  const docState = useDocState()
  const errorText = useDescribeError()
  const invalidate = useInvalidateRetention()
  const shred = useMutation(RetentionService.method.markShredded)
  const undo = useMutation(RetentionService.method.undoShredded)
  const { confirm, dialog } = useConfirm()
  const open = (id: string) => void navigate(documentPath(id), { state: docState })
  const noPaper = o.noPaper > 0

  const askShred = (it: Item) =>
    void confirm({
      ...question(t('may.confirm', { title: it.title })),
      confirmLabel: t('may.yes'),
      tone: 'default',
      onConfirm: async () => {
        await shred.mutateAsync({ id: it.documentId })
        await invalidate()
      },
    })

  const kpis: Kpi[] = [
    { id: 'may', label: t('kpi.may'), value: o.mayShred.length, testId: 'ret-may-count' },
    { id: 'never', label: t('kpi.never'), value: o.never.length, testId: 'ret-never-count' },
    { id: 'keep', label: t('kpi.keep'), value: o.keep.length, testId: 'ret-keep-count' },
    {
      id: 'shredded',
      label: t('kpi.shredded'),
      value: o.shredded.length,
      testId: 'ret-shredded-count',
    },
  ]
  const base = baseColumns(t, fmt)

  return (
    <>
      <KpiStrip label={t('kpi.label')} items={kpis} columns={4} />
      {noPaper && (
        <p className={s.notice} data-testid="ret-no-paper">
          {t('notes.noPaper', { count: o.noPaper })}
        </p>
      )}
      <Section
        t={t}
        title={t('may.title')}
        testId="ret-may"
        rowTestId="ret-may-item"
        rows={o.mayShred}
        empty={noPaper ? t('may.emptyNoPaper') : t('may.empty')}
        columns={base}
        onOpen={open}
        keyboard
        decisions={(it) => [
          {
            label: t('may.shred'),
            onPress: () => askShred(it),
            primary: true,
            isDisabled: shred.isPending,
            testId: 'ret-shred',
          },
        ]}
      />
      <Section
        t={t}
        title={t('never.title')}
        testId="ret-never"
        rowTestId="ret-never-item"
        rows={o.never}
        empty={t('never.empty')}
        columns={[
          base[0] as RecordColumn<Item>,
          {
            id: 'where',
            label: t('col.where'),
            width: 'md',
            render: (it) => it.location || <span className={s.muted}>{t('never.noPaper')}</span>,
          },
        ]}
        onOpen={open}
      />
      <Section
        t={t}
        title={t('keep.title')}
        testId="ret-keep"
        rowTestId="ret-keep-item"
        rows={o.keep}
        empty={noPaper ? t('keep.emptyNoPaper') : t('keep.empty')}
        columns={base}
        onOpen={open}
      />
      {o.shredded.length > 0 && (
        <Section
          t={t}
          title={t('shredded.title')}
          testId="ret-shredded"
          rowTestId="ret-shredded-item"
          rows={o.shredded}
          empty=""
          columns={[
            base[0] as RecordColumn<Item>,
            {
              id: 'by',
              label: t('col.shredded'),
              width: 'md',
              render: (it) =>
                it.shredded ? (
                  <span data-testid="ret-shredded-by">
                    {it.shredded.byMe
                      ? t('shredded.byMe', { date: dateText(fmt, it.shredded.on) })
                      : t('shredded.by', {
                          date: dateText(fmt, it.shredded.on),
                          name: it.shredded.byName,
                        })}
                  </span>
                ) : null,
            },
          ]}
          onOpen={open}
          decisions={(it) => [
            {
              label: t('shredded.undo'),
              isDisabled: undo.isPending,
              onPress: () =>
                void undo
                  .mutateAsync({ id: it.documentId })
                  .then(invalidate)
                  .catch(() => undefined),
              testId: 'ret-undo',
            },
          ]}
        />
      )}
      {undo.isError && (
        <p className={s.error} role="alert">
          {t('failed', { reason: errorText(undo.error) })}
        </p>
      )}
      {(o.noRule > 0 || o.noCopy > 0) && (
        <div className={s.notice} data-testid="ret-notes">
          {o.noRule > 0 && <p>{t('notes.noRule', { count: o.noRule })}</p>}
          {o.noCopy > 0 && <p>{t('notes.noCopy', { count: o.noCopy })}</p>}
        </div>
      )}
      <details className={s.rules} data-testid="ret-rules">
        <summary>{t('rules.title')}</summary>
        <ul>
          {o.rules.map((r) => {
            const name = ruleName(r.code)
            return (
              <li key={r.code}>
                <strong>{name ? t(`rule.${name}`) : ''}</strong>
                <span className={s.muted}> — {r.source}</span>
              </li>
            )
          })}
        </ul>
      </details>
      {dialog}
    </>
  )
}

function Section({
  t,
  title,
  testId,
  rowTestId,
  rows,
  empty,
  columns,
  onOpen,
  decisions,
  keyboard = false,
}: {
  t: T
  title: string
  testId: string
  rowTestId: string
  rows: readonly Item[]
  empty: string
  columns: readonly RecordColumn<Item>[]
  onOpen: (id: string) => void
  decisions?: (it: Item) => readonly RecordDecision[]
  keyboard?: boolean
}) {
  return (
    <div className={s.section} data-testid={testId}>
      <h2 className={s.title}>
        {title} <span className={s.count}>{rows.length}</span>
      </h2>
      <RecordList<Item>
        label={title}
        rows={rows}
        rowKey={(it) => it.documentId}
        rowTestId={rowTestId}
        titleLabel={t('col.document')}
        title={(it) => it.title}
        sub={(it) => <ItemSub t={t} it={it} />}
        rowName={(it) => it.title}
        columns={columns}
        onOpen={onOpen}
        keyboard={keyboard}
        {...(decisions ? { decisions } : {})}
        status={rows.length === 0 ? <p className={s.empty}>{empty}</p> : undefined}
      />
    </div>
  )
}

function ItemSub({ t, it }: { t: T; it: Item }) {
  const { fmt } = useLocale()
  const line = [it.issuer, it.docDate ? dateText(fmt, it.docDate) : ''].filter(Boolean).join(' · ')
  return (
    <span className={s.sub}>
      {it.shared && <Chip tone="info">{t('item.shared')}</Chip>}
      {line}
    </span>
  )
}

function dateText(fmt: Fmt, v: string | undefined): string {
  return v ? fmt.date(v) : ''
}

// untilText says until when (and on what) the paper waits.
function untilText(t: T, fmt: Fmt, it: Item): string {
  const parts: string[] = []
  if (it.keepUntil) {
    const latest =
      it.condition === Condition.BESCHEID_MISSING || it.condition === Condition.VORBEHALT
    parts.push(t(latest ? 'keep.untilLatest' : 'keep.until', { date: fmt.date(it.keepUntil) }))
  }
  const cond = it.condition ? conditionName(it.condition) : ''
  if (cond) parts.push(t(`cond.${cond}`, { year: it.year ?? '' }))
  return parts.join(' · ')
}

function baseColumns(t: T, fmt: Fmt): RecordColumn<Item>[] {
  return [
    {
      id: 'rule',
      label: t('col.rule'),
      width: 'lg',
      render: (it) => {
        const name = it.rule ? ruleName(it.rule) : ''
        return name ? t(`rule.${name}`) : ''
      },
    },
    {
      id: 'until',
      label: t('col.until'),
      width: 'md',
      render: (it): ReactNode => untilText(t, fmt, it) || '—',
    },
    {
      id: 'where',
      label: t('col.where'),
      width: 'md',
      priority: 'low',
      render: (it) => it.location || '—',
    },
  ]
}
