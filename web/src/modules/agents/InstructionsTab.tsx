import { timestampDate } from '@bufbuild/protobuf/wkt'
import { useMutation, useQuery } from '@connectrpc/connect-query'
import { useState } from 'react'
import { Link } from 'react-router'
import { param, useUrlState } from '../../app/useUrlState.ts'
import type { AgentInstruction } from '../../gen/lifeholder/agent/v1/schedules_pb.ts'
import { Visibility } from '../../gen/lifeholder/common/v1/scope_pb.ts'
import { useDescribeError } from '../../i18n/errors.ts'
import { useLocale, useT } from '../../i18n/I18nProvider.tsx'
import { Icon } from '../../ui/icons.tsx'
import { Button } from '../../ui/kit/Button.tsx'
import { Chip } from '../../ui/kit/Chip.tsx'
import { question, useConfirm } from '../../ui/kit/Dialog.tsx'
import { FormDrawer } from '../../ui/kit/FormDrawer.tsx'
import { ErrorState, Skeleton } from '../../ui/kit/QueryState.tsx'
import { RecordList } from '../../ui/kit/RecordTracker.tsx'
import { SegmentedControl } from '../../ui/kit/SegmentedControl.tsx'
import { TextField } from '../../ui/kit/TextField.tsx'
import { Switch } from '../../ui/kit/Toggle.tsx'
import s from './SystemAgentsPage.module.css'
import { AgentInstructionService, type ST, useInvalidateAgents } from './systemApi.ts'
import { systemMessages } from './systemI18n.ts'
import { wordDiff } from './wordDiff.ts'

const schema = { instruction: param.string({ max: 36 }) }
const MAX = 500

// «Постоянные инструкции» (agents/system-agents.html, AGENT-FIRST §5д): short rules only a person
// writes, mine or shared; the assistant and the scheduled runs follow the active ones and quote
// them as «№3 v2». Every save is a version; either spouse edits, switches off or reverts a shared
// one, only its owner deletes it. The spouse never sees a private one. A shared one steers each
// spouse's agents in the version that spouse accepted: a version the other saved waits here as
// «Изменено супругом(ой)» (and in «Нужно решить») until it is accepted or rejected.
export function InstructionsTab() {
  const t = useT(systemMessages)
  const [url, setUrl] = useUrlState(schema)
  const [creating, setCreating] = useState(false)
  const q = useQuery(AgentInstructionService.method.listInstructions, {})
  const rows = q.data?.items ?? []
  const opened = rows.find((x) => x.id === url.instruction)
  const status = q.isPending ? (
    <Skeleton rows={3} />
  ) : q.isError ? (
    <ErrorState error={q.error} onRetry={() => void q.refetch()} />
  ) : rows.length === 0 ? (
    <p className={s.text} data-testid="agents-instructions-empty">
      {t('ins.empty')}
    </p>
  ) : undefined
  return (
    <div className={s.tab} data-testid="agents-instructions">
      <p className={s.info}>
        <Icon name="info" size={16} />
        {t('ins.banner')}
      </p>
      <RecordList<AgentInstruction>
        label={t('ins.label')}
        testId="agents-instructions-list"
        rowTestId="agents-instruction"
        rows={rows}
        rowKey={(x) => x.id}
        rowName={(x) => `№${x.no}`}
        titleLabel={t('ins.col.text')}
        title={(x) => (
          <span className={s.insText}>
            <b>№{x.no}</b> {x.text}
          </span>
        )}
        sub={(x) => (
          <>
            {x.ownerName || '—'} ·{' '}
            {x.visibility === Visibility.HOUSEHOLD ? t('ins.shared') : t('ins.mine')}
            {!x.editedByMe && x.version > 1 && ` · ${t('ins.editedBy', { who: x.editedByName })}`}
          </>
        )}
        columns={[
          {
            id: 'version',
            label: t('ins.col.version'),
            width: 'sm',
            render: (x) =>
              x.pending ? (
                <Chip tone="warn">
                  {x.acceptedVersion > 0 ? t('ins.pending') : t('ins.pendingNew')}
                </Chip>
              ) : x.active ? (
                <span className={s.muted}>v{x.version}</span>
              ) : (
                <Chip tone="neutral">{t('ins.off')}</Chip>
              ),
          },
          {
            id: 'uses',
            label: t('ins.col.uses'),
            width: 'sm',
            priority: 'low',
            render: (x) => <span className={s.muted}>{t('ins.uses', { n: x.uses })}</span>,
          },
        ]}
        tone={(x) => (x.active ? undefined : 'dim')}
        rowData={(x) => ({
          no: String(x.no),
          active: x.active ? 'yes' : 'no',
          pending: x.pending ? 'yes' : 'no',
        })}
        openId={opened?.id ?? null}
        onOpen={(id) => setUrl({ instruction: id })}
        toolbar={
          <div className={s.toolbar}>
            <span className={s.muted}>{t('ins.count', { n: rows.length })}</span>
            <Button
              size="sm"
              variant="pri"
              icon={<Icon name="plus" size={16} />}
              onPress={() => setCreating(true)}
              data-testid="agents-instruction-new"
            >
              {t('ins.new')}
            </Button>
          </div>
        }
        {...(status ? { status } : {})}
      />
      <InstructionDrawer
        t={t}
        id={creating ? 'new' : (opened?.id ?? null)}
        onClose={() => {
          setCreating(false)
          setUrl({ instruction: '' })
        }}
      />
    </div>
  )
}

function InstructionDrawer({
  t,
  id,
  onClose,
}: {
  t: ST
  id: string | 'new' | null
  onClose: () => void
}) {
  const { fmt } = useLocale()
  const errorText = useDescribeError()
  const invalidate = useInvalidateAgents()
  const { confirm, dialog } = useConfirm()
  const one = useQuery(
    AgentInstructionService.method.getInstruction,
    { id: id ?? '' },
    { enabled: id !== null && id !== 'new' },
  )
  const create = useMutation(AgentInstructionService.method.createInstruction, {
    onSettled: invalidate,
  })
  const update = useMutation(AgentInstructionService.method.updateInstruction, {
    onSettled: invalidate,
  })
  const revert = useMutation(AgentInstructionService.method.revertInstruction, {
    onSettled: invalidate,
  })
  const remove = useMutation(AgentInstructionService.method.deleteInstruction, {
    onSettled: invalidate,
  })
  const accept = useMutation(AgentInstructionService.method.acceptInstruction, {
    onSettled: invalidate,
  })
  const reject = useMutation(AgentInstructionService.method.rejectInstruction, {
    onSettled: invalidate,
  })
  const cur = id !== 'new' ? one.data?.instruction : undefined
  const [seed, setSeed] = useState<string | null>(null)
  const [text, setText] = useState('')
  const [shared, setShared] = useState(false)
  const [active, setActive] = useState(true)
  const key =
    id === null ? null : id === 'new' ? 'new' : cur ? `${cur.id}:${cur.version}` : 'loading'
  if (key !== seed) {
    setSeed(key)
    setText(cur?.text ?? '')
    setShared(cur ? cur.visibility === Visibility.HOUSEHOLD : false)
    setActive(cur?.active ?? true)
  }
  const failed =
    create.error ?? update.error ?? revert.error ?? remove.error ?? accept.error ?? reject.error
  const versions = one.data?.versions ?? []
  const uses = one.data?.uses ?? []
  return (
    <FormDrawer
      open={id !== null}
      onClose={onClose}
      kind={t('ins.kind')}
      title={cur ? t('ins.title', { no: cur.no, v: cur.version }) : t('ins.newTitle')}
      submitLabel={cur ? t('ins.saveAs', { v: cur.version + 1 }) : t('ins.create')}
      submitting={create.isPending || update.isPending}
      error={failed ? errorText(failed) : undefined}
      testId="agents-instruction-form"
      width={460}
      footerStart={
        cur?.mine ? (
          <Button
            size="sm"
            variant="danger-soft"
            data-testid="agents-instruction-delete"
            onPress={() =>
              confirm({
                ...question(t('ins.deleteConfirm', { no: cur.no })),
                confirmLabel: t('ins.deleteYes'),
                onConfirm: async () => {
                  await remove.mutateAsync({ id: cur.id })
                  onClose()
                },
              })
            }
          >
            {t('ins.delete')}
          </Button>
        ) : undefined
      }
      onSubmit={async () => {
        if (cur) {
          await update.mutateAsync({ id: cur.id, text: text.trim(), active })
        } else {
          await create.mutateAsync({
            text: text.trim(),
            visibility: shared ? Visibility.HOUSEHOLD : Visibility.PRIVATE,
            active,
          })
        }
        onClose()
      }}
    >
      {id !== 'new' && one.isPending ? (
        <Skeleton rows={3} />
      ) : (
        <>
          {cur?.pending && (
            <section
              className={s.stack}
              aria-label={t('ins.pendingTitle')}
              data-testid="agents-instruction-pending"
            >
              <h3 className={s.subhead}>{t('ins.pendingTitle')}</h3>
              <p className={s.text}>
                {cur.acceptedVersion > 0
                  ? t('ins.pendingText', {
                      who: cur.editedByName || '—',
                      v: cur.version,
                      was: cur.acceptedVersion,
                    })
                  : t('ins.pendingNewText', { who: cur.editedByName || '—' })}
              </p>
              <p className={s.insText} data-testid="agents-instruction-diff">
                {wordDiff(cur.acceptedText, cur.text).map((p, i) =>
                  p.op === 'del' ? (
                    // biome-ignore lint/suspicious/noArrayIndexKey: the parts of one fixed diff
                    <del key={i}>{p.text}</del>
                  ) : p.op === 'ins' ? (
                    // biome-ignore lint/suspicious/noArrayIndexKey: the parts of one fixed diff
                    <ins key={i}>{p.text}</ins>
                  ) : (
                    // biome-ignore lint/suspicious/noArrayIndexKey: the parts of one fixed diff
                    <span key={i}>{p.text}</span>
                  ),
                )}
              </p>
              {cur.acceptedVersion > 0 && cur.acceptedActive !== cur.active && (
                <p className={s.muted}>{cur.active ? t('ins.pendingOn') : t('ins.pendingOff')}</p>
              )}
              <div className={s.toolbar}>
                <Button
                  size="sm"
                  variant="pri"
                  isDisabled={accept.isPending || reject.isPending}
                  onPress={() => accept.mutate({ id: cur.id, version: cur.version })}
                  data-testid="agents-instruction-accept"
                >
                  {t('ins.accept')}
                </Button>
                <Button
                  size="sm"
                  variant="ghost"
                  isDisabled={accept.isPending || reject.isPending}
                  onPress={() => reject.mutate({ id: cur.id, version: cur.version })}
                  data-testid="agents-instruction-reject"
                >
                  {t('ins.reject')}
                </Button>
              </div>
            </section>
          )}
          <TextField
            label={t('ins.text')}
            description={t('ins.textHint', { n: MAX - text.length })}
            multiline
            rows={3}
            value={text}
            onChange={setText}
            maxLength={MAX}
            isRequired
            data-testid="agents-instruction-text"
          />
          <SegmentedControl<'mine' | 'shared'>
            label={t('ins.whose')}
            options={[
              { value: 'mine', label: t('ins.mine') },
              { value: 'shared', label: t('ins.shared') },
            ]}
            value={shared ? 'shared' : 'mine'}
            onChange={(v) => setShared(v === 'shared')}
            isDisabled={cur !== undefined}
          />
          <Switch isSelected={active} description={t('ins.activeHint')} onChange={setActive}>
            {t('ins.active')}
          </Switch>
          {versions.length > 0 && (
            <section className={s.stack} aria-label={t('ins.versions')}>
              <h3 className={s.subhead}>{t('ins.versions')}</h3>
              <ul className={s.versions} data-testid="agents-instruction-versions">
                {versions.map((v) => (
                  <li key={v.version} className={s.version}>
                    <span className={s.muted}>
                      v{v.version} · {v.byName || '—'} · {v.at ? fmt.date(timestampDate(v.at)) : ''}
                      {!v.active && ` · ${t('ins.off')}`}
                    </span>
                    <span className={s.insText}>{v.text}</span>
                    {cur && v.version !== cur.version && (
                      <Button
                        size="sm"
                        variant="ghost"
                        isDisabled={revert.isPending}
                        onPress={() => revert.mutate({ id: cur.id, version: v.version })}
                        data-testid="agents-instruction-revert"
                      >
                        {t('ins.revert', { v: v.version })}
                      </Button>
                    )}
                  </li>
                ))}
              </ul>
            </section>
          )}
          {cur && (
            <section className={s.stack} aria-label={t('ins.usesTitle')}>
              <h3 className={s.subhead}>{t('ins.usesTitle')}</h3>
              {uses.length === 0 ? (
                <p className={s.text}>{t('ins.notUsed')}</p>
              ) : (
                <ul className={s.versions} data-testid="agents-instruction-uses">
                  {uses.map((u) => (
                    <li
                      key={`${u.runId ?? u.conversationId}-${u.at?.seconds}`}
                      className={s.version}
                    >
                      <span className={s.muted}>
                        v{u.version} · {u.at ? fmt.dateTime(timestampDate(u.at)) : ''}
                      </span>
                      {u.conversationId ? (
                        <Link to={`/assistant?session=${u.conversationId}`}>
                          {u.scheduleName || u.conversationTitle || t('ins.conversation')}
                        </Link>
                      ) : (
                        <span>{u.scheduleName}</span>
                      )}
                    </li>
                  ))}
                </ul>
              )}
            </section>
          )}
        </>
      )}
      {dialog}
    </FormDrawer>
  )
}
