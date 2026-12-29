import { useQueryClient } from '@tanstack/react-query'
import { useCallback } from 'react'
import { Visibility } from '../../gen/lifeholder/common/v1/scope_pb.ts'
import {
  type ActionInfo,
  type DryRunResult,
  FieldType,
  Origin,
  PipelineService,
  type Rule,
  type Run,
  RunStatus,
  type Step,
} from '../../gen/lifeholder/pipelines/v1/pipelines_pb.ts'
import type { Locale } from '../../i18n/messages.ts'
import { pipelinesKeys } from './keys.ts'
import { paramLabel } from './labels.ts'

// «Автоматизация» on lifeholder.pipelines.v1.PipelineService (rules, dry runs, the run journal,
// the catalogue); its proposals are decisions of lifeholder.actions.v1.ActionsService.

export type { ActionInfo, DryRunResult, Rule, Run, Step }
export { FieldType, Origin, PipelineService, RunStatus, Visibility }

// How many of the newest trigger events a dry run evaluates.
export const DRY_RUN_EVENTS = 200

export function useInvalidatePipelines(): () => Promise<unknown> {
  const queryClient = useQueryClient()
  return useCallback(
    () => queryClient.invalidateQueries({ queryKey: pipelinesKeys.all }),
    [queryClient],
  )
}

// Whose rule it is, from the caller's side.
export type Who = 'mine' | 'household' | 'partner'

export function ruleWho(r: Pick<Rule, 'isMine' | 'visibility'>): Who {
  if (!r.isMine) return 'partner'
  return r.visibility === Visibility.HOUSEHOLD ? 'household' : 'mine'
}

// The owner may change and delete their own rules except built-in ones (only switchable).
export function isEditable(r: Pick<Rule, 'isMine' | 'origin'>): boolean {
  return r.isMine && r.origin !== Origin.SYSTEM
}

// The name of a condition field's type as conditions spell it.
export function fieldTypeName(t: FieldType): string {
  switch (t) {
    case FieldType.STRING:
      return 'string'
    case FieldType.INT:
      return 'int'
    case FieldType.NUMBER:
      return 'number'
    case FieldType.BOOL:
      return 'bool'
    case FieldType.TIME:
      return 'time'
    case FieldType.STRING_LIST:
      return 'string[]'
  }
  return '?'
}

export function runStatusName(s: RunStatus): 'matched' | 'failed' | 'loop_cut' | undefined {
  switch (s) {
    case RunStatus.MATCHED:
      return 'matched'
    case RunStatus.FAILED:
      return 'failed'
    case RunStatus.LOOP_CUT:
      return 'loop_cut'
  }
  return undefined
}

// Compact one-line view of a step's params for lists ("lh/receipt", "Название: …").
export function paramsSummary(
  locale: Locale,
  params: Readonly<Record<string, unknown>> | undefined,
): string {
  const entries = Object.entries(params ?? {})
  if (entries.length === 1) return valueText(entries[0]?.[1])
  return entries.map(([k, v]) => `${paramLabel(locale, k)}: ${valueText(v)}`).join(' · ')
}

function valueText(v: unknown): string {
  return typeof v === 'string' ? v : JSON.stringify(v)
}
