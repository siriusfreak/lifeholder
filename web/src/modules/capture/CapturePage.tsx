import { useCallback, useEffect, useState } from 'react'
import { useSearchParams } from 'react-router'
import { InboxHeader } from '../../components/inbox/InboxHeader.tsx'
import { useT } from '../../i18n/I18nProvider.tsx'
import { useOnline } from '../../ui/kit/QueryState.tsx'
import { AddTiles, OutboxCard, type Pending, PendingItem } from './CaptureParts.tsx'
import s from './capture.module.css'
import { messages } from './i18n.ts'
import { type SharedItem, shareInbox } from './inbox.ts'
import { useOutbox } from './useOutbox.ts'

let inboxOverride: (() => ReturnType<typeof shareInbox>) | null = null

// setInbox replaces the share inbox (tests).
export function setInbox(f: (() => ReturnType<typeof shareInbox>) | null): void {
  inboxOverride = f
}

function inbox() {
  return inboxOverride ? inboxOverride() : shareInbox()
}

const NOTICES = new Set(['lost', 'too_big', 'empty', 'foreign'])

// «Входящие → Захват» (§9.59, mobile/mobile-capture.html and mobile-share.html): big tiles for the
// camera, the files and cash; what was shared into the app («Поделиться» → lifeholder) or just
// taken waits for the person to say what it is; a document or receipt goes through the outbox
// (Idempotency-Key, offline retries), a cash spending through the cash queue with the photo as its
// receipt. Every capture is the person's private document. The share target's worker (src/sw.ts)
// and both queues are unchanged by the redesign: the phone may hold items queued before it.
export function CapturePage() {
  const t = useT(messages)
  const [params] = useSearchParams()
  const outbox = useOutbox()
  const online = useOnline()
  const [pending, setPending] = useState<Pending[]>([])
  const [shared, setShared] = useState<SharedItem[]>([])

  const loadInbox = useCallback(async () => {
    const box = inbox()
    if (!box) return
    try {
      setShared(await box.list())
    } catch {
      setShared([])
    }
  }, [])

  useEffect(() => {
    void loadInbox()
  }, [loadInbox])

  const fromShare: Pending[] = shared.map((x) => ({
    id: x.id,
    source: 'share',
    title: x.title,
    text: [x.text, x.url].filter(Boolean).join(' '),
    files: x.files,
  }))
  const all = [...fromShare, ...pending]
  const notice = params.get('shared') ?? ''
  const waiting = outbox.items.filter((x) => !x.error).length

  const done = async (p: Pending) => {
    if (p.source === 'share') {
      await inbox()?.remove(p.id)
      await loadInbox()
    } else {
      setPending((list) => list.filter((x) => x.id !== p.id))
    }
  }

  return (
    <div className={s.page} data-testid="capture-page">
      <InboxHeader />
      {NOTICES.has(notice) && (
        <div className={s.warn} role="alert" data-testid="capture-notice">
          {t(`shared.${notice}` as 'shared.lost')}
        </div>
      )}
      {(outbox.offline || !online) && waiting > 0 && (
        <div className={s.offline} role="status" data-testid="capture-offline">
          {t('offline.banner', { n: waiting })}
        </div>
      )}
      <div className={s.frame}>
        <div className={s.cols}>
          <div className={s.col}>
            <AddTiles t={t} onCapture={(p) => setPending((list) => [p, ...list])} />
            {all.length > 0 && (
              <section className={s.card} aria-labelledby="capture-pending-title">
                <h2 id="capture-pending-title" className={s.h2}>
                  {fromShare.length > 0 ? t('inbox.title') : t('pending.title')}
                </h2>
                {all.map((p) => (
                  <PendingItem
                    key={p.id}
                    t={t}
                    p={p}
                    highlight={params.get('share') === p.id}
                    outbox={outbox}
                    onDone={() => void done(p)}
                  />
                ))}
              </section>
            )}
          </div>
          <div className={s.col}>
            <OutboxCard t={t} outbox={outbox} />
          </div>
        </div>
      </div>
    </div>
  )
}
