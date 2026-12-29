import { useCallback } from 'react'
import { useLocale, useT } from '../../i18n/I18nProvider.tsx'
import { COLUMN_LABELS } from './columns.ts'
import { humanizeColumn } from './format.ts'
import { type HistoryKey, historyMessages } from './i18n.ts'

const has = (key: string): key is HistoryKey => key in historyMessages.ru

// useColumnName names a changed column («Категория») in the UI locale; a column nobody named yet is
// humanised («Epc checked at»), never shown as its raw database name.
export function useColumnName(): (column: string) => string {
  const { locale } = useLocale()
  return useCallback(
    (column) => {
      const label = Object.hasOwn(COLUMN_LABELS, column) ? COLUMN_LABELS[column] : undefined
      return label ? label[locale] : humanizeColumn(column)
    },
    [locale],
  )
}

// RunLabel is what a run label says: who (an MCP client or not), the area («finance», null when
// unknown) and what kind of run it was.
export interface RunLabel {
  mcp: boolean
  area: string | null
  kind: HistoryKey
}

// An RPC procedure (/lifeholder.<area>.v1.<X>Service/<Method>): the package names the area, the
// method's leading verb the kind of edit.
const PROCEDURE = /^\/lifeholder\.([a-z_]+)\.v\d+\.[A-Za-z]+\/([A-Z][a-z]*)/
const ROUTE = /^([A-Z]+)\s+\/(?:api\/)?([a-z_]+)/
// An MCP client's write: «mcp» for a direct tool call, «mcp <procedure>» for one through the agent
// server, «mcp:<kind>» for a plan it applied and «mcp:revert:<kind>» for one it undid.
const MCP = /^mcp(?:(:revert)?:([a-z_]+))?(?![a-z_])/

function procedureKind(verb: string): HistoryKey {
  if (verb === 'Delete' || verb === 'Remove') return 'label.delete'
  if (['Update', 'Set', 'Patch', 'Edit', 'Rename', 'Mark', 'Move'].includes(verb))
    return 'label.edit'
  return 'label.create'
}

// parseRunLabel reads a run label — a route pattern («PATCH /api/finance/transactions/{id}»), an
// RPC procedure («/lifeholder.tasks.v1.TaskService/UpdateTask»), an MCP label or a job kind
// («finance.categorize»).
export function parseRunLabel(label: string): RunLabel {
  const mcp = MCP.exec(label)
  if (mcp) {
    const what = mcp[2]
    if (what) return { mcp: true, area: what, kind: mcp[1] ? 'label.revert' : 'label.apply' }
    const proc = PROCEDURE.exec(label.slice(mcp[0].length).trimStart())
    return { mcp: true, area: proc?.[1] ?? null, kind: 'label.request' }
  }
  const proc = PROCEDURE.exec(label)
  if (proc) return { mcp: false, area: proc[1] ?? null, kind: procedureKind(proc[2] ?? '') }
  const route = ROUTE.exec(label)
  if (route) {
    const method = route[1]
    const kind: HistoryKey =
      method === 'DELETE' ? 'label.delete' : method === 'POST' ? 'label.create' : 'label.edit'
    return { mcp: false, area: route[2] ?? null, kind }
  }
  return { mcp: false, area: label.split('.')[0] || null, kind: 'label.job' }
}

// useRunLabel turns a run label into words: the area and what kind of run it was («Деньги ·
// правка»). MCP runs read «MCP-клиент · Деньги · изменение», never as a background job. The raw
// label stays available as a tooltip.
export function useRunLabel(): (label: string | null | undefined) => string {
  const t = useT(historyMessages)
  return useCallback(
    (label) => {
      if (!label) return ''
      const { mcp, area, kind } = parseRunLabel(label)
      const areaKey = `area.${area ?? ''}`
      if (mcp) {
        // An area nobody named yet is left out rather than shown as «Другое».
        return [t('actor.mcp'), has(areaKey) ? t(areaKey) : '', t(kind)].filter(Boolean).join(' · ')
      }
      return `${t(has(areaKey) ? areaKey : 'area.other')} · ${t(kind)}`
    },
    [t],
  )
}
