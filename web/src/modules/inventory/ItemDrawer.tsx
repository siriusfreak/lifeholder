import { useMutation } from '@connectrpc/connect-query'
import { useMutation as useTask } from '@tanstack/react-query'
import { type ChangeEvent, useEffect, useState } from 'react'
import { Visibility } from '../../gen/lifeholder/common/v1/scope_pb.ts'
import { AttachmentRole, type Item } from '../../gen/lifeholder/inventory/v1/inventory_pb.ts'
import { useDescribeError } from '../../i18n/errors.ts'
import { useLocale, useT } from '../../i18n/I18nProvider.tsx'
import { Icon } from '../../ui/icons.tsx'
import { Amount } from '../../ui/kit/Amount.tsx'
import { Button } from '../../ui/kit/Button.tsx'
import { Chip } from '../../ui/kit/Chip.tsx'
import { question, useConfirm } from '../../ui/kit/Dialog.tsx'
import { RecordDrawer, type RecordTab } from '../../ui/kit/RecordDrawer.tsx'
import { Select } from '../../ui/kit/Select.tsx'
import { contentUrl, useUploadDocument } from '../documents/upload.ts'
import { ItemForm } from './forms.tsx'
import type { T } from './InventoryPage.tsx'
import { messages } from './i18n.ts'
import s from './inventory.module.css'
import {
  categoryName,
  InventoryService,
  ROLES,
  roleName,
  todayISO,
  useInvalidateInventory,
  warrantyEnd,
} from './queries.ts'

type Tab = 'main' | 'files'

// One thing (?item=<id>): its value and state in the head, Основное (where, what, the purchase,
// the warranty) and Фото и чеки (attached documents, one more uploaded); the footer edits it in a
// FormDrawer, shares or unshares it and deletes it. J/K move through the list.
export function ItemDrawer({
  id,
  items,
  rooms,
  onMove,
  onClose,
}: {
  id: string | null
  items: readonly Item[]
  rooms: readonly string[]
  onMove: (id: string) => void
  onClose: () => void
}) {
  const t = useT(messages)
  const { fmt } = useLocale()
  const errorText = useDescribeError()
  const { confirm, dialog } = useConfirm()
  const invalidate = useInvalidateInventory()
  const [tab, setTab] = useState<Tab>('main')
  const [editing, setEditing] = useState(false)
  useEffect(() => {
    if (id !== null) setTab('main')
  }, [id])
  const vis = useMutation(InventoryService.method.setInventoryItemVisibility, {
    onSettled: () => invalidate(),
  })
  const del = useMutation(InventoryService.method.deleteInventoryItem, {
    onSuccess: () => onClose(),
    onSettled: () => invalidate(),
  })
  const it = id ? items.find((x) => x.id === id) : undefined
  const ids = items.map((x) => x.id)
  const index = id ? ids.indexOf(id) : -1
  const prev = index > 0 ? ids[index - 1] : undefined
  const next = index >= 0 ? ids[index + 1] : undefined
  const common = {
    open: id !== null,
    onClose,
    kind: t('dr.kind'),
    icon: 'sofa' as const,
    testId: 'inv-drawer',
    closeTestId: 'inv-drawer-close',
    nav: {
      onPrev: prev ? () => onMove(prev) : undefined,
      onNext: next ? () => onMove(next) : undefined,
      ...(index >= 0 ? { index, total: ids.length } : {}),
    },
  }
  if (!it) return <RecordDrawer {...common} status={<p className={s.muted}>{t('loading')}</p>} />
  const end = warrantyEnd(it)
  const facts: [string, string][] = [
    [t('form.room'), it.room || t('items.room.none')],
    [t('form.category'), t(`cat.${categoryName(it.category)}`)],
    [t('form.quantity'), String(it.quantity)],
    [t('form.brand'), [it.brand, it.model].filter(Boolean).join(' ')],
    [t('form.serial'), it.serialNo],
    [t('form.merchant'), it.merchant],
    [t('form.purchasedOn'), it.purchasedOn ? fmt.date(it.purchasedOn) : ''],
    [t('form.price'), it.purchasePrice ? fmt.money(it.purchasePrice.amount) : ''],
    [t('form.replacement'), it.replacementValue ? fmt.money(it.replacementValue.amount) : ''],
    [t('form.warranty'), it.warrantyUntil ? fmt.date(it.warrantyUntil) : ''],
    [t('form.garantie'), it.garantieUntil ? fmt.date(it.garantieUntil) : ''],
    [t('form.disposed'), it.disposedOn ? fmt.date(it.disposedOn) : ''],
    [t('form.notes'), it.notes],
  ]
  const tabs: RecordTab<Tab>[] = [
    {
      id: 'main',
      label: t('dr.main'),
      render: () => (
        <div className={s.col}>
          {!it.mine && <p className={s.muted}>{t('form.partnerNote')}</p>}
          {it.orderReturned && !it.disposedOn && <p className={s.warn}>{t('item.returnedHint')}</p>}
          <dl className={s.kv}>
            {facts
              .filter(([, v]) => v)
              .map(([k, v]) => (
                <div key={k}>
                  <dt>{k}</dt>
                  <dd>{v}</dd>
                </div>
              ))}
          </dl>
        </div>
      ),
    },
    {
      id: 'files',
      label: t('files.title'),
      count: it.attachments.length,
      render: () => <Files t={t} item={it} />,
    },
  ]
  const failed = vis.error ?? del.error
  return (
    <>
      <RecordDrawer<Tab>
        {...common}
        title={it.name}
        amount={
          it.purchasePrice || it.replacementValue ? (
            <Amount value={it.total?.amount ?? '0'} currency="EUR" size="xl" tone="none" />
          ) : (
            <span className={s.muted}>{t('item.noValue')}</span>
          )
        }
        meta={
          <>
            {it.valuable && <Chip tone="warn">{t('item.valuable')}</Chip>}
            {end && (
              <Chip tone={end >= todayISO() ? 'ok' : 'neutral'}>
                {end >= todayISO()
                  ? t('item.warrantyUntil', { date: fmt.date(end) })
                  : t('item.warrantyOver')}
              </Chip>
            )}
            <Chip tone={it.visibility === Visibility.PRIVATE ? 'private' : 'neutral'}>
              {!it.mine
                ? t('item.partner')
                : it.visibility === Visibility.PRIVATE
                  ? t('item.private')
                  : t('item.household')}
            </Chip>
          </>
        }
        tabs={tabs}
        tab={tab}
        onTabChange={setTab}
        footer={
          <div className={s.actions}>
            <Button variant="pri" onPress={() => setEditing(true)} data-testid="inv-edit">
              {t('form.edit')}
            </Button>
            {it.mine && (
              <>
                <Button
                  isDisabled={vis.isPending}
                  data-testid="inv-form-visibility"
                  onPress={() =>
                    vis.mutate({
                      id: it.id,
                      visibility:
                        it.visibility === Visibility.PRIVATE
                          ? Visibility.HOUSEHOLD
                          : Visibility.PRIVATE,
                    })
                  }
                >
                  {it.visibility === Visibility.PRIVATE ? t('form.share') : t('form.unshare')}
                </Button>
                <Button
                  variant="danger-soft"
                  isDisabled={del.isPending}
                  data-testid="inv-form-delete"
                  onPress={() =>
                    confirm({
                      ...question(t('form.deleteConfirm')),
                      icon: <Icon name="trash" />,
                      onConfirm: () => del.mutateAsync({ id: it.id }),
                    })
                  }
                >
                  {t('form.delete')}
                </Button>
              </>
            )}
            {failed && (
              <span className="notice error" role="alert">
                {t('failed', { reason: errorText(failed) })}
              </span>
            )}
          </div>
        }
      />
      {dialog}
      <ItemForm open={editing} item={it} rooms={rooms} onClose={() => setEditing(false)} />
    </>
  )
}

// The photos, receipts and manuals of a thing: open, remove (one's own), or upload another as a
// document attached in the role picked.
function Files({ t, item }: { t: T; item: Item }) {
  const uploadDoc = useUploadDocument()
  const errorText = useDescribeError()
  const invalidate = useInvalidateInventory()
  const [role, setRole] = useState<AttachmentRole>(AttachmentRole.PHOTO)
  const attach = useMutation(InventoryService.method.addInventoryAttachment)
  const detach = useMutation(InventoryService.method.deleteInventoryAttachment, {
    onSettled: () => invalidate(),
  })
  const upload = useTask({
    mutationFn: async (file: File) => {
      const doc = await uploadDoc(
        file,
        item.visibility === Visibility.PRIVATE ? 'private' : 'household',
      )
      await attach.mutateAsync({ id: item.id, documentId: doc.id, role })
    },
    onSettled: () => invalidate(),
  })
  const onFile = (e: ChangeEvent<HTMLInputElement>) => {
    const file = e.target.files?.[0]
    if (file) upload.mutate(file)
    e.target.value = ''
  }
  return (
    <div className={s.col} data-testid="inv-files">
      {item.attachments.length === 0 ? (
        <p className={s.muted}>{t('files.none')}</p>
      ) : (
        <ul className={s.plain}>
          {item.attachments.map((a) => (
            <li key={a.id} className={s.file} data-testid="inv-file">
              {a.role === AttachmentRole.PHOTO && a.mimeType.startsWith('image/') && (
                <a href={contentUrl(a.documentId, true)} target="_blank" rel="noopener">
                  <img className={s.thumb} src={contentUrl(a.documentId, true)} alt={a.title} />
                </a>
              )}
              <span className={s.grow}>
                <a href={contentUrl(a.documentId, true)} target="_blank" rel="noopener">
                  {a.title}
                </a>
                <span className={s.muted}>
                  {t(`role.${roleName(a.role)}`)}
                  {a.auto ? ` · ${t('files.auto')}` : ''}
                </span>
              </span>
              {a.mine && (
                <Button
                  size="sm"
                  variant="ghost"
                  isDisabled={detach.isPending}
                  onPress={() => detach.mutate({ id: item.id, attachmentId: a.id })}
                >
                  {t('files.remove')}
                </Button>
              )}
            </li>
          ))}
        </ul>
      )}
      <div className={s.upload}>
        <Select<AttachmentRole>
          label={t('files.role')}
          value={role}
          onChange={(v) => v !== null && setRole(v)}
          options={ROLES.map((r) => ({ id: r, label: t(`role.${roleName(r)}`) }))}
        />
        <label className={s.pick}>
          <Icon name="upload" size={16} />
          <span>{upload.isPending ? t('files.uploading') : t('files.upload')}</span>
          <input
            type="file"
            accept="image/*,application/pdf"
            className={s.fileInput}
            data-testid="inv-file-input"
            disabled={upload.isPending}
            onChange={onFile}
          />
        </label>
      </div>
      {(upload.error ?? detach.error) && (
        <div className="notice error" role="alert">
          {t('failed', { reason: errorText(upload.error ?? detach.error) })}
        </div>
      )}
    </div>
  )
}
