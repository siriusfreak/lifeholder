import { useMutation, useQuery } from '@connectrpc/connect-query'
import { useQueryClient } from '@tanstack/react-query'
import { useEffect, useState } from 'react'
import { Link } from 'react-router'
import { svcKey } from '../../api/rpcKeys.ts'
import { links } from '../../app/links.ts'
import { ListScope, Visibility } from '../../gen/lifeholder/common/v1/scope_pb.ts'
import { type Task, TaskService } from '../../gen/lifeholder/tasks/v1/tasks_pb.ts'
import { useDescribeError } from '../../i18n/errors.ts'
import { useLocale, useT } from '../../i18n/I18nProvider.tsx'
import { Button } from '../../ui/kit/Button.tsx'
import { Chip } from '../../ui/kit/Chip.tsx'
import { useConfirm } from '../../ui/kit/Dialog.tsx'
import { Skeleton } from '../../ui/kit/QueryState.tsx'
import { RecordDrawer, type RecordNav, type RecordTab } from '../../ui/kit/RecordDrawer.tsx'
import { Select } from '../../ui/kit/Select.tsx'
import { TextField } from '../../ui/kit/TextField.tsx'
import { holderLabel } from './forms.tsx'
import { messages } from './i18n.ts'
import { StateChip, type T, untilText } from './parts.tsx'
import s from './permits.module.css'
import {
  Decision,
  type Document,
  type Holder,
  ItemStatus,
  kindName,
  needsAction,
  PermitsService,
  RESIDENCE,
  useInvalidatePermits,
} from './queries.ts'

type Tab = 'details' | 'renewal'
const NEW = '__new__'

// One personal document (?doc=<id>): Сведения with its dates, number, basis and the scan it was
// read from; Продление with the date to apply by and the task that reminds of it. A document read
// from a scan asks whose it is first. The spouse's shared document is only to look at.
export function PermitDrawer({
  doc,
  holders,
  nav,
  onEdit,
  onClose,
}: {
  doc: Document | undefined
  holders: readonly Holder[]
  nav: RecordNav
  onEdit: () => void
  onClose: () => void
}) {
  const t = useT(messages)
  const [tab, setTab] = useState<Tab>('details')
  // biome-ignore lint/correctness/useExhaustiveDependencies: a fresh tab per document.
  useEffect(() => setTab(doc && needsAction(doc) ? 'renewal' : 'details'), [doc?.id])
  const common = {
    open: true,
    onClose,
    kind: t('dr.kind'),
    icon: 'id' as const,
    nav,
    testId: 'permits-drawer',
    closeTestId: 'permits-drawer-close',
  }
  if (!doc) return <RecordDrawer {...common} status={<p className={s.muted}>{t('dr.gone')}</p>} />
  const kind = t(`kind.${kindName(doc.kind)}`)
  const proposed = doc.status === ItemStatus.PROPOSED
  const tabs: RecordTab<Tab>[] = [
    {
      id: 'details',
      label: t('dr.tab.details'),
      render: () => <Details t={t} doc={doc} holders={holders} />,
    },
    ...(doc.isMine && !proposed
      ? [
          {
            id: 'renewal' as const,
            label: t('dr.tab.renewal'),
            attn: needsAction(doc),
            render: () => <Renewal t={t} doc={doc} />,
          },
        ]
      : []),
  ]
  const holder = holders.find((h) => h.id === doc.holderId)
  return (
    <RecordDrawer<Tab>
      {...common}
      title={kind}
      meta={
        <>
          <StateChip t={t} state={doc.state} />
          <Chip
            tone={
              !doc.isMine
                ? 'neutral'
                : doc.visibility === Visibility.HOUSEHOLD
                  ? 'neutral'
                  : 'private'
            }
          >
            {!doc.isMine
              ? t('access.spouse')
              : doc.visibility === Visibility.HOUSEHOLD
                ? t('access.shared')
                : t('access.private')}
          </Chip>
        </>
      }
      byline={holder ? holderLabel(t, holder) : doc.holderName || undefined}
      notice={
        !doc.isMine ? (
          <p className={s.muted}>{t('dr.fromSpouse')}</p>
        ) : proposed ? (
          <Proposal t={t} doc={doc} holders={holders} />
        ) : undefined
      }
      tabs={tabs}
      tab={tab}
      onTabChange={setTab}
      {...(doc.isMine && !proposed
        ? { footer: <Foot t={t} doc={doc} kind={kind} onEdit={onEdit} onGone={onClose} /> }
        : {})}
    />
  )
}

function Details({ t, doc, holders }: { t: T; doc: Document; holders: readonly Holder[] }) {
  const { fmt } = useLocale()
  const holder = holders.find((h) => h.id === doc.holderId)
  const residence = RESIDENCE.has(doc.kind)
  return (
    <div className={s.tab}>
      <dl className={s.kv}>
        <div>
          <dt>{t('dr.holder')}</dt>
          <dd>{holder ? holderLabel(t, holder) : doc.holderName || doc.holderHint || '—'}</dd>
        </div>
        {doc.title && (
          <div>
            <dt>{t('form.title')}</dt>
            <dd>{doc.title}</dd>
          </div>
        )}
        {residence && (
          <div>
            <dt>{t('dr.titleUntil')}</dt>
            <dd>
              {doc.unlimited
                ? t('state.unlimited')
                : doc.titleValidUntil
                  ? fmt.date(doc.titleValidUntil)
                  : '—'}
            </dd>
          </div>
        )}
        <div>
          <dt>{residence ? t('dr.expires') : t('col.until')}</dt>
          <dd>{doc.expiresOn ? fmt.date(doc.expiresOn) : '—'}</dd>
        </div>
        {doc.issuedOn && (
          <div>
            <dt>{t('dr.issued')}</dt>
            <dd>{fmt.date(doc.issuedOn)}</dd>
          </div>
        )}
        {doc.country && (
          <div>
            <dt>{t('dr.country')}</dt>
            <dd className={s.mono}>{doc.country}</dd>
          </div>
        )}
        {doc.numberTail && (
          <div>
            <dt>{t('dr.number')}</dt>
            <dd className={s.mono}>…{doc.numberTail}</dd>
          </div>
        )}
        {doc.legalBasis && (
          <div>
            <dt>{t('dr.basis')}</dt>
            <dd>{doc.legalBasis}</dd>
          </div>
        )}
        {doc.notes && (
          <div>
            <dt>{t('dr.notes')}</dt>
            <dd className={s.pre}>{doc.notes}</dd>
          </div>
        )}
        {doc.documentId && (
          <div>
            <dt>{t('dr.scan')}</dt>
            <dd>
              <Link to={links.document(doc.documentId)} data-testid="permits-scan">
                {t('dr.scanOpen')}
              </Link>
            </dd>
          </div>
        )}
      </dl>
    </div>
  )
}

// The renewal: the date to apply by, and the task in «Дела и сроки». The daily check makes that task
// (linked to the document, so it is found here and closed when the document is renewed); the person
// can run the check now instead of making an unlinked task a second press, or the check, would
// make again. Nothing is said before the task list is read: «no task» and the button would show
// for a moment and turn into the task saving the document made.
function Renewal({ t, doc }: { t: T; doc: Document }) {
  const { fmt } = useLocale()
  const errorText = useDescribeError()
  const qc = useQueryClient()
  const [checked, setChecked] = useState(false)
  const find = (items: readonly Task[] | undefined) =>
    items?.find((x) => x.source?.subjectKind === 'permit_document' && x.source.subjectId === doc.id)
  // After «Проверить сейчас» the task list is read again until the check's task shows (the check
  // runs as a job).
  const tasks = useQuery(
    TaskService.method.listTasks,
    { scope: ListScope.MINE, pageSize: 200 },
    { refetchInterval: (q) => (checked && !find(q.state.data?.items) ? 2000 : false) },
  )
  const check = useMutation(PermitsService.method.checkPermits, {
    onSuccess: () => setChecked(true),
    onSettled: () => void qc.invalidateQueries({ queryKey: svcKey(TaskService) }),
  })
  const task = find(tasks.data?.items)
  const due = needsAction(doc)
  return (
    <div className={s.tab}>
      {due ? (
        <dl className={s.kv}>
          <div>
            <dt>{t('renew.due')}</dt>
            <dd>{doc.dueOn ? fmt.date(doc.dueOn) : untilText(t, doc, fmt.date)}</dd>
          </div>
        </dl>
      ) : (
        <p className={s.muted}>{t('renew.notNeeded')}</p>
      )}
      <section className={s.sec}>
        <h3 className={s.secTitle}>{t('renew.task')}</h3>
        {tasks.isPending ? (
          <Skeleton rows={1} />
        ) : task ? (
          <p className={s.line}>
            {task.title}{' '}
            <Link to={links.record('task', task.id)} data-testid="permits-task">
              {t('renew.taskOpen')}
            </Link>
          </p>
        ) : (
          <>
            <p className={s.muted}>{t('renew.none')}</p>
            <p className={s.muted}>{t('renew.hint')}</p>
            {due && doc.isMine && (
              <div>
                {check.isSuccess ? (
                  <p className={s.line} role="status">
                    {t('renew.checking')}
                  </p>
                ) : (
                  <Button
                    isDisabled={check.isPending}
                    onPress={() => check.mutate({})}
                    data-testid="permits-renew"
                  >
                    {t('check.now')}
                  </Button>
                )}
              </div>
            )}
          </>
        )}
        {check.isError && (
          <p className={s.error} role="alert">
            {t('failed', { reason: errorText(check.error) })}
          </p>
        )}
      </section>
    </div>
  )
}

// A document read from a scan: whose it is (a person, or a new one by the name read), then
// «Подтвердить» or «Не то».
function Proposal({ t, doc, holders }: { t: T; doc: Document; holders: readonly Holder[] }) {
  const errorText = useDescribeError()
  const invalidate = useInvalidatePermits()
  const status = useMutation(PermitsService.method.setPermitDocumentStatus, {
    onSettled: () => void invalidate(),
  })
  const [who, setWho] = useState<string>(
    doc.holderId ?? (holders.length === 1 ? holders[0]?.id : NEW) ?? NEW,
  )
  const [name, setName] = useState(doc.holderHint)
  return (
    <div className={s.proposal} data-testid="permits-proposal">
      <p className={s.muted}>
        {t('dr.proposed')}
        {doc.holderHint ? ` ${t('proposals.readName', { name: doc.holderHint })}` : ''}
      </p>
      <Select<string>
        label={t('proposals.whose')}
        value={who}
        onChange={(v) => v && setWho(v)}
        options={[
          ...holders.map((h) => ({ id: h.id, label: holderLabel(t, h) })),
          {
            id: NEW,
            label: doc.holderHint
              ? t('proposals.newPerson', { name: doc.holderHint })
              : t('proposals.newPersonBlank'),
          },
        ]}
      />
      {who === NEW && (
        <TextField label={t('holder.name')} value={name} onChange={setName} maxLength={120} />
      )}
      <div className={s.actions}>
        <Button
          variant="pri"
          isDisabled={status.isPending || (who === NEW && !name.trim())}
          onPress={() =>
            status.mutate({
              id: doc.id,
              status: Decision.CONFIRMED,
              ...(who === NEW ? { newHolderName: name.trim() } : { holderId: who }),
            })
          }
          data-testid="permits-proposal-confirm"
        >
          {t('proposals.confirm')}
        </Button>
        <Button
          variant="ghost"
          isDisabled={status.isPending}
          onPress={() => status.mutate({ id: doc.id, status: Decision.DISMISSED })}
          data-testid="permits-proposal-dismiss"
        >
          {t('proposals.dismiss')}
        </Button>
      </div>
      {status.isError && (
        <p className={s.error} role="alert">
          {t('failed', { reason: errorText(status.error) })}
        </p>
      )}
    </div>
  )
}

function Foot({
  t,
  doc,
  kind,
  onEdit,
  onGone,
}: {
  t: T
  doc: Document
  kind: string
  onEdit: () => void
  onGone: () => void
}) {
  const errorText = useDescribeError()
  const invalidate = useInvalidatePermits()
  const { confirm, dialog } = useConfirm()
  const share = useMutation(PermitsService.method.setPermitDocumentVisibility, {
    onSettled: () => void invalidate(),
  })
  const remove = useMutation(PermitsService.method.deletePermitDocument, {
    onSettled: () => void invalidate(),
  })
  const shared = doc.visibility === Visibility.HOUSEHOLD
  const err = share.error ?? remove.error
  return (
    <div className={s.foot}>
      {err != null && (
        <p className={s.error} role="alert">
          {t('failed', { reason: errorText(err) })}
        </p>
      )}
      <div className={s.footRow}>
        <Button
          variant="ghost"
          isDisabled={remove.isPending}
          onPress={() =>
            void confirm({
              title: t('doc.confirmDelete', { name: kind }),
              ...(doc.documentId ? { message: t('doc.confirmDeleteText') } : {}),
              tone: 'danger',
              confirmLabel: t('doc.delete'),
              onConfirm: async () => {
                await remove.mutateAsync({ id: doc.id })
                onGone()
              },
            })
          }
          data-testid="permits-doc-delete"
        >
          {t('doc.delete')}…
        </Button>
        <span className={s.grow} />
        <Button
          variant="ghost"
          isDisabled={share.isPending}
          onPress={() =>
            share.mutate({
              id: doc.id,
              visibility: shared ? Visibility.PRIVATE : Visibility.HOUSEHOLD,
            })
          }
          data-testid="permits-doc-share"
        >
          {shared ? t('doc.unshare') : t('doc.share')}
        </Button>
        <Button variant="pri" onPress={onEdit} data-testid="permits-doc-edit">
          {t('doc.edit')}
        </Button>
      </div>
      {dialog}
    </div>
  )
}
