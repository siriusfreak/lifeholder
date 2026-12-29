import { Fragment } from 'react'
import type { RunSummary } from '../../gen/lifeholder/history/v1/history_pb.ts'
import { useT } from '../../i18n/I18nProvider.tsx'
import { historyMessages } from './i18n.ts'

const PARTS = ['rows', 'updates', 'inserts', 'deletes'] as const

// RunCounts says how many records a run touched. Each «label: n» pair stays on one line; on a
// narrow row the pairs wrap as units, so a count never lands alone on the next line.
export function RunCounts({
  run,
  className,
  testId,
}: {
  run: Pick<RunSummary, (typeof PARTS)[number]>
  className?: string
  testId?: string
}) {
  const t = useT(historyMessages)
  return (
    <span className={className} data-testid={testId}>
      {PARTS.map((k, i) => (
        <Fragment key={k}>
          {i > 0 && ' · '}
          <span className="hist-count">{t(`run.count.${k}`, { n: run[k] })}</span>
        </Fragment>
      ))}
    </span>
  )
}
