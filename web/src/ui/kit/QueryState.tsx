import { type ReactNode, useSyncExternalStore } from 'react'
import { useDescribeError } from '../../i18n/errors.ts'
import { useT } from '../../i18n/I18nProvider.tsx'
import { Icon } from '../icons.tsx'
import { Button } from './Button.tsx'
import { kitMessages } from './messages.ts'
import './QueryState.css'

interface StateProps {
  title: ReactNode
  message?: ReactNode
  // A short machine line under the text («ошибка 503 · 09:41»).
  code?: ReactNode
  icon?: ReactNode
  tone?: 'ok' | 'danger' | 'offline'
  actions?: ReactNode
  // One row inside a card instead of a centred block.
  inline?: boolean
  role?: 'status' | 'alert'
}

function State({ title, message, code, icon, tone, actions, inline, role }: StateProps) {
  return (
    <div className="kit-query-state-state" data-inline={inline ? '' : undefined} role={role}>
      {icon && (
        <span className="kit-query-state-icon" data-tone={tone} aria-hidden="true">
          {icon}
        </span>
      )}
      <div className="kit-query-state-text">
        <p className="kit-query-state-title">{title}</p>
        {message && <p className="kit-query-state-message">{message}</p>}
        {code && <p className="kit-query-state-code">{code}</p>}
      </div>
      {actions && <div className="kit-query-state-actions">{actions}</div>}
    </div>
  )
}

export function EmptyState(props: Omit<StateProps, 'role'>) {
  return <State icon={<Icon name="box" size={22} />} {...props} />
}

export function ErrorState({
  error,
  onRetry,
  title,
  inline,
}: {
  error: unknown
  onRetry?: () => void
  title?: ReactNode
  inline?: boolean
}) {
  const t = useT(kitMessages)
  const describeError = useDescribeError()
  return (
    <State
      role="alert"
      tone="danger"
      inline={inline ?? false}
      icon={<Icon name="alert" size={22} />}
      title={title ?? t('kit.error')}
      message={describeError(error)}
      actions={
        onRetry && (
          <Button size="sm" icon={<Icon name="refresh" size={16} />} onPress={onRetry}>
            {t('kit.retry')}
          </Button>
        )
      }
    />
  )
}

export function OfflineState({ onRetry, inline }: { onRetry?: () => void; inline?: boolean }) {
  const t = useT(kitMessages)
  return (
    <State
      role="status"
      tone="offline"
      inline={inline ?? true}
      icon={<Icon name="offline" size={22} />}
      title={t('kit.offline')}
      message={t('kit.offlineText')}
      actions={
        onRetry && (
          <Button size="sm" onPress={onRetry}>
            {t('kit.retry')}
          </Button>
        )
      }
    />
  )
}

// Placeholder rows while a list loads (ds.css .skel-row): busy for assistive tech, which hears
// «Загрузка…» once instead of the shapes.
export function Skeleton({ rows = 3, label }: { rows?: number; label?: string }) {
  const t = useT(kitMessages)
  return (
    <div
      className="kit-query-state-skeleton"
      role="status"
      aria-busy="true"
      aria-label={label ?? t('kit.loading')}
    >
      {Array.from({ length: rows }, (_, i) => (
        // biome-ignore lint/suspicious/noArrayIndexKey: identical placeholder rows.
        <div key={i} className="kit-query-state-row" aria-hidden="true">
          <span className="kit-query-state-bar" data-kind="circle" />
          <span className="kit-query-state-lines">
            <span className="kit-query-state-bar" data-kind="long" />
            <span className="kit-query-state-bar" data-kind="short" />
          </span>
          <span className="kit-query-state-bar" data-kind="amount" />
        </div>
      ))}
    </div>
  )
}

function subscribeOnline(cb: () => void) {
  window.addEventListener('online', cb)
  window.addEventListener('offline', cb)
  return () => {
    window.removeEventListener('online', cb)
    window.removeEventListener('offline', cb)
  }
}

export function useOnline(): boolean {
  return useSyncExternalStore(
    subscribeOnline,
    () => navigator.onLine,
    () => true,
  )
}

// The part of a TanStack query QueryState reads.
export interface QueryLike<T> {
  data: T | undefined
  isPending: boolean
  isError: boolean
  error: unknown
  refetch: () => unknown
  // 'paused': offline, the fetch waits for the network.
  fetchStatus?: 'fetching' | 'paused' | 'idle'
}

export interface QueryStateProps<T> {
  query: QueryLike<T>
  children: (data: T) => ReactNode
  isEmpty?: (data: T) => boolean
  // What an empty result says; it may carry the first action («Фото чека»).
  empty?: Omit<StateProps, 'role'>
  // Loading placeholder; a Skeleton by default.
  loading?: ReactNode
  errorTitle?: ReactNode
  inline?: boolean
}

// One way to show a query's states (PLAN 0.7, replaces LoadState and the pages' own «Загрузка…»):
// skeleton while it loads, offline when it waits for the network, the error with «Повторить»,
// the empty state, else the data. Data already on screen stays when a refetch fails.
export function QueryState<T>({
  query,
  children,
  isEmpty,
  empty,
  loading,
  errorTitle,
  inline,
}: QueryStateProps<T>) {
  const t = useT(kitMessages)
  const online = useOnline()
  const retry = () => void query.refetch()
  if (query.data === undefined) {
    if (query.isPending && (query.fetchStatus === 'paused' || !online)) {
      return <OfflineState onRetry={retry} inline={inline ?? true} />
    }
    if (query.isPending) return <>{loading ?? <Skeleton />}</>
    if (query.isError) {
      return (
        <ErrorState
          error={query.error}
          onRetry={retry}
          {...(errorTitle === undefined ? {} : { title: errorTitle })}
          {...(inline === undefined ? {} : { inline })}
        />
      )
    }
    return null
  }
  if (isEmpty?.(query.data)) {
    return <EmptyState title={t('kit.empty')} inline={inline ?? false} {...empty} />
  }
  return <>{children(query.data)}</>
}
