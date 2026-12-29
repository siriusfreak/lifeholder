import './WorkdaySummary.css'
import type { UseQueryResult } from '@tanstack/react-query'
import type { ReactNode } from 'react'
import { Visibility } from '../../gen/lifeholder/common/v1/scope_pb.ts'
import { useDescribeError } from '../../i18n/errors.ts'
import type { TFunction } from '../../i18n/I18nProvider.tsx'
import type { MessageKey } from '../../i18n/messages.ts'
import { SegmentedControl } from '../../ui/kit/SegmentedControl.tsx'
import type { ConnectionName } from './work.ts'
import { workMessages } from './workI18n.ts'

export type WorkT = TFunction<MessageKey<typeof workMessages>>

const CONNECTION_CHIP: Record<ConnectionName, string> = {
  connected: 'teal',
  not_connected: 'gray',
  needs_reauth: 'amber',
}

// Whether the Google connection grants this integration's scope.
export function ConnectionChip({ t, connection }: { t: WorkT; connection: ConnectionName }) {
  return (
    <span className={`chip ${CONNECTION_CHIP[connection]}`} data-testid="connection-chip">
      {t(`conn.${connection}`)}
    </span>
  )
}

// Segmented control "Личные | Общие" (Settings.dc.html).
export function VisibilitySeg({
  t,
  value,
  onChange,
  testId,
  label,
}: {
  t: WorkT
  value: Visibility
  onChange: (v: Visibility) => void
  testId: string
  label: string
}) {
  const name = (v: Visibility) => (v === Visibility.HOUSEHOLD ? 'household' : 'private')
  return (
    <SegmentedControl
      label={label}
      size="sm"
      testId={testId}
      options={(['private', 'household'] as const).map((n) => ({
        value: n,
        label: t(n === 'private' ? 'drive.private' : 'drive.household'),
        testId: `${testId}-${n}`,
      }))}
      value={name(value)}
      onChange={(n) => onChange(n === 'household' ? Visibility.HOUSEHOLD : Visibility.PRIVATE)}
    />
  )
}

// Loading / error (with retry) / data for one query.
export function LoadState<T>({
  t,
  query,
  testId,
  children,
}: {
  t: WorkT
  query: UseQueryResult<T>
  testId: string
  children: (data: T) => ReactNode
}) {
  const errorText = useDescribeError(workMessages)
  if (query.isPending) {
    return (
      <div className="empty" role="status" data-testid={`${testId}-loading`}>
        {t('form.loading')}
      </div>
    )
  }
  if (query.isError) {
    return (
      <div className="notice error" role="alert" data-testid={`${testId}-error`}>
        <span className="wp-error-text">{t('form.error', { reason: errorText(query.error) })}</span>
        <button type="button" className="btn" onClick={() => void query.refetch()}>
          {t('form.retry')}
        </button>
      </div>
    )
  }
  return <>{children(query.data)}</>
}
