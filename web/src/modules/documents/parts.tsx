import { useCallback } from 'react'
import { type Me, memberName, useMe } from '../../app/me.ts'
import type { ValueLabel } from '../../components/history/index.ts'
import { Visibility } from '../../gen/lifeholder/common/v1/scope_pb.ts'
import type { Document, SnippetPart } from '../../gen/lifeholder/documents/v1/documents_pb.ts'
import { type TFunction, useLocale, useT } from '../../i18n/I18nProvider.tsx'
import type { MessageKey } from '../../i18n/messages.ts'
import { Avatar, type AvatarTone, toneAt } from '../../ui/kit/Avatar.tsx'
import { Chip, type ChipTone } from '../../ui/kit/Chip.tsx'
import s from './documents.module.css'
import { messages } from './i18n.ts'
import { datedByDocument, fileKind, iso, type StatusName, statusName, typeKey } from './view.ts'

export type Key = MessageKey<typeof messages>
export type T = TFunction<Key>

export const STATUS_TONE: Readonly<Record<StatusName, ChipTone>> = {
  uploaded: 'neutral',
  extracting: 'warn',
  extracted: 'ok',
  failed: 'danger',
  needs_password: 'warn',
  split: 'neutral',
  merged: 'neutral',
}

// A member of the household by id: the name and the avatar tone (the members' palette by place);
// others are the members other than id, in member order.
export function useMembers(): {
  me: Me | undefined
  name: (id: string) => string
  tone: (id: string) => AvatarTone
  others: (id: string) => { id: string; name: string }[]
} {
  const me = useMe().data
  const members = me?.household?.members ?? []
  const name = useCallback(
    (id: string) => {
      const m = members.find((x) => x.id === id)
      return m ? memberName(m) : '—'
    },
    [members],
  )
  const tone = useCallback(
    (id: string): AvatarTone => toneAt(members.findIndex((x) => x.id === id)),
    [members],
  )
  const others = useCallback(
    (id: string) =>
      members.filter((x) => x.id !== id).map((x) => ({ id: x.id, name: memberName(x) })),
    [members],
  )
  return { me, name, tone, others }
}

// The most avatars a row shows besides the owner's; the label names everybody.
const MAX_OTHER_AVATARS = 2

// Whose document it is: the owner's initial, and the other members' too when it is shared.
export function Who({ doc }: { doc: Document }) {
  const t = useT(messages)
  const m = useMembers()
  const owner = m.name(doc.ownerId)
  const others = doc.visibility === Visibility.HOUSEHOLD ? m.others(doc.ownerId) : []
  const label =
    others.length === 1
      ? t('row.whoBoth', { a: owner, b: others[0]?.name ?? '' })
      : [owner, ...others.map((o) => o.name)].join(', ')
  return (
    <span className={s.who} title={label}>
      <span className="visually-hidden">{label}</span>
      <Avatar name={owner} tone={m.tone(doc.ownerId)} size="sm" />
      {others.slice(0, MAX_OTHER_AVATARS).map((o) => (
        <Avatar key={o.id} name={o.name} tone={m.tone(o.id)} size="sm" />
      ))}
    </span>
  )
}

// The document date, or the upload date marked as such (its explanation in the tooltip).
export function DateText({ doc, compact = false }: { doc: Document; compact?: boolean }) {
  const t = useT(messages)
  const { fmt } = useLocale()
  if (datedByDocument(doc)) return <>{fmt.date(doc.effectiveDate)}</>
  const date = fmt.date(iso(doc.createdAt))
  const hint = t('list.importedHint', { date })
  return (
    <span className={s.imported} title={hint} data-testid="document-date-imported">
      {compact ? (
        <>
          <span className="visually-hidden">{t('list.importedOn', { date: '' })}</span>
          {date}
        </>
      ) : (
        t('list.importedOn', { date })
      )}
    </span>
  )
}

export function Snippet({ parts }: { parts: readonly SnippetPart[] }) {
  if (parts.length === 0) return null
  return (
    <span className={s.snippet} data-testid="document-snippet">
      {parts.map((p, i) =>
        p.hit ? (
          // biome-ignore lint/suspicious/noArrayIndexKey: parts have no identity of their own.
          <mark key={i}>{p.text}</mark>
        ) : (
          // biome-ignore lint/suspicious/noArrayIndexKey: parts have no identity of their own.
          <span key={i}> {p.text} </span>
        ),
      )}
    </span>
  )
}

// The sheet icon of a row (ds.css .doc-ico) with the file's kind under it for screen readers.
export function FileIcon({ doc }: { doc: Document }) {
  return (
    <span className={s.ico} aria-hidden="true" title={fileKind(doc)}>
      <i />
      <i />
      <i />
    </span>
  )
}

// What a row says besides its type: not read yet or failed, private, copies, versions.
export function RowChips({ t, doc }: { t: T; doc: Document }) {
  const status = statusName(doc.status)
  return (
    <>
      {status !== 'extracted' && (
        <Chip tone={STATUS_TONE[status]}>{t(`status.${status}` as Key)}</Chip>
      )}
      {doc.visibility === Visibility.PRIVATE && <Chip tone="private">{t('row.private')}</Chip>}
      {doc.copies > 1 && <Chip tone="info">{t('list.copies', { n: doc.copies })}</Chip>}
      {doc.supersededBy ? (
        <Chip tone="warn">{t('list.oldVersion')}</Chip>
      ) : doc.supersedesId ? (
        <Chip tone="outline">{t('list.hasVersions')}</Chip>
      ) : null}
    </>
  )
}

// useDocValueLabel names a document's enum values in the History drawer (status, type, source)
// with the same words the document page uses.
export function useDocValueLabel(): ValueLabel {
  const t = useT(messages)
  return useCallback(
    (column, value) => {
      if (column === 'doc_type') return t(typeKey(value))
      const key = `${column}.${value}`
      if ((column === 'status' || column === 'source') && key in messages.ru) return t(key as Key)
      return undefined
    },
    [t],
  )
}
