import { useMutation } from '@connectrpc/connect-query'
import { useState } from 'react'
import { enumName } from '../../../api/restShape.ts'
import { Visibility } from '../../../gen/lifeholder/common/v1/scope_pb.ts'
import {
  CancelViaSchema,
  type GetSubscriptionResponse,
  NoticeUnitSchema,
  type StoredTermsSuggestion,
  SuggestionStatus,
} from '../../../gen/lifeholder/subscriptions/v1/subscriptions_pb.ts'
import { useDescribeError } from '../../../i18n/errors.ts'
import { useLocale } from '../../../i18n/I18nProvider.tsx'
import { Button } from '../../../ui/kit/Button.tsx'
import { ExternalLink } from '../../../ui/kit/ExternalLink.tsx'
import { CancellationForm } from '../forms/CancellationForm.tsx'
import { ContractForm } from '../forms/ContractForm.tsx'
import { LetterForm } from '../forms/LetterForm.tsx'
import { TermsForm } from '../forms/TermsForm.tsx'
import type { T } from '../parts.tsx'
import { ContractService, isShared, useInvalidateSubs } from '../queries.ts'
import s from './drawer.module.css'

// §312k BGB: online consumer contracts must offer a «Verträge hier kündigen» button.
export const KUENDIGUNGSBUTTON_URL = 'https://www.gesetze-im-internet.de/bgb/__312k.html'

type Form = 'terms' | 'contract' | 'sent' | 'confirm' | 'letter' | null

// The contract side of a subscription: terms the LLM read from a linked contract (to accept or
// dismiss), the last day to cancel, the numbers and address a Kündigung letter needs, and the
// Kündigung itself (letter, sent, confirmed). Each form is a FormDrawer.
export function ContractPart({ t, d }: { t: T; d: GetSubscriptionResponse }) {
  const x = d.subscription
  const { fmt } = useLocale()
  const errorText = useDescribeError()
  const invalidate = useInvalidateSubs()
  const [form, setForm] = useState<Form>(null)
  const undo = useMutation(ContractService.method.undoCancellation, {
    onSettled: () => void invalidate(),
  })
  if (!x) return null
  const pending = d.termsSuggestions.filter((g) => g.status === SuggestionStatus.PENDING)
  let deadline =
    x.pendingTerms > 0 ? t('terms.pending', { section: t('ct.title') }) : t('terms.none')
  if (x.cancelAnytime && x.termEnd) deadline = t('terms.anytime', { end: fmt.date(x.termEnd) })
  else if (x.cancelBy && x.termEnd)
    deadline = t('terms.cancelBy', { date: fmt.date(x.cancelBy), end: fmt.date(x.termEnd) })
  const c = x.cancellation
  const numbers = [
    x.contractNumber ? t('contracts.no', { n: x.contractNumber }) : '',
    x.customerNumber ? t('ct.customerNo', { n: x.customerNumber }) : '',
  ].filter(Boolean)
  const close = () => setForm(null)
  return (
    <section className={s.sec} aria-label={t('ct.title')} data-testid="subs-contract">
      <h3 className={s.secTitle}>{t('ct.title')}</h3>
      {pending.map((g) => (
        <SuggestionCard key={g.id} t={t} g={g} shared={isShared(x)} />
      ))}
      <p
        className={x.cancelBy && !x.cancelAnytime ? s.deadline : s.muted}
        data-testid="subs-deadline"
      >
        {deadline}
      </p>
      {numbers.length > 0 && <p>{numbers.join(' · ')}</p>}
      {x.providerAddress && <p className={s.pre}>{x.providerAddress}</p>}
      <div className={s.kuendigung} data-testid="subs-kuendigung">
        <h4 className={s.subTitle}>{t('ct.k.title')}</h4>
        {c ? (
          <p data-testid="subs-kuendigung-state">
            {t('ct.k.sent', {
              date: fmt.date(c.sentOn),
              via: t(`ct.via.${enumName(CancelViaSchema, c.via) || 'other'}` as Parameters<T>[0]),
            })}
            {c.effective ? ` ${t('ct.k.effective', { date: fmt.date(c.effective) })}` : ''}
            {c.confirmedOn ? ` ${t('ct.k.confirmed', { date: fmt.date(c.confirmedOn) })}` : ''}
          </p>
        ) : (
          <p className={s.muted}>{t('ct.k.none')}</p>
        )}
        {x.editable && (
          <div className={s.actions}>
            <Button
              size="sm"
              variant="pri"
              data-testid="subs-letter-open"
              onPress={() => setForm('letter')}
            >
              {t('ct.k.letter')}
            </Button>
            {!c && (
              <Button size="sm" data-testid="subs-mark-sent-open" onPress={() => setForm('sent')}>
                {t('ct.k.markSent')}…
              </Button>
            )}
            {c && !c.confirmedOn && (
              <Button
                size="sm"
                data-testid="subs-confirm-cancellation-open"
                onPress={() => setForm('confirm')}
              >
                {t('ct.k.confirm')}…
              </Button>
            )}
            {c && (
              <Button
                size="sm"
                variant="ghost"
                data-testid="subs-kuendigung-undo"
                isDisabled={undo.isPending}
                onPress={() => undo.mutate({ id: x.id })}
              >
                {t('ct.k.undo')}
              </Button>
            )}
            <Button
              size="sm"
              variant="ghost"
              data-testid="subs-terms-open"
              onPress={() => setForm('terms')}
            >
              {t('terms.open')}
            </Button>
            <Button
              size="sm"
              variant="ghost"
              data-testid="subs-contract-open"
              onPress={() => setForm('contract')}
            >
              {t('ct.open')}
            </Button>
          </div>
        )}
        {undo.isError && (
          <div className="notice error" role="alert">
            {t('act.failed', { reason: errorText(undo.error) })}
          </div>
        )}
        <p className={s.muted} data-testid="subs-312k">
          {t('ct.k.button')} <ExternalLink href={KUENDIGUNGSBUTTON_URL}>§312k BGB</ExternalLink>
        </p>
      </div>
      <TermsForm open={form === 'terms'} d={d} onClose={close} />
      <ContractForm open={form === 'contract'} s={x} onClose={close} />
      <CancellationForm
        open={form === 'sent' || form === 'confirm'}
        mode={form === 'confirm' ? 'confirm' : 'sent'}
        s={x}
        onClose={close}
      />
      <LetterForm open={form === 'letter'} s={x} onClose={close} />
    </section>
  )
}

function SuggestionCard({ t, g, shared }: { t: T; g: StoredTermsSuggestion; shared: boolean }) {
  const { fmt } = useLocale()
  const errorText = useDescribeError()
  const invalidate = useInvalidateSubs()
  // A private suggestion (from a document only its owner sees) on a shared subscription: accepting
  // writes its terms, numbers and address where the other member sees them, so it asks first.
  const exposes = shared && g.visibility === Visibility.PRIVATE
  const [confirming, setConfirming] = useState(false)
  const done = { onSettled: () => void invalidate() }
  const accept = useMutation(ContractService.method.acceptTermsSuggestion, done)
  const dismiss = useMutation(ContractService.method.dismissTermsSuggestion, done)
  const tm = g.terms
  const unit = tm?.noticeUnit ? enumName(NoticeUnitSchema, tm.noticeUnit) : ''
  const facts = [
    tm?.contractStart ? t('ct.sug.start', { date: fmt.date(tm.contractStart) }) : '',
    tm?.minTermMonths ? t('ct.sug.min', { n: tm.minTermMonths }) : '',
    tm?.noticeValue && unit
      ? t('ct.sug.notice', {
          n: tm.noticeValue,
          unit: t(`terms.unit.${unit}` as Parameters<T>[0]),
        })
      : '',
    g.cancelAnytime ? t('ct.sug.anytime') : '',
    g.contractNumber ? t('contracts.no', { n: g.contractNumber }) : '',
  ].filter(Boolean)
  let deadline = ''
  if (g.deadline?.termEnd)
    deadline = g.deadline.anyTime
      ? t('terms.anytime', { end: fmt.date(g.deadline.termEnd) })
      : t('terms.cancelBy', {
          date: fmt.date(g.deadline.cancelBy),
          end: fmt.date(g.deadline.termEnd),
        })
  return (
    <div className={`notice ${s.suggestion}`} data-testid="subs-terms-suggestion">
      <div>
        <strong>{t('ct.sug.from', { title: g.documentTitle })}</strong>
        {g.visibility === Visibility.PRIVATE && (
          <span className={s.muted}> · {t('sec.mailHint')}</span>
        )}
      </div>
      <div>{facts.length > 0 ? facts.join(' · ') : t('ct.sug.nothing')}</div>
      {deadline && <div>{deadline}</div>}
      {g.providerAddress && <div className={s.pre}>{g.providerAddress}</div>}
      {g.quote && <div className={s.muted}>{t('terms.quote', { quote: g.quote })}</div>}
      {g.isMine && exposes && confirming && (
        <div className="notice" role="alert" data-testid="subs-suggestion-share-warning">
          {t('ct.sug.shareWarning')}
        </div>
      )}
      {g.isMine && (
        <div className={s.actions}>
          <Button
            size="sm"
            variant="pri"
            data-testid="subs-suggestion-accept"
            isDisabled={accept.isPending}
            onPress={() =>
              exposes && !confirming
                ? setConfirming(true)
                : accept.mutate({ id: g.id, share: exposes })
            }
          >
            {exposes && confirming ? t('ct.sug.acceptShare') : t('ct.sug.accept')}
          </Button>
          <Button
            size="sm"
            variant="ghost"
            data-testid="subs-suggestion-dismiss"
            isDisabled={dismiss.isPending}
            onPress={() => dismiss.mutate({ id: g.id })}
          >
            {t('ct.sug.dismiss')}
          </Button>
        </div>
      )}
      {(accept.isError || dismiss.isError) && (
        <div className="notice error" role="alert">
          {t('act.failed', { reason: errorText(accept.error ?? dismiss.error) })}
        </div>
      )}
    </div>
  )
}
