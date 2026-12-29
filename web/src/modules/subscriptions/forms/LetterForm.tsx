import '../letter.css'
import { useMutation } from '@connectrpc/connect-query'
import { useEffect, useState } from 'react'
import { Controller, useForm } from 'react-hook-form'
import {
  CancellationLetterRequestSchema,
  type CancellationLetterResponse,
  LetterReason,
} from '../../../gen/lifeholder/subscriptions/v1/contracts_pb.ts'
import {
  CancelVia,
  Category,
  type Subscription,
} from '../../../gen/lifeholder/subscriptions/v1/subscriptions_pb.ts'
import { useDescribeError } from '../../../i18n/errors.ts'
import { useLocale, useT } from '../../../i18n/I18nProvider.tsx'
import { Button } from '../../../ui/kit/Button.tsx'
import { DatePicker } from '../../../ui/kit/DatePicker.tsx'
import { FormDrawer, FormRow } from '../../../ui/kit/FormDrawer.tsx'
import { protoResolver } from '../../../ui/kit/protoForm.ts'
import { Select } from '../../../ui/kit/Select.tsx'
import { TextField } from '../../../ui/kit/TextField.tsx'
import { messages } from '../i18n.ts'
import { ContractService, displayName, todayIso, useInvalidateSubs } from '../queries.ts'
import { optionalDate, ruleText } from './common.ts'
import s from './forms.module.css'

// The sender's name and address are a per-viewer convenience: remembered in this browser only.
const SENDER_KEY = 'lifeholder.subscriptions.letterSender'

interface Values {
  senderName: string
  senderAddress: string
  place: string
  reason: LetterReason
  effective: string
}

function loadSender(): Pick<Values, 'senderName' | 'senderAddress' | 'place'> {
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

// Prints only the letter sheet: a copy of it goes straight under <body> (outside the narrow
// drawer, so it prints full page width), and the print stylesheet hides everything else while the
// body has the class (letter.css).
export function printLetter() {
  const sheet = document.querySelector('.subs-letter-sheet')
  const root = document.createElement('div')
  root.className = 'subs-print-root'
  if (sheet) root.appendChild(sheet.cloneNode(true))
  document.body.appendChild(root)
  document.body.classList.add('subs-printing')
  const done = () => {
    document.body.classList.remove('subs-printing')
    root.remove()
    window.removeEventListener('afterprint', done)
  }
  window.addEventListener('afterprint', done)
  window.print()
  // Browsers that print synchronously have returned by now.
  setTimeout(done, 1000)
}

export function letterText(l: CancellationLetterResponse): string {
  return [l.sender, l.recipient, l.placeDate, l.subject, l.body].filter(Boolean).join('\n\n')
}

const REASONS = [
  [LetterReason.ORDINARY, 'ordinary'],
  [LetterReason.PRICE_INCREASE, 'price_increase'],
  [LetterReason.MOVE, 'move'],
] as const

// The Kündigung letter: the UI is ru/en, the letter is German (the company reads German). The
// server builds it from the contract's terms, numbers and address; the person prints it (or saves
// a PDF), sends it themselves, and records the sending. Nothing is sent from here.
export function LetterForm({
  open,
  s: x,
  onClose,
}: {
  open: boolean
  s: Subscription
  onClose: () => void
}) {
  const t = useT(messages)
  const { fmt } = useLocale()
  const errorText = useDescribeError()
  const invalidate = useInvalidateSubs()
  const [copied, setCopied] = useState(false)
  const build = useMutation(ContractService.method.cancellationLetter)
  const sent = useMutation(ContractService.method.markCancellationSent, {
    onSuccess: () => {
      void invalidate()
      onClose()
    },
  })
  const toRequest = (v: Values) => ({
    id: x.id,
    senderName: v.senderName.trim(),
    senderAddress: v.senderAddress.trim(),
    place: v.place.trim(),
    reason: v.reason,
    ...(v.reason !== LetterReason.ORDINARY && optionalDate(v.effective)
      ? { effective: v.effective }
      : {}),
  })
  const form = useForm<Values>({
    defaultValues: { ...loadSender(), reason: LetterReason.ORDINARY, effective: '' },
    resolver: protoResolver(CancellationLetterRequestSchema, toRequest),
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
    void run()
  }, [open, x.id])
  const { errors } = form.formState
  const reason = form.watch('reason')
  const l = build.data
  return (
    <FormDrawer
      open={open}
      onClose={onClose}
      kind={t('ct.k.title')}
      icon="file"
      title={t('letter.title', { name: displayName(x) })}
      onSubmit={() => run()}
      submitLabel={t('letter.build')}
      submitting={build.isPending}
      width={640}
      error={build.isError && t('act.failed', { reason: errorText(build.error) })}
      testId="subs-letter"
    >
      <FormRow>
        <Controller
          control={form.control}
          name="senderName"
          render={({ field }) => (
            <TextField
              label={t('letter.senderName')}
              maxLength={120}
              value={field.value}
              onChange={field.onChange}
              errorMessage={ruleText(t, errors.senderName?.type)}
            />
          )}
        />
        <Controller
          control={form.control}
          name="place"
          render={({ field }) => (
            <TextField
              label={t('letter.place')}
              maxLength={80}
              value={field.value}
              onChange={field.onChange}
              errorMessage={ruleText(t, errors.place?.type)}
            />
          )}
        />
      </FormRow>
      <Controller
        control={form.control}
        name="senderAddress"
        render={({ field }) => (
          <TextField
            label={t('letter.senderAddress')}
            multiline
            rows={2}
            maxLength={400}
            value={field.value}
            onChange={field.onChange}
            errorMessage={ruleText(t, errors.senderAddress?.type)}
          />
        )}
      />
      <FormRow>
        <Controller
          control={form.control}
          name="reason"
          render={({ field }) => (
            <Select
              label={t('letter.reason')}
              value={field.value}
              onChange={(v) => v !== null && field.onChange(v)}
              options={REASONS.map(([id, name]) => ({ id, label: t(`letter.reason.${name}`) }))}
            />
          )}
        />
        {reason !== LetterReason.ORDINARY && (
          <Controller
            control={form.control}
            name="effective"
            render={({ field }) => (
              <DatePicker
                label={t(
                  reason === LetterReason.MOVE
                    ? 'letter.effective.move'
                    : 'letter.effective.price_increase',
                )}
                optional
                value={field.value}
                onChange={field.onChange}
              />
            )}
          />
        )}
      </FormRow>
      {!x.providerAddress && <p className="muted small">{t('letter.noAddress')}</p>}
      {l && (
        <>
          <article className="subs-letter-sheet" lang="de" data-testid="subs-letter-sheet">
            <p className="subs-letter-sender">{l.sender}</p>
            <p className="subs-letter-recipient">{l.recipient}</p>
            <p className="subs-letter-date">{l.placeDate}</p>
            <p className="subs-letter-subject">{l.subject}</p>
            <p>{l.body}</p>
          </article>
          {l.end && <p className="muted small">{t('letter.end', { date: fmt.date(l.end) })}</p>}
          {l.law.length > 0 && (
            <p className="muted small">{t('letter.law', { law: l.law.join(', ') })}</p>
          )}
          {x.category === Category.RENT && (
            <p className="notice" data-testid="subs-letter-rent">
              {t('letter.rentPaper')}
            </p>
          )}
          <p className="muted small">{t('letter.send')}</p>
          <div className={s.actions}>
            <Button data-testid="subs-letter-print" onPress={printLetter}>
              {t('letter.print')}
            </Button>
            <Button
              data-testid="subs-letter-copy"
              onPress={() => {
                void navigator.clipboard
                  ?.writeText(letterText(l))
                  .then(() => setCopied(true))
                  .catch(() => setCopied(false))
              }}
            >
              {copied ? t('letter.copied') : t('letter.copy')}
            </Button>
            {x.editable && !x.cancellation && (
              <Button
                data-testid="subs-letter-sent"
                isDisabled={sent.isPending}
                onPress={() => {
                  // The end the letter names: for a move that is not the moving day (telecom: a
                  // month's notice, otherwise the next possible end), so the server's letter decides.
                  const end = reason !== LetterReason.ORDINARY ? l.end : undefined
                  sent.mutate({
                    id: x.id,
                    sentOn: todayIso(),
                    via: CancelVia.LETTER,
                    ...(end ? { effective: end } : {}),
                  })
                }}
              >
                {t('letter.markSent')}
              </Button>
            )}
          </div>
          {sent.isError && (
            <div className="notice error" role="alert">
              {t('act.failed', { reason: errorText(sent.error) })}
            </div>
          )}
        </>
      )}
    </FormDrawer>
  )
}
