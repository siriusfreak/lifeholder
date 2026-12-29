import { useMutation, useQuery } from '@connectrpc/connect-query'
import { useQueryClient } from '@tanstack/react-query'
import { type ReactNode, useId } from 'react'
import { svcKey } from '../../api/rpcKeys.ts'
import { links } from '../../app/links.ts'
import { Visibility } from '../../gen/lifeholder/common/v1/scope_pb.ts'
import {
  ActionStatus,
  type EmailDetail,
  type Extraction,
  ExtractionKind,
  type MailAction,
  MailService,
} from '../../gen/lifeholder/mail/v1/mail_pb.ts'
import { useDescribeError } from '../../i18n/errors.ts'
import { useLocale } from '../../i18n/I18nProvider.tsx'
import { Icon } from '../../ui/icons.tsx'
import { Avatar } from '../../ui/kit/Avatar.tsx'
import { Button, ButtonLink } from '../../ui/kit/Button.tsx'
import { Chip } from '../../ui/kit/Chip.tsx'
import { ErrorState, Skeleton } from '../../ui/kit/QueryState.tsx'
import { DocLink } from '../../ui/viewer/docLink.tsx'
import { MailBody } from './MailBody.tsx'
import s from './mail.module.css'
import {
  BankLine,
  extractionRows,
  iso,
  isShared,
  type Key,
  KIND_LABEL,
  KindChip,
  type T,
  XKindChip,
} from './parts.tsx'

// Every change here refreshes the mail lists (mail.* events arrive over SSE as well).
function useRefresh(): () => Promise<void> {
  const qc = useQueryClient()
  return () => qc.invalidateQueries({ queryKey: svcKey(MailService) })
}

function Back({ t, onBack }: { t: T; onBack: () => void }) {
  return (
    <span className={s.back}>
      <Button size="sm" variant="ghost" icon={<Icon name="back" size={16} />} onPress={onBack}>
        {t('pane.back')}
      </Button>
    </span>
  )
}

function Placeholder({ t, text, onBack }: { t: T; text: ReactNode; onBack: () => void }) {
  return (
    <section className={s.pane} aria-label={t('pane.message')} data-testid="mail-detail-empty">
      <div className={s.mail}>
        <Back t={t} onBack={onBack} />
        <p className={s.empty}>{text}</p>
      </div>
    </section>
  )
}

// The message pane (papers/inbox-mail.html, right): who wrote to whom, the attachments in
// Документы, what was found in it, the actions in the app and in Gmail, and its body — untrusted:
// the sanitised HTML in a sandboxed frame or the text, links asking first (MailBody.tsx). The mail
// is the caller's own: the server answers no one else.
export function EmailPane({ t, id, onBack }: { t: T; id: string; onBack: () => void }) {
  const q = useQuery(MailService.method.getEmail, { id })
  if (q.isPending) return <Placeholder t={t} text={<Skeleton rows={4} />} onBack={onBack} />
  if (q.isError || !q.data.email) {
    return <Placeholder t={t} text={<ErrorState error={q.error} inline />} onBack={onBack} />
  }
  return <Email t={t} e={q.data.email} onBack={onBack} />
}

function Email({ t, e, onBack }: { t: T; e: EmailDetail; onBack: () => void }) {
  const { fmt } = useLocale()
  const titleId = useId()
  const errorText = useDescribeError()
  const refresh = useRefresh()
  const done = useMutation(MailService.method.setEmailDone, { onSettled: refresh })
  const act = useMutation(MailService.method.requestEmailAction, { onSettled: refresh })
  const label = e.kind !== undefined ? KIND_LABEL[e.kind] : undefined
  const who = e.fromName || e.fromAddr
  const failed = done.error ?? act.error
  const error = failed ? errorText(failed) : null
  return (
    <section className={s.pane} aria-labelledby={titleId} data-testid="mail-detail">
      <article className={s.mail}>
        <Back t={t} onBack={onBack} />
        <div className={s.subjRow}>
          <h2 id={titleId} className={s.subj}>
            {e.subject}
          </h2>
          <a className={s.extLink} href={e.gmailUrl} target="_blank" rel="noopener noreferrer">
            {t('act.openGmail')} <Icon name="ext" size={14} />
          </a>
        </div>
        <div className={s.from}>
          <Avatar name={who} />
          <span className={s.fromWho}>
            <span className={s.who}>{who}</span> <span className={s.addr}>{e.fromAddr}</span>
          </span>
          <time className={s.when} dateTime={iso(e.receivedAt)}>
            {e.receivedAt ? fmt.dateTime(iso(e.receivedAt)) : ''}
          </time>
          <span />
          <span className={s.to}>{t('md.toOnly', { to: e.to || e.accountEmail })}</span>
          <Chip tone="private">{t('md.private')}</Chip>
        </div>
        <div className={s.chips}>
          <KindChip t={t} kind={e.kind} />
          {e.done && <Chip tone="ok">{t('row.done')}</Chip>}
        </div>
        {e.attachments.map((a) => (
          <div key={a.id} className={s.attach}>
            <span className={s.thumb} aria-hidden="true">
              <i />
              <i />
              <i />
            </span>
            <span className={s.attachName}>
              <span className={s.title}>{a.filename || t('md.file')}</span>
              <span className={s.sub}>{fmt.bytes(a.sizeBytes)}</span>
            </span>
            {a.documentId && (
              <>
                <Chip tone="ok">{t('md.inDocs')}</Chip>
                <DocLink id={a.documentId} testId="mail-attachment-open">
                  {t('md.inDocuments')}
                </DocLink>
              </>
            )}
          </div>
        ))}
        {e.extractions.length > 0 && (
          <div className={s.stack}>
            <h3 className={s.sectionT}>{t('md.found')}</h3>
            {e.extractions.map((x) => (
              <Found key={x.id} t={t} x={x} />
            ))}
          </div>
        )}
        <div className={s.actions}>
          <Button
            variant={e.done ? 'default' : 'pri'}
            isDisabled={done.isPending}
            onPress={() => done.mutate({ id: e.id, done: !e.done })}
            data-testid="mail-done"
          >
            {t(e.done ? 'act.undone' : 'act.done')}
          </Button>
          {label && !e.labels.includes(label) && (
            <Button
              isDisabled={act.isPending}
              onPress={() =>
                act.mutate({ id: e.id, kind: 'gmail.label', add: [label], approve: true })
              }
              data-testid="mail-label"
            >
              {t('act.label', { label })}
            </Button>
          )}
          {e.inInbox && (
            <Button
              variant="ghost"
              isDisabled={act.isPending}
              onPress={() => act.mutate({ id: e.id, kind: 'gmail.archive', approve: true })}
              data-testid="mail-archive"
            >
              {t('act.archive')}
            </Button>
          )}
        </div>
        {error && (
          <p className={s.error} role="alert" data-testid="mail-action-error">
            {t('act.failed', { reason: error })}
          </p>
        )}
        {e.actions.length > 0 && <ActionLog t={t} actions={e.actions} />}
        <MailBody key={e.id} t={t} id={e.id} text={e.bodyText} />
      </article>
    </section>
  )
}

// One entity found in the message: its facts, the payment the bank shows, and sharing it with the
// household (the entity only; the message stays the caller's).
function Found({ t, x }: { t: T; x: Extraction }) {
  const { fmt } = useLocale()
  return (
    <div className={s.found} data-testid="mail-extraction">
      <div className={s.chips}>
        <XKindChip t={t} kind={x.kind} />
        <span className={s.title}>{x.merchant}</span>
        <Chip tone={isShared(x) ? 'info' : 'private'}>
          {t(isShared(x) ? 'md.sharedChip' : 'md.privateChip')}
        </Chip>
      </div>
      <Facts t={t} rows={extractionRows(fmt, x)} />
      {x.total?.amount && x.kind !== ExtractionKind.OFFER && <BankLine t={t} id={x.id} />}
      <div className={s.actions}>
        <ShareButton t={t} x={x} />
      </div>
    </div>
  )
}

function Facts({ t, rows }: { t: T; rows: [Key, string][] }) {
  if (rows.length === 0) return null
  return (
    <dl className={s.facts}>
      {rows.map(([k, v]) => (
        <div key={k} className={s.fact}>
          <dt>{t(k)}</dt>
          <dd>{v}</dd>
        </div>
      ))}
    </dl>
  )
}

function ShareButton({ t, x }: { t: T; x: Extraction }) {
  const errorText = useDescribeError()
  const share = useMutation(MailService.method.updateExtraction, { onSettled: useRefresh() })
  const target = isShared(x) ? Visibility.PRIVATE : Visibility.HOUSEHOLD
  return (
    <>
      <Button
        size="sm"
        isDisabled={share.isPending}
        onPress={() => share.mutate({ id: x.id, visibility: target })}
        data-testid="mail-share"
      >
        {t(target === Visibility.HOUSEHOLD ? 'act.share' : 'act.unshare')}
      </Button>
      {share.error && (
        <span className={s.error} role="alert">
          {t('act.failed', { reason: errorText(share.error) })}
        </span>
      )}
    </>
  )
}

const ACTION_STATUS: Readonly<Record<ActionStatus, Key | undefined>> = {
  [ActionStatus.UNSPECIFIED]: undefined,
  [ActionStatus.PROPOSED]: 'action.status.proposed',
  [ActionStatus.APPROVED]: 'action.status.approved',
  [ActionStatus.REJECTED]: 'action.status.rejected',
  [ActionStatus.EXECUTED]: 'action.status.executed',
  [ActionStatus.REVERTED]: 'action.status.reverted',
  [ActionStatus.FAILED]: 'action.status.failed',
}

// What was asked of Gmail for this message, each executed change with its undo.
function ActionLog({ t, actions }: { t: T; actions: readonly MailAction[] }) {
  const revert = useMutation(MailService.method.revertEmailAction, { onSettled: useRefresh() })
  return (
    <div className={s.stack} data-testid="mail-actions">
      <h3 className={s.sectionT}>{t('md.actions')}</h3>
      <ul className={s.log}>
        {actions.map((a) => {
          const status = ACTION_STATUS[a.status]
          return (
            <li key={a.id}>
              <span>
                {a.kind === 'gmail.label'
                  ? t('action.gmail.label', { labels: [...a.add, ...a.remove].join(', ') })
                  : t('action.gmail.archive')}
                {status && <span className={s.sub}> · {t(status)}</span>}
              </span>
              {a.status === ActionStatus.EXECUTED && (
                <Button
                  size="sm"
                  variant="ghost"
                  isDisabled={revert.isPending}
                  onPress={() => revert.mutate({ id: a.id })}
                  data-testid="mail-revert"
                >
                  {t('act.revert')}
                </Button>
              )}
            </li>
          )
        })}
      </ul>
    </div>
  )
}

// An entity's pane on the receipts, orders, offers and invoices lists: its facts and payment, its
// files and mail for its owner; the spouse sees a shared one without its mail.
export function ExtractionPane({ t, id, onBack }: { t: T; id: string; onBack: () => void }) {
  const { fmt } = useLocale()
  const titleId = useId()
  const q = useQuery(MailService.method.getExtraction, { id })
  if (q.isPending) return <Placeholder t={t} text={<Skeleton rows={4} />} onBack={onBack} />
  const x = q.data?.extraction
  if (q.isError || !x) {
    return <Placeholder t={t} text={<ErrorState error={q.error} inline />} onBack={onBack} />
  }
  return (
    <section className={s.pane} aria-labelledby={titleId} data-testid="mail-detail">
      <article className={s.mail}>
        <Back t={t} onBack={onBack} />
        <div className={s.subjRow}>
          <h2 id={titleId} className={s.subj}>
            {x.merchant}
          </h2>
          <XKindChip t={t} kind={x.kind} />
        </div>
        <Facts t={t} rows={extractionRows(fmt, x)} />
        {x.total?.amount && x.kind !== ExtractionKind.OFFER && <BankLine t={t} id={x.id} />}
        {x.isMine ? (
          <div className={s.actions}>
            {(x.source?.documents ?? []).map((d) => (
              <DocLink key={d.id} id={d.id} title={d.filename} testId="mail-x-open-file">
                {t('act.openFile', { name: d.filename || t('md.file') })}
              </DocLink>
            ))}
            <ShareButton t={t} x={x} />
            {x.source && (
              <ButtonLink
                size="sm"
                variant="ghost"
                href={links.record('email', x.source.emailId, { params: { view: 'all' } })}
              >
                {t('act.openMail')}
              </ButtonLink>
            )}
          </div>
        ) : (
          <p className={s.sub} data-testid="mail-not-mine">
            {t('md.notMine', { name: x.ownerName })}
          </p>
        )}
      </article>
    </section>
  )
}
