import { toJson } from '@bufbuild/protobuf'
import { type Timestamp, timestampDate, type Value, ValueSchema } from '@bufbuild/protobuf/wkt'
import { enumName, enumOf } from '../../api/restShape.ts'
import {
  ActorKind,
  ActorKindSchema,
  ConflictReasonSchema,
  HistoryService,
  OpSchema,
  type Table,
  TableSchema,
} from '../../gen/lifeholder/history/v1/history_pb.ts'
import type { HistoryKey } from './i18n.ts'

// «История» (ARCHITECTURE.md §9.55) on lifeholder.history.v1.HistoryService. The server answers
// only the runs and changes of records the caller sees; nothing here widens that.

export { HistoryService }

// A record type with history, as a host view names it (the REST table name, the messages keys).
export type HistoryTable =
  | 'transactions'
  | 'finance_tx_splits'
  | 'finance_tx_split_parts'
  | 'documents'
  | 'tax_items'
  | 'subscriptions'

// The table of a host's name.
export function tableOf(table: HistoryTable): Table {
  return (enumOf(TableSchema, table) ?? 0) as Table
}

// Who changes records, in the order the runs card filters them.
export const ACTOR_KINDS: readonly ActorKind[] = [
  ActorKind.USER,
  ActorKind.AGENT,
  ActorKind.MCP,
  ActorKind.PIPELINE,
  ActorKind.CATEGORIZER,
  ActorKind.IMPORT,
  ActorKind.SYSTEM,
]

// The short name of an actor kind ("agent"), as testids and the old REST API name it.
export const actorName = (k: ActorKind): string => enumName(ActorKindSchema, k)

// The messages keys of the enums a change carries.
export const actorMessage = (k: ActorKind) => `actor.${actorName(k)}` as HistoryKey
export const tableMessage = (t: Table) => `table.${enumName(TableSchema, t)}` as HistoryKey
export const opName = (o: number): string => enumName(OpSchema, o)
export const reasonMessage = (r: number) =>
  `reason.${enumName(ConflictReasonSchema, r)}` as HistoryKey

// A stored value as the JSON the row held (to_jsonb), null when the side is empty.
export function jsonValue(v: Value | undefined): unknown {
  return v ? toJson(ValueSchema, v) : null
}

// The instant of a timestamp the server always sets; the epoch when it is missing.
export function at(ts: Timestamp | undefined): Date {
  return ts ? timestampDate(ts) : new Date(0)
}
