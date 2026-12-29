import { useInfiniteQuery, useQuery } from '@connectrpc/connect-query'
import { type ReactNode, useEffect, useMemo } from 'react'
import { listScope } from '../../api/listScope.ts'
import { useScope } from '../../app/scope.tsx'
import {
  type EmailSummary,
  type Extraction,
  ExtractionKind,
  MailService,
  type MonthCount,
} from '../../gen/lifeholder/mail/v1/mail_pb.ts'
import { useLocale } from '../../i18n/I18nProvider.tsx'
import { Icon } from '../../ui/icons.tsx'
import { Button, IconButton } from '../../ui/kit/Button.tsx'
import { Chip } from '../../ui/kit/Chip.tsx'
import { ErrorState, Skeleton } from '../../ui/kit/QueryState.tsx'
import s from './mail.module.css'
import {
  beforeOfMonth,
  dayHeading,
  groupByDay,
  monthLabel,
  type RelativeWords,
  rowWhen,
} from './mailDates.ts'
import {
  BankChip,
  extractionWhen,
  factsOf,
  iso,
  isShared,
  type Key,
  KindChip,
  money,
  type T,
  useBankStatuses,
  ValidityChip,
  XKindChip,
} from './parts.tsx'
import { cleanSnippet } from './snippet.ts'
import { EXTRACTION_KIND, emailView, type MailView } from './views.ts'

const PAGE = 100

export interface ListProps {
  t: T
  view: MailView
  month: string | null
  onMonth: (month: string | null) => void
  selected: string | null
  onSelect: (id: string) => void
  // The ids of the rows on screen, in order (J/K walk them).
  onIds: (ids: readonly string[]) => void
}

function words(t: T): RelativeWords {
  return { today: t('when.today'), yesterday: t('when.yesterday') }
}

// The caller's own messages, newest first, under day headings (papers/inbox-mail.html, left pane).
export function EmailList({ t, view, month, onMonth, selected, onSelect, onIds }: ListProps) {
  const req = {
    view: emailView(view),
    before: month ? beforeOfMonth(month) : '',
    pageSize: PAGE,
    pageToken: '',
  }
  const q = useInfiniteQuery(MailService.method.listEmails, req, {
    pageParamKey: 'pageToken',
    getNextPageParam: (last) => last.page?.nextPageToken || undefined,
  })
  const months = useQuery(MailService.method.listEmailMonths, { view: req.view })
  const items = useMemo(() => (q.data?.pages ?? []).flatMap((p) => p.items), [q.data])
  useIds(items, onIds)
  return (
    <Pane
      t={t}
      label={t('mail.listLabel')}
      months={months.data?.items}
      month={month}
      onMonth={onMonth}
      q={q}
      count={items.length}
      empty={t(
        month ? 'mail.empty.month' : view === 'all' ? 'mail.empty.all' : 'mail.empty.triage',
      )}
    >
      <Days
        t={t}
        items={items}
        whenOf={(e) => iso(e.receivedAt)}
        row={(e) => (
          <Row selected={e.id === selected} onPress={() => onSelect(e.id)} strong={!e.done}>
            <EmailRow t={t} e={e} />
          </Row>
        )}
      />
    </Pane>
  )
}

// The receipts, orders, offers or invoices found in the mail (shareable: the header's scope).
export function ExtractionList({ t, view, month, onMonth, selected, onSelect, onIds }: ListProps) {
  const { scope } = useScope()
  const kind = EXTRACTION_KIND[view] ?? ExtractionKind.RECEIPT
  const req = {
    kind,
    scope: listScope[scope],
    before: month ? beforeOfMonth(month) : '',
    pageSize: PAGE,
    pageToken: '',
  }
  const q = useInfiniteQuery(MailService.method.listExtractions, req, {
    pageParamKey: 'pageToken',
    getNextPageParam: (last) => last.page?.nextPageToken || undefined,
  })
  const months = useQuery(MailService.method.listExtractionMonths, {
    kind,
    scope: listScope[scope],
  })
  const items = useMemo(() => (q.data?.pages ?? []).flatMap((p) => p.items), [q.data])
  useIds(items, onIds)
  const bank = useBankStatuses(
    view === 'receipts' || view === 'invoices'
      ? items.filter((x) => x.total?.amount).map((x) => x.id)
      : [],
  )
  return (
    <Pane
      t={t}
      label={t(`tab.${view}` as Key)}
      months={months.data?.items}
      month={month}
      onMonth={onMonth}
      q={q}
      count={items.length}
      empty={t((month ? 'mail.empty.month' : `mail.empty.${view}`) as Key)}
    >
      <Days
        t={t}
        items={items}
        whenOf={extractionWhen}
        row={(x) => (
          <Row selected={x.id === selected} onPress={() => onSelect(x.id)}>
            <ExtractionRow t={t} x={x} bank={<BankChip t={t} status={bank.get(x.id)} />} />
          </Row>
        )}
      />
    </Pane>
  )
}

function useIds(items: readonly { id: string }[], onIds: (ids: readonly string[]) => void) {
  const key = items.map((x) => x.id).join(',')
  // biome-ignore lint/correctness/useExhaustiveDependencies: the ids change only with key.
  useEffect(() => onIds(items.map((x) => x.id)), [key, onIds])
}

interface PagedQuery {
  isPending: boolean
  isError: boolean
  error: unknown
  refetch: () => unknown
  hasNextPage: boolean
  isFetchingNextPage: boolean
  fetchNextPage: () => unknown
}

function Pane({
  t,
  label,
  months,
  month,
  onMonth,
  q,
  count,
  empty,
  children,
}: {
  t: T
  label: string
  months: readonly MonthCount[] | undefined
  month: string | null
  onMonth: (month: string | null) => void
  q: PagedQuery
  count: number
  empty: string
  children: ReactNode
}) {
  return (
    <section className={s.pane} aria-label={label} data-testid="mail-list">
      <div className={s.tools}>
        <MonthJumper t={t} months={months} month={month} onMonth={onMonth} />
      </div>
      {q.isPending ? (
        <Skeleton rows={6} label={t('mail.loading')} />
      ) : q.isError ? (
        <ErrorState error={q.error} onRetry={() => void q.refetch()} inline />
      ) : count === 0 ? (
        <p className={s.empty} data-testid="mail-empty">
          {empty}
        </p>
      ) : (
        children
      )}
      {q.hasNextPage && (
        <div className={s.foot} data-testid="mail-more">
          <span>{t('mail.shown', { n: count })}</span>
          <Button
            size="sm"
            variant="link"
            isDisabled={q.isFetchingNextPage}
            onPress={() => void q.fetchNextPage()}
            data-testid="mail-load-more"
          >
            {q.isFetchingNextPage ? t('mail.loadingMore') : t('mail.loadMore')}
          </Button>
        </div>
      )}
    </section>
  )
}

// Rows under day headings («Сегодня», «Вчера», «Понедельник, 17 ноября»).
function Days<I extends { id: string }>({
  t,
  items,
  whenOf,
  row,
}: {
  t: T
  items: readonly I[]
  whenOf: (item: I) => string
  row: (item: I) => ReactNode
}) {
  const { locale } = useLocale()
  return (
    <div className={s.days}>
      {groupByDay(items, whenOf).map((g) => (
        <section key={g.key} className={s.day} data-testid="mail-day" data-day={g.key}>
          <h3 className={s.dayHead}>{dayHeading(g.key, locale, words(t))}</h3>
          <ul className={s.rows}>
            {g.items.map((item) => (
              <li key={item.id}>{row(item)}</li>
            ))}
          </ul>
        </section>
      ))}
    </div>
  )
}

function Row({
  selected,
  strong,
  onPress,
  children,
}: {
  selected: boolean
  strong?: boolean
  onPress: () => void
  children: ReactNode
}) {
  return (
    <button
      type="button"
      className={s.row}
      aria-current={selected ? 'true' : undefined}
      data-strong={strong ? '' : undefined}
      data-testid="mail-row"
      onClick={onPress}
    >
      {children}
    </button>
  )
}

function When({ t, when }: { t: T; when: string }) {
  const { locale } = useLocale()
  if (!when) return null
  return (
    <time className={s.when} dateTime={when} data-testid="mail-when">
      {rowWhen(when, locale, words(t))}
    </time>
  )
}

function initial(name: string): string {
  return (name.trim()[0] ?? '·').toUpperCase()
}

function EmailRow({ t, e }: { t: T; e: EmailSummary }) {
  const { fmt } = useLocale()
  const x = e.extractions[0]
  const who = e.fromName || e.fromAddr
  return (
    <>
      <span className={s.ico} aria-hidden="true">
        {initial(who)}
      </span>
      <span className={s.body}>
        <span className={s.title}>{who}</span>
        <span className={s.meta}>{e.subject}</span>
        <span className={s.sub}>{(x && factsOf(t, fmt, x)) || cleanSnippet(e.snippet)}</span>
      </span>
      <span className={s.end}>
        <When t={t} when={iso(e.receivedAt)} />
        {x && money(fmt, x) && <span className={s.amt}>{money(fmt, x)}</span>}
        {e.done ? <Chip tone="ok">{t('row.done')}</Chip> : <KindChip t={t} kind={e.kind} />}
        {x?.validUntil && <ValidityChip t={t} until={x.validUntil} />}
      </span>
    </>
  )
}

function ExtractionRow({ t, x, bank }: { t: T; x: Extraction; bank: ReactNode }) {
  const { fmt } = useLocale()
  return (
    <>
      <span className={s.ico} aria-hidden="true">
        {initial(x.merchant)}
      </span>
      <span className={s.body}>
        <span className={s.title}>{x.merchant}</span>
        {x.source && <span className={s.meta}>{x.source.subject}</span>}
        <span className={s.sub}>
          {[
            factsOf(t, fmt, x),
            x.isMine ? '' : t('x.fromMailOf', { name: x.ownerName }),
            isShared(x) ? t('x.shared') : '',
          ]
            .filter(Boolean)
            .join(' · ')}
        </span>
      </span>
      <span className={s.end}>
        <When t={t} when={extractionWhen(x)} />
        {money(fmt, x) && <span className={s.amt}>{money(fmt, x)}</span>}
        <XKindChip t={t} kind={x.kind} />
        {bank}
        {(x.source?.documents.length ?? 0) > 0 && <Chip>{t('md.fileChip')}</Chip>}
        <ValidityChip t={t} until={x.validUntil} />
      </span>
    </>
  )
}

// ‹ [Октябрь 2026 · 812 ▾] ›: starts the list at the end of a month that has mail; «Сначала
// новые» goes back to the top.
function MonthJumper({
  t,
  months,
  month,
  onMonth,
}: {
  t: T
  months: readonly MonthCount[] | undefined
  month: string | null
  onMonth: (month: string | null) => void
}) {
  const { locale } = useLocale()
  const list = months ?? []
  if (list.length === 0 && month === null) return null
  // A month from the URL that is not in the list (still loading, or no mail any more) shows as
  // chosen without a count.
  const options: { month: string; count?: number }[] = [...list]
  if (month && !list.some((m) => m.month === month)) options.push({ month })
  options.sort((a, b) => (a.month < b.month ? 1 : -1))
  const current = month ?? list[0]?.month ?? ''
  const older = options.find((m) => m.month < current)?.month ?? null
  const later = options.filter((m) => m.month > current)
  const newer = later.length > 0 ? (later[later.length - 1]?.month ?? null) : null
  return (
    // biome-ignore lint/a11y/useSemanticElements: a fieldset would break the inline control layout; role=group carries the same meaning.
    <div className={s.months} role="group" aria-label={t('month.label')}>
      <IconButton
        size="sm"
        label={t('month.older')}
        icon={<Icon name="back" size={16} />}
        isDisabled={older === null}
        onPress={() => onMonth(older)}
        data-testid="mail-month-older"
      />
      <select
        className={s.select}
        aria-label={t('month.label')}
        value={month ?? ''}
        data-testid="mail-month"
        onChange={(e) => onMonth(e.target.value || null)}
      >
        <option value="">{t('month.latest')}</option>
        {options.map((m) => (
          <option key={m.month} value={m.month}>
            {m.count === undefined
              ? monthLabel(m.month, locale)
              : t('month.option', { month: monthLabel(m.month, locale), n: m.count })}
          </option>
        ))}
      </select>
      <IconButton
        size="sm"
        label={t('month.newer')}
        icon={<Icon name="right" size={16} />}
        isDisabled={month === null}
        onPress={() => onMonth(newer)}
        data-testid="mail-month-newer"
      />
    </div>
  )
}
