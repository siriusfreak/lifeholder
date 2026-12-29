import { useEffect, useId, useRef, useState } from 'react'
import { useSearchParams } from 'react-router'
import { useDescribeError } from '../../i18n/errors.ts'
import { type TFunction, useLocale } from '../../i18n/I18nProvider.tsx'
import type { MessageKey } from '../../i18n/messages.ts'
import { Icon } from '../../ui/icons.tsx'
import { Button, ButtonLink } from '../../ui/kit/Button.tsx'
import { SegmentedControl } from '../../ui/kit/SegmentedControl.tsx'
import { CashForm } from './CashForm.tsx'
import s from './capture.module.css'
import { cropPhoto } from './edge.ts'
import type { messages } from './i18n.ts'
import type { SharedFile } from './inbox.ts'
import { type CaptureKind, newKey, type OutboxItem } from './outbox.ts'
import type { Outbox } from './useOutbox.ts'

export type T = TFunction<MessageKey<typeof messages>>

// A capture waiting for the person's decision: from the share inbox (persisted until filed) or
// from the camera / file picker (in memory).
export interface Pending {
  id: string
  source: 'share' | 'camera'
  title: string
  text: string
  files: SharedFile[]
  cropped?: boolean
}

// The tiles of «＋ Добавить» (mobile-capture.html .cap-grid): the camera (the sheet's edge is found
// and cropped), the files, and cash, which opens the cash sheet over the page.
export function AddTiles({ t, onCapture }: { t: T; onCapture: (p: Pending) => void }) {
  const ids = useId()
  const [params, setParams] = useSearchParams()
  const cameraRef = useRef<HTMLInputElement>(null)
  const [busy, setBusy] = useState(false)

  // The home-screen shortcut opens /capture?camera=1: the camera tile is focused (a browser opens
  // the camera only on a tap).
  useEffect(() => {
    if (params.get('camera') === '1') cameraRef.current?.focus()
  }, [params])

  const take = async (files: FileList | null, crop: boolean) => {
    if (!files || files.length === 0) return
    setBusy(true)
    try {
      const list: SharedFile[] = []
      let cropped = false
      for (const f of Array.from(files)) {
        const out = crop ? await cropPhoto(f) : f
        cropped ||= out !== f
        list.push({ name: out.name, type: out.type, blob: out })
      }
      onCapture({ id: newKey(), source: 'camera', title: '', text: '', files: list, cropped })
    } finally {
      setBusy(false)
    }
  }

  return (
    <section className={s.card} aria-labelledby={`${ids}-title`} data-testid="capture-camera">
      <h2 id={`${ids}-title`} className={s.h2}>
        {t('add.title')}
      </h2>
      <div className={s.tiles}>
        <label className={s.tile} htmlFor={`${ids}-camera`}>
          <span className={s.tileIco} data-tone="accent" aria-hidden="true">
            <Icon name="camera" size={22} />
          </span>
          <span className={s.tileText}>
            <span className={s.tileName}>{t('tile.camera')}</span>
            <small className={s.tileHint}>{t('tile.cameraHint')}</small>
          </span>
        </label>
        <input
          id={`${ids}-camera`}
          ref={cameraRef}
          className={s.file}
          type="file"
          accept="image/*"
          capture="environment"
          onChange={(e) => {
            void take(e.target.files, true)
            e.target.value = ''
          }}
          data-testid="capture-camera-input"
        />
        <label className={s.tile} htmlFor={`${ids}-pick`}>
          <span className={s.tileIco} aria-hidden="true">
            <Icon name="file" size={22} />
          </span>
          <span className={s.tileText}>
            <span className={s.tileName}>{t('tile.files')}</span>
            <small className={s.tileHint}>{t('tile.filesHint')}</small>
          </span>
        </label>
        <input
          id={`${ids}-pick`}
          className={s.file}
          type="file"
          accept="application/pdf,image/*"
          multiple
          onChange={(e) => {
            void take(e.target.files, false)
            e.target.value = ''
          }}
          data-testid="capture-pick-input"
        />
        <button
          type="button"
          className={s.tile}
          onClick={() =>
            setParams((prev) => {
              const next = new URLSearchParams(prev)
              next.set('add', 'cash')
              return next
            })
          }
          data-testid="capture-cash-sheet"
        >
          <span className={s.tileIco} aria-hidden="true">
            <Icon name="cash" size={22} />
          </span>
          <span className={s.tileText}>
            <span className={s.tileName}>{t('tile.cash')}</span>
            <small className={s.tileHint}>{t('tile.cashHint')}</small>
          </span>
        </button>
      </div>
      {busy && (
        <p className={s.muted} role="status">
          {t('camera.cropping')}
        </p>
      )}
    </section>
  )
}

function usePreview(file: SharedFile | undefined): string | null {
  const [url, setUrl] = useState<string | null>(null)
  useEffect(() => {
    if (!file?.type.startsWith('image/') || typeof URL.createObjectURL !== 'function') {
      setUrl(null)
      return
    }
    const u = URL.createObjectURL(file.blob)
    setUrl(u)
    return () => URL.revokeObjectURL(u)
  }, [file])
  return url
}

type What = CaptureKind | 'cash'

// One capture waiting for a decision (mobile-share.html «В lifeholder»): its files, what it is
// (a document, a receipt, or — a photo — cash spending), whose it is (always the person's own:
// a capture is private until they share it), then «Сохранить» or «Убрать».
export function PendingItem({
  t,
  p,
  highlight,
  outbox,
  onDone,
}: {
  t: T
  p: Pending
  highlight: boolean
  outbox: Outbox
  onDone: () => void
}) {
  const { fmt } = useLocale()
  const errorText = useDescribeError()
  const image = p.files.find((f) => f.type.startsWith('image/'))
  const preview = usePreview(image)
  const [what, setWhat] = useState<What>('document')
  const [status, setStatus] = useState<string | null>(null)
  const name = p.title || p.files[0]?.name || t('pending.title')

  const file = async (kind: CaptureKind) => {
    const now = Date.now()
    const items: OutboxItem[] = p.files.map((f, i) => ({
      key: newKey(),
      kind,
      name: f.name,
      type: f.type,
      blob: f.blob,
      queued_at: now + i,
      attempts: 0,
    }))
    try {
      await outbox.add(items)
      onDone()
    } catch (err) {
      setStatus(t('failed', { reason: errorText(err) }))
    }
  }

  const options: { value: What; label: string }[] = [
    { value: 'document', label: t('as.document') },
    { value: 'receipt', label: t('as.receipt') },
    ...(image ? [{ value: 'cash' as const, label: t('as.cash') }] : []),
  ]

  return (
    <article
      className={s.item}
      data-highlight={highlight ? '' : undefined}
      data-testid="capture-item"
      aria-label={name}
    >
      <div className={s.itemHead}>
        {preview && <img className={s.thumb} src={preview} alt="" />}
        <div className={s.itemFiles}>
          {p.title && <span className={s.itemTitle}>{p.title}</span>}
          {p.files.map((f) => (
            <span key={`${f.name}-${f.blob.size}`} className={s.ellipsis}>
              {f.name} · <span className={s.muted}>{fmt.bytes(f.blob.size)}</span>
            </span>
          ))}
          {p.text && <span className={s.muted}>{t('inbox.text', { text: p.text })}</span>}
          {p.cropped && <span className={s.muted}>{t('camera.cropped')}</span>}
        </div>
      </div>
      {p.files.length > 0 && (
        <>
          <SegmentedControl
            label={t('what.label')}
            options={options}
            value={what}
            onChange={setWhat}
            block
          />
          <p className={s.muted}>{t(`hint.${what}`)}</p>
          <p className={s.whose}>
            <Icon name="lock" size={14} />
            <span>
              {t('whose.label')}: {t('whose.mine')}
            </span>
          </p>
          {p.source === 'share' && <p className={s.muted}>{t('foreign.note')}</p>}
        </>
      )}
      {what === 'cash' && image ? <CashForm t={t} photo={image} onDone={onDone} /> : null}
      <div className={s.buttons}>
        {p.files.length > 0 && what !== 'cash' && (
          <Button
            variant="pri"
            isDisabled={!outbox.ready}
            onPress={() => void file(what as CaptureKind)}
            data-testid="capture-save"
          >
            {t('save')}
          </Button>
        )}
        <Button variant="ghost" onPress={onDone} data-testid="capture-discard">
          {t('discard')}
        </Button>
      </div>
      {status && (
        <p className={s.error} role="alert">
          {status}
        </p>
      )}
    </article>
  )
}

// The upload queue (mobile-capture.html «Очередь отправки»): what waits for a network or was
// refused, with its state; while nothing waits, what happens to a file once sent.
export function OutboxCard({ t, outbox }: { t: T; outbox: Outbox }) {
  const { fmt } = useLocale()
  const ids = useId()
  const waiting = outbox.items.filter((x) => !x.error)
  return (
    <section className={s.card} aria-labelledby={`${ids}-title`} data-testid="capture-outbox">
      <h2 id={`${ids}-title`} className={s.h2}>
        {t('outbox.title')}
        {waiting.length > 0 && <span className={s.count}>{waiting.length}</span>}
      </h2>
      {outbox.items.length === 0 ? (
        <>
          <p className={s.muted} data-testid="capture-outbox-empty">
            {t(outbox.sent > 0 ? 'outbox.empty' : 'outbox.idle')}
          </p>
          <h3 className={s.h3}>{t('next.title')}</h3>
          <ol className={s.next}>
            <li>{t('next.private')}</li>
            <li>{t('next.read')}</li>
            <li>{t('next.offline')}</li>
          </ol>
          <ButtonLink size="sm" variant="ghost" href="/papers/documents">
            {t('next.documents')}
          </ButtonLink>
        </>
      ) : (
        <ul className={s.queue}>
          {outbox.items.map((x) => (
            <li key={x.key} className={s.qrow} data-testid="capture-outbox-item">
              <span
                className={s.tileIco}
                data-tone={x.error ? 'danger' : undefined}
                aria-hidden="true"
              >
                <Icon name={x.error ? 'alert' : 'upload'} size={18} />
              </span>
              <span className={s.qbody}>
                <span className={s.ellipsis}>{x.name}</span>
                <span className={s.muted}>
                  {fmt.bytes(x.blob.size)} ·{' '}
                  <span className={s.pill} data-state={x.error ? 'error' : 'waiting'}>
                    {x.error
                      ? t('outbox.rejected', { reason: x.error })
                      : outbox.offline
                        ? t('outbox.waiting')
                        : t('outbox.sending')}
                  </span>
                </span>
              </span>
              {x.error && (
                <Button size="sm" variant="ghost" onPress={() => void outbox.drop(x.key)}>
                  {t('outbox.drop')}
                </Button>
              )}
            </li>
          ))}
        </ul>
      )}
      {outbox.sent > 0 && (
        <p className={s.ok} role="status" data-testid="capture-sent">
          {t('outbox.sent', { n: outbox.sent })}
        </p>
      )}
      {waiting.length > 0 && (
        <Button onPress={() => void outbox.flush()} data-testid="capture-send">
          {t('outbox.send')}
        </Button>
      )}
    </section>
  )
}
