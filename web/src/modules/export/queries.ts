import { timestampDate } from '@bufbuild/protobuf/wkt'
import { useQueryClient } from '@tanstack/react-query'
import { useCallback } from 'react'
import { enumName } from '../../api/restShape.ts'
import { svcKey } from '../../api/rpcKeys.ts'
import {
  ExportService,
  Lang,
  Preset,
  PresetSchema,
  type Run,
  Status,
  StatusSchema,
} from '../../gen/lifeholder/export/v1/export_pb.ts'

// «Экспорт архива» on lifeholder.export.v1: the service, the short names the messages are keyed
// by (preset.full, run.status.done) and the refresh after a change. The server answers with the
// caller's own runs only (export archives are per person); the page shows exactly those.

export type { Run }
export { ExportService, Lang, Preset, Status }

export type PresetName = 'full' | 'tax_advisor'
export type StatusName = 'queued' | 'running' | 'done' | 'failed' | 'expired'

export const presetName = (p: Preset): PresetName =>
  (enumName(PresetSchema, p) || 'full') as PresetName
export const statusName = (s: Status): StatusName =>
  (enumName(StatusSchema, s) || 'queued') as StatusName

// A run in the making: the page polls until it ends (the export.updated event also refreshes it).
export function isActive(r: Run): boolean {
  return r.status === Status.QUEUED || r.status === Status.RUNNING
}

// The archive stays a plain HTTP download (ARCH-V2 §2.5): a link the browser streams to disk, no
// blob in page memory and no RPC in between.
export function downloadUrl(id: string): string {
  return `/api/export/runs/${encodeURIComponent(id)}/download`
}

export function tsIso(t: Run['createdAt']): string | undefined {
  return t ? timestampDate(t).toISOString() : undefined
}

export function useInvalidateExport(): () => Promise<void> {
  const queryClient = useQueryClient()
  return useCallback(
    () => queryClient.invalidateQueries({ queryKey: svcKey(ExportService) }),
    [queryClient],
  )
}
