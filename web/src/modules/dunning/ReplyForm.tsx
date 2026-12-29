import './reply.css'
import { useMutation } from '@connectrpc/connect-query'
import { useEffect, useState } from 'react'
import { Controller, useForm } from 'react-hook-form'
import {
  BuildDunningReplyRequestSchema,
  type Letter,
  ReplyKind,
} from '../../gen/lifeholder/dunning/v1/dunning_pb.ts'
import { useDescribeError } from '../../i18n/errors.ts'
import { useT } from '../../i18n/I18nProvider.tsx'
import { Button } from '../../ui/kit/Button.tsx'
import { FormDrawer, FormRow } from '../../ui/kit/FormDrawer.tsx'
import { protoResolver } from '../../ui/kit/protoForm.ts'
import { Select } from '../../ui/kit/Select.tsx'
import { TextField } from '../../ui/kit/TextField.tsx'
import s from './dunning.module.css'
import { messages } from './i18n.ts'
import { DunningService, replyName } from './queries.ts'

// The sender's name and address are a per-viewer convenience: remembered in this browser only.
const SENDER_KEY = 'lifeholder.dunning.replySender'

interface Values {
  kind: ReplyKind
  senderName: string
  senderAddress: string
  place: string
}

function loadSender(): Omit<Values, 'kind'> {
  try {
    const raw = window.localStorage.getItem(SENDER_KEY)
    if (raw) {
      const v = JSON.parse(raw) as { name?: string; address?: string; place?: string }
      return {
        senderName: v.name ?? '',
        senderAddress: v.address ?? '',
        place: v.place ?? 'Berlin',
      }
    }
  } catch {
    // Storage blocked or broken: start empty.
  }
  return { senderName: '', senderAddress: '', place: 'Berlin' }
}

function saveSender(v: Values) {
  try {
    window.localStorage.setItem(
      SENDER_KEY,
      JSON.stringify({ name: v.senderName, address: v.senderAddress, place: v.place }),
    )
  } catch {
    // Not remembered; the letter still works.
  }
}

// Prints only the letter sheet (a copy straight under <body>; reply.css hides the rest).
function printReply() {
  const sheet = document.querySelector('.dun-letter-sheet')
  const root = document.createElement('div')
  root.className = 'dun-print-root'
  if (sheet) root.appendChild(sheet.cloneNode(true))
  document.body.appendChild(root)
  document.body.classList.add('dun-printing')
  const done = () => {
    document.body.classList.remove('dun-printing')
    root.remove()
    window.removeEventListener('afterprint', done)
  }
  window.addEventListener('afterprint', done)
  window.print()
  setTimeout(done, 1000)
}

// The reply letter, in German (the creditor reads German): «bereits bezahlt», Verjährung, «Forderung
// bestritten» or the fees disputed, built by the server from the letter and the checks. Nothing is
// sent: the person prints it or copies the text.
export function ReplyForm({ open, l, onClose }: { open: boolean; l: Letter; onClose: () => void }) {
  const t = useT(messages)
  const errorText = useDescribeError()
  const [copied, setCopied] = useState(false)
  const build = useMutation(DunningService.method.buildDunningReply)
  const toRequest = (v: Values) => ({
    id: l.id,
    kind: v.kind,
    senderName: v.senderName.trim(),
    senderAddress: v.senderAddress.trim(),
    place: v.place.trim(),
  })
  const form = useForm<Values>({
    defaultValues: { kind: l.replies[0] ?? ReplyKind.DISPUTED, ...loadSender() },
    resolver: protoResolver(BuildDunningReplyRequestSchema, toRequest),
  })
  const run = form.handleSubmit((v) => {
    saveSender(v)
    build.mutate(toRequest(v))
  })
  // A first draft as soon as it opens.
  // biome-ignore lint/correctness/useExhaustiveDependencies: only on opening.
  useEffect(() => {
    if (!open) return
    setCopied(false)
    build.reset()
    form.setValue('kind', l.replies[0] ?? ReplyKind.DISPUTED)
    void run()
  }, [open, l.id])
  const r = build.data
  return (
    <FormDrawer
      open={open}
      onClose={onClose}
      kind={t('dr.kind')}
      icon="file"
      title={t('reply.title')}
      onSubmit={() => run()}
      submitLabel={t('reply.build')}
      submitting={build.isPending}
      width={640}
      error={build.isError && t('failed', { reason: errorText(build.error) })}
      testId="dun-reply-drawer"
    >
      <Controller
        control={form.control}
        name="kind"
        render={({ field }) => (
          <Select
            label={t('reply.kind')}
            value={field.value}
            onChange={(v) => {
              if (v === null) return
              field.onChange(v)
              void run()
            }}
            options={l.replies.map((k) => ({ id: k, label: t(`reply.kind.${replyName(k)}`) }))}
          />
        )}
      />
      <FormRow>
        <Controller
          control={form.control}
          name="senderName"
          render={({ field }) => (
            <TextField
              label={t('reply.senderName')}
              maxLength={120}
              value={field.value}
              onChange={field.onChange}
            />
          )}
        />
        <Controller
          control={form.control}
          name="place"
          render={({ field }) => (
            <TextField
              label={t('reply.place')}
              maxLength={80}
              value={field.value}
              onChange={field.onChange}
            />
          )}
        />
      </FormRow>
      <Controller
        control={form.control}
        name="senderAddress"
        render={({ field }) => (
          <TextField
            label={t('reply.senderAddress')}
            multiline
            rows={2}
            maxLength={400}
            value={field.value}
            onChange={field.onChange}
          />
        )}
      />
      {r && (
        <>
          <article className="dun-letter-sheet" lang="de" data-testid="dun-reply-sheet">
            <p className="dun-letter-sender">{r.sender}</p>
            <p className="dun-letter-recipient">{r.recipient}</p>
            <p className="dun-letter-date">{r.placeDate}</p>
            <p className="dun-letter-subject">{r.subject}</p>
            <p>{r.body}</p>
          </article>
          {r.law.length > 0 && (
            <p className={s.muted}>{t('reply.law', { law: r.law.join(', ') })}</p>
          )}
          <p className={s.muted}>{t('reply.send')}</p>
          <p className={s.muted}>{t('reply.disclaimer')}</p>
          <div className={s.actions}>
            <Button data-testid="dun-reply-print" onPress={printReply}>
              {t('reply.print')}
            </Button>
            <Button
              data-testid="dun-reply-copy"
              onPress={() => {
                void navigator.clipboard
                  ?.writeText(
                    [r.sender, r.recipient, r.placeDate, r.subject, r.body]
                      .filter(Boolean)
                      .join('\n\n'),
                  )
                  .then(() => setCopied(true))
                  .catch(() => setCopied(false))
              }}
            >
              {copied ? t('reply.copied') : t('reply.copy')}
            </Button>
          </div>
        </>
      )}
    </FormDrawer>
  )
}
