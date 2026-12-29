import { timestampDate } from '@bufbuild/protobuf/wkt'
import { useMutation, useQuery } from '@connectrpc/connect-query'
import { type ReactNode, useState } from 'react'
import { param, useUrlState } from '../../app/useUrlState.ts'
import type {
  AgentPolicy,
  KindAutonomy,
  PolicyChange,
} from '../../gen/lifeholder/agent/v1/system_pb.ts'
import { useDescribeError } from '../../i18n/errors.ts'
import { useLocale, useT } from '../../i18n/I18nProvider.tsx'
import { Icon } from '../../ui/icons.tsx'
import { Button } from '../../ui/kit/Button.tsx'
import { Card } from '../../ui/kit/Card.tsx'
import { Chip, RiskChip, type RiskClass } from '../../ui/kit/Chip.tsx'
import { FormDrawer } from '../../ui/kit/FormDrawer.tsx'
import { MoneyInput } from '../../ui/kit/MoneyInput.tsx'
import { parseMoneyInput } from '../../ui/kit/money.ts'
import { ErrorState, Skeleton } from '../../ui/kit/QueryState.tsx'
import { SegmentedControl } from '../../ui/kit/SegmentedControl.tsx'
import { Select } from '../../ui/kit/Select.tsx'
import { Sheet } from '../../ui/kit/Sheet.tsx'
import { Switch } from '../../ui/kit/Toggle.tsx'
import s from './SystemAgentsPage.module.css'
import {
  AgentPolicyService,
  Mode,
  modeText,
  Risk,
  riskCode,
  type ST,
  Surface,
  TokenService,
  useInvalidateAgents,
  useKindName,
} from './systemApi.ts'
import { systemMessages } from './systemI18n.ts'

const ALL = 'all'
const schema = { token: param.string({ max: 36 }) }
const CLASSES: readonly Risk[] = [Risk.C1, Risk.C2, Risk.C3, Risk.X]
type SurfaceId = 'mcp' | 'chat'
const SURFACE: Readonly<Record<SurfaceId, Surface>> = { mcp: Surface.MCP, chat: Surface.CHAT }
const DEFAULT = 'default'
type Choice = typeof DEFAULT | 'agent_apply' | 'human_in_app' | 'forbidden'
const CHOICE_MODE: Readonly<Record<Exclude<Choice, 'default'>, Mode>> = {
  agent_apply: Mode.AGENT_APPLY,
  human_in_app: Mode.HUMAN_IN_APP,
  forbidden: Mode.FORBIDDEN,
}

// A row of the matrix: a kind, or a whole class (kind '').
interface Subject {
  kind: string
  risk: Risk
}

// «Автономия» (agents/system-agents.html, AGENT-FIRST §5д, mockup 21): every action kind grouped by
// its class with the class ceiling, the caller's level per surface (Claude over MCP, the
// assistant) and the conditions of «По согласию»; for every connection or one token. Beside it
// what that means («Что агент сможет сам») and the log of changes. The server applies the strictest
// of this, the class, the spouse's policy on shared records and the token; nothing here can let an
// agent do more than its class allows.
export function AutonomyTab() {
  const t = useT(systemMessages)
  const errorText = useDescribeError()
  const [url, setUrl] = useUrlState(schema)
  const tokens = useQuery(TokenService.method.listMcpTokens, {})
  const live = (tokens.data?.items ?? []).filter((x) => !x.revokedAt)
  const token = live.some((x) => x.id === url.token) ? url.token : ''
  const q = useQuery(AgentPolicyService.method.getAutonomy, token ? { tokenId: token } : {})
  const [editing, setEditing] = useState<Subject | null>(null)
  const [opened, setOpened] = useState<string | null>(null)
  const invalidate = useInvalidateAgents()
  const set = useMutation(AgentPolicyService.method.setAgentPolicy, { onSettled: invalidate })
  if (q.isPending) return <Skeleton rows={6} />
  if (q.isError) return <ErrorState error={q.error} onRetry={() => void q.refetch()} />
  const { kinds, policies, changes } = q.data
  const rowOf = (subject: Subject, surface: SurfaceId): AgentPolicy | undefined =>
    policies.find(
      (p) =>
        (subject.kind ? p.actionKind === subject.kind : p.risk === subject.risk && !p.actionKind) &&
        p.surface === SURFACE[surface] &&
        (token ? p.tokenId === token : p.tokenId === undefined),
    )
  const choose = (subject: Subject, surface: SurfaceId, choice: Choice) => {
    const cur = rowOf(subject, surface)
    set.mutate({
      ...(subject.kind ? { actionKind: subject.kind } : { risk: subject.risk }),
      surface: SURFACE[surface],
      ...(token && surface === 'mcp' ? { tokenId: token } : {}),
      mode: choice === DEFAULT ? Mode.UNSPECIFIED : CHOICE_MODE[choice],
      ...(cur?.maxAmount ? { maxAmount: cur.maxAmount } : {}),
      onlyOwn: cur?.onlyOwn ?? false,
    })
  }
  const tokenName = live.find((x) => x.id === token)?.name
  return (
    <div className={s.split} data-testid="agents-autonomy">
      <div className={s.stack}>
        <p className={s.info}>
          <Icon name="info" size={16} />
          {t('auto.banner')}
        </p>
        {live.length > 0 && (
          <div className={s.toolbar}>
            <span className={s.muted}>{t('auto.for')}</span>
            {/* A segment per token where the tab is wide; on a phone they do not fit in a row
                (453 px at 390), so a select. The CSS shows one of the two. */}
            <div className={s.forSeg}>
              <SegmentedControl
                label={t('auto.for')}
                size="sm"
                options={[
                  { value: ALL, label: t('auto.allTokens') },
                  ...live.map((x) => ({ value: x.id, label: x.name })),
                ]}
                value={token || ALL}
                onChange={(v) => setUrl({ token: v === ALL ? '' : v }, { replace: true })}
              />
            </div>
            <div className={`${s.tokenSelect} ${s.forSelect}`}>
              <Select
                aria-label={t('auto.for')}
                options={[
                  { id: ALL, label: t('auto.allTokens') },
                  ...live.map((x) => ({ id: x.id, label: x.name })),
                ]}
                value={token || ALL}
                onChange={(v) => setUrl({ token: v && v !== ALL ? v : '' }, { replace: true })}
                data-testid="agents-autonomy-for"
              />
            </div>
          </div>
        )}
        {set.error && (
          <p className={s.error} role="alert">
            {t('auto.failed', { reason: errorText(set.error) })}
          </p>
        )}
        <Matrix
          t={t}
          kinds={kinds}
          rowOf={rowOf}
          token={token}
          busy={set.isPending}
          onChoose={choose}
          onConditions={setEditing}
        />
        <PhoneList t={t} kinds={kinds} onOpen={setOpened} />
      </div>
      <div className={s.aside}>
        <CanDo t={t} kinds={kinds} {...(tokenName ? { tokenName } : {})} />
        <Changes t={t} changes={changes} />
      </div>
      <KindSheet
        t={t}
        kind={kinds.find((k) => k.actionKind === opened)}
        rowOf={rowOf}
        token={token}
        busy={set.isPending}
        onChoose={choose}
        onConditions={(subj) => {
          setOpened(null)
          setEditing(subj)
        }}
        onClose={() => setOpened(null)}
      />
      <ConditionsDrawer
        t={t}
        subject={editing}
        row={editing ? rowOf(editing, 'mcp') : undefined}
        onClose={() => setEditing(null)}
        onSave={async (maxAmount, onlyOwn) => {
          if (!editing) return
          const cur = rowOf(editing, 'mcp')
          if (!cur) return // the drawer refuses: no mode of its own to keep
          await set.mutateAsync({
            ...(editing.kind ? { actionKind: editing.kind } : { risk: editing.risk }),
            surface: Surface.MCP,
            ...(token ? { tokenId: token } : {}),
            mode: cur.mode,
            ...(maxAmount ? { maxAmount: { amount: maxAmount, currency: 'EUR' } } : {}),
            onlyOwn,
          })
          setEditing(null)
        }}
      />
    </div>
  )
}

function Matrix({
  t,
  kinds,
  rowOf,
  token,
  busy,
  onChoose,
  onConditions,
}: {
  t: ST
  kinds: readonly KindAutonomy[]
  rowOf: (subject: Subject, surface: SurfaceId) => AgentPolicy | undefined
  token: string
  busy: boolean
  onChoose: (subject: Subject, surface: SurfaceId, choice: Choice) => void
  onConditions: (subject: Subject) => void
}) {
  const kindName = useKindName()
  return (
    <div className={s.tableWrap}>
      <table className={s.matrix} aria-label={t('auto.label')}>
        <thead>
          <tr>
            <th scope="col">{t('auto.col.kind')}</th>
            <th scope="col">{t('auto.col.class')}</th>
            <th scope="col">{t('auto.col.mcp')}</th>
            <th scope="col">{t('auto.col.chat')}</th>
            <th scope="col">{t('auto.col.cond')}</th>
          </tr>
        </thead>
        <FixedGroup t={t} risk="R" title={t('auto.read')} code={t('auto.readKinds')} />
        <FixedGroup t={t} risk="P" title={t('auto.plan')} code={t('auto.planKinds')} />
        {CLASSES.map((cls) => {
          const rows = kinds.filter((k) => k.risk === cls)
          const code = riskCode(cls) as RiskClass
          const agentCeiling = rows.some((k) => ceilingOf(k, 'mcp') === Mode.AGENT_APPLY)
          const subject: Subject = { kind: '', risk: cls }
          return (
            <tbody key={cls} data-testid="agents-class" data-class={code}>
              <tr>
                <th colSpan={5} scope="colgroup" className={s.groupHead}>
                  <span className={s.cluster}>
                    <RiskChip risk={code} compact />
                    {t(`auto.class.${code}` as const)}
                    <span className={s.muted}>
                      {t(agentCeiling ? 'auto.ceiling.agent' : 'auto.ceiling.app')}
                    </span>
                  </span>
                </th>
              </tr>
              <tr data-testid="agents-class-row">
                <td>
                  <span className={s.cellTitle}>{t('auto.wholeClass')}</span>
                  <span className={s.cellKind}>{t('auto.wholeClassKind', { cls: code })}</span>
                </td>
                <td>
                  <RiskChip risk={code} compact />
                </td>
                {(['mcp', 'chat'] as const).map((sf) => (
                  <td key={sf}>
                    <ModeSelect
                      t={t}
                      label={t('auto.modeFor', {
                        kind: t('auto.wholeClass'),
                        surface: t(`auto.col.${sf}`),
                      })}
                      allowAgent={sf === 'mcp' && agentCeiling}
                      row={rowOf(subject, sf)}
                      disabled={busy || (sf === 'chat' && token !== '')}
                      onChange={(c) => onChoose(subject, sf, c)}
                    />
                  </td>
                ))}
                <td />
              </tr>
              {rows.map((k) => {
                const subj: Subject = { kind: k.actionKind, risk: k.risk }
                const mcpRow = rowOf(subj, 'mcp')
                const canAgent = ceilingOf(k, 'mcp') === Mode.AGENT_APPLY
                return (
                  <tr key={k.actionKind} data-testid="agents-kind" data-kind={k.actionKind}>
                    <td>
                      <span className={s.cellTitle}>{kindName(k.actionKind)}</span>
                      <span className={s.cellKind}>{k.actionKind}</span>
                    </td>
                    <td>
                      <RiskChip risk={code} compact />
                    </td>
                    {(['mcp', 'chat'] as const).map((sf) => (
                      <td key={sf} data-surface={sf} data-effective={Mode[effectiveOf(k, sf)]}>
                        <ModeSelect
                          t={t}
                          label={t('auto.modeFor', {
                            kind: kindName(k.actionKind),
                            surface: t(`auto.col.${sf}`),
                          })}
                          allowAgent={sf === 'mcp' && canAgent}
                          row={rowOf(subj, sf)}
                          effective={effectiveOf(k, sf)}
                          disabled={busy || (sf === 'chat' && token !== '')}
                          onChange={(c) => onChoose(subj, sf, c)}
                        />
                      </td>
                    ))}
                    <td>
                      <span className={s.cluster}>
                        <ConditionChips t={t} row={mcpRow} mail={k.mail} />
                        {canAgent && (
                          <Button
                            size="sm"
                            variant="ghost"
                            onPress={() => onConditions(subj)}
                            data-testid="agents-conditions"
                            aria-label={t('cond.editFor', { kind: kindName(k.actionKind) })}
                          >
                            {t('cond.edit')}
                          </Button>
                        )}
                      </span>
                    </td>
                  </tr>
                )
              })}
            </tbody>
          )
        })}
      </table>
      <p className={s.foot}>{t('auto.foot', { n: kinds.length })}</p>
    </div>
  )
}

// On a phone (agents/system-agents.html, «Автономия: список → деталь»): the kinds as a list in two
// groups, own records (C1) and the rest, each with its effective levels in words; a row opens the
// kind in a sheet, where its levels and conditions are set.
function PhoneList({
  t,
  kinds,
  onOpen,
}: {
  t: ST
  kinds: readonly KindAutonomy[]
  onOpen: (kind: string) => void
}) {
  const kindName = useKindName()
  const groups = [
    { id: 'own', title: t('auto.phone.own'), rows: kinds.filter((k) => k.risk === Risk.C1) },
    { id: 'rest', title: t('auto.phone.rest'), rows: kinds.filter((k) => k.risk !== Risk.C1) },
  ]
  return (
    <div className={s.phoneList} data-testid="agents-autonomy-phone">
      {groups.map((g) =>
        g.rows.length === 0 ? null : (
          <section key={g.id} className={s.phoneGroup} aria-label={g.title}>
            <h3 className={s.phoneHead}>{g.title}</h3>
            <ul className={s.phoneRows}>
              {g.rows.map((k) => {
                const code = riskCode(k.risk) as RiskClass
                const mcp = effectiveOf(k, 'mcp')
                const chat = effectiveOf(k, 'chat')
                return (
                  <li key={k.actionKind}>
                    <button
                      type="button"
                      className={s.phoneRow}
                      onClick={() => onOpen(k.actionKind)}
                      data-testid="agents-phone-kind"
                      data-kind={k.actionKind}
                    >
                      <RiskChip risk={code} compact />
                      <span className={s.phoneMain}>
                        <span className={s.cellTitle}>{kindName(k.actionKind)}</span>
                        <span className={s.muted}>
                          {mcp === chat
                            ? modeText(t, mcp)
                            : t('auto.phone.both', {
                                mcp: modeText(t, mcp),
                                chat: modeText(t, chat),
                              })}
                        </span>
                      </span>
                      <Icon name="chevron" size={16} />
                    </button>
                  </li>
                )
              })}
            </ul>
          </section>
        ),
      )}
    </div>
  )
}

// One kind on a phone: its level per surface and its conditions.
function KindSheet({
  t,
  kind,
  rowOf,
  token,
  busy,
  onChoose,
  onConditions,
  onClose,
}: {
  t: ST
  kind: KindAutonomy | undefined
  rowOf: (subject: Subject, surface: SurfaceId) => AgentPolicy | undefined
  token: string
  busy: boolean
  onChoose: (subject: Subject, surface: SurfaceId, choice: Choice) => void
  onConditions: (subject: Subject) => void
  onClose: () => void
}) {
  const kindName = useKindName()
  const subj: Subject | null = kind ? { kind: kind.actionKind, risk: kind.risk } : null
  const canAgent = kind ? ceilingOf(kind, 'mcp') === Mode.AGENT_APPLY : false
  return (
    <Sheet
      title={kind ? kindName(kind.actionKind) : ''}
      isOpen={kind !== undefined}
      onOpenChange={(o) => !o && onClose()}
    >
      {kind && subj && (
        <div className={s.stack} data-testid="agents-kind-sheet">
          <span className={s.cluster}>
            <RiskChip risk={riskCode(kind.risk) as RiskClass} compact />
            <span className={s.cellKind}>{kind.actionKind}</span>
          </span>
          {(['mcp', 'chat'] as const).map((sf) => (
            <div key={sf} className={s.phoneSurface}>
              <span className={s.cellTitle}>{t(`auto.col.${sf}`)}</span>
              <ModeSelect
                t={t}
                label={t('auto.modeFor', {
                  kind: kindName(kind.actionKind),
                  surface: t(`auto.col.${sf}`),
                })}
                allowAgent={sf === 'mcp' && canAgent}
                row={rowOf(subj, sf)}
                effective={effectiveOf(kind, sf)}
                disabled={busy || (sf === 'chat' && token !== '')}
                onChange={(c) => onChoose(subj, sf, c)}
              />
            </div>
          ))}
          <span className={s.cluster}>
            <ConditionChips t={t} row={rowOf(subj, 'mcp')} mail={kind.mail} />
            {canAgent && (
              <Button size="sm" variant="ghost" onPress={() => onConditions(subj)}>
                {t('cond.edit')}
              </Button>
            )}
          </span>
        </div>
      )}
    </Sheet>
  )
}

function ceilingOf(k: KindAutonomy, sf: SurfaceId): Mode {
  return k.surfaces.find((x) => x.surface === SURFACE[sf])?.ceiling ?? Mode.HUMAN_IN_APP
}

function effectiveOf(k: KindAutonomy, sf: SurfaceId): Mode {
  return k.surfaces.find((x) => x.surface === SURFACE[sf])?.effective ?? Mode.HUMAN_IN_APP
}

// R and P: always «Авто» (reading and planning change nothing); no policy row.
function FixedGroup({
  t,
  risk,
  title,
  code,
}: {
  t: ST
  risk: 'R' | 'P'
  title: string
  code: string
}) {
  return (
    <tbody>
      <tr>
        <th colSpan={5} scope="colgroup" className={s.groupHead}>
          <span className={s.cluster}>
            <RiskChip risk={risk} compact />
            {t(`auto.class.${risk}` as const)}
            <span className={s.muted}>{t('auto.ceiling.auto')}</span>
          </span>
        </th>
      </tr>
      <tr>
        <td>
          <span className={s.cellTitle}>{title}</span>
          <span className={s.cellKind}>{code}</span>
        </td>
        <td>
          <RiskChip risk={risk} compact />
        </td>
        <td>
          <span className={s.lock}>
            <Icon name="check" size={14} />
            {t('auto.always')}
          </span>
        </td>
        <td>
          <span className={s.lock}>
            <Icon name="check" size={14} />
            {t('auto.always')}
          </span>
        </td>
        <td />
      </tr>
    </tbody>
  )
}

function choiceOf(row: AgentPolicy | undefined): Choice {
  switch (row?.mode) {
    case Mode.AGENT_APPLY:
      return 'agent_apply'
    case Mode.HUMAN_IN_APP:
      return 'human_in_app'
    case Mode.FORBIDDEN:
      return 'forbidden'
  }
  return DEFAULT
}

// The level of one kind (or class) on one surface: the default (what holds without a row) or a
// level the ceiling allows; below it what holds now when that is stricter (a token, the class).
function ModeSelect({
  t,
  label,
  allowAgent,
  row,
  effective,
  disabled,
  onChange,
}: {
  t: ST
  label: string
  allowAgent: boolean
  row: AgentPolicy | undefined
  effective?: Mode
  disabled: boolean
  onChange: (c: Choice) => void
}) {
  const choice = choiceOf(row)
  const options: { id: Choice; label: string }[] = [
    { id: DEFAULT, label: t('mode.default') },
    ...(allowAgent || choice === 'agent_apply'
      ? [{ id: 'agent_apply' as const, label: t('mode.agent_apply') }]
      : []),
    { id: 'human_in_app', label: t('mode.human_in_app') },
    { id: 'forbidden', label: t('mode.forbidden') },
  ]
  return (
    <div className={s.modeCell}>
      <Select<Choice>
        aria-label={label}
        options={options}
        value={choice}
        isDisabled={disabled}
        onChange={(v) => v && v !== choice && onChange(v)}
        data-testid="agents-mode"
      />
      {effective !== undefined && (
        <span className={s.effective} data-mode={Mode[effective]}>
          {effective === Mode.FORBIDDEN && <Icon name="x" size={12} />}
          {effective === Mode.HUMAN_IN_APP && <Icon name="lock" size={12} />}
          {effective === Mode.AGENT_APPLY && <Icon name="check" size={12} />}
          {modeText(t, effective)}
        </span>
      )}
    </div>
  )
}

function ConditionChips({ t, row, mail }: { t: ST; row: AgentPolicy | undefined; mail: boolean }) {
  const { fmt } = useLocale()
  const chips: ReactNode[] = []
  if (mail)
    chips.push(
      <Chip key="mail" tone="private" icon={<Icon name="lock" size={12} />}>
        {t('cond.mail')}
      </Chip>,
    )
  if (row?.maxAmount)
    chips.push(
      <Chip key="max" tone="outline">
        {t('cond.max', { amount: fmt.money(row.maxAmount.amount, row.maxAmount.currency) })}
      </Chip>,
    )
  if (row?.onlyOwn)
    chips.push(
      <Chip key="own" tone="outline">
        {t('cond.own')}
      </Chip>,
    )
  if (row?.minConfidence !== undefined)
    chips.push(
      <Chip key="conf" tone="outline">
        {t('cond.conf', { n: row.minConfidence })}
      </Chip>,
    )
  return <>{chips}</>
}

function ConditionsDrawer({
  t,
  subject,
  row,
  onClose,
  onSave,
}: {
  t: ST
  subject: Subject | null
  row: AgentPolicy | undefined
  onClose: () => void
  onSave: (maxAmount: string, onlyOwn: boolean) => Promise<void>
}) {
  const kindName = useKindName()
  const errorText = useDescribeError()
  const [max, setMax] = useState('')
  const [own, setOwn] = useState(false)
  const [seed, setSeed] = useState<string | null>(null)
  const [error, setError] = useState<string | null>(null)
  const [saving, setSaving] = useState(false)
  const key = subject ? `${subject.kind}:${subject.risk}` : null
  if (key !== seed) {
    setSeed(key)
    setMax(row?.maxAmount?.amount.replace('.', ',') ?? '')
    setOwn(row?.onlyOwn ?? false)
    setError(null)
  }
  const parsed = max.trim() === '' ? '' : parseMoneyInput(max)
  return (
    <FormDrawer
      open={subject !== null}
      onClose={onClose}
      kind={t('cond.kind')}
      title={subject ? t('cond.editFor', { kind: kindName(subject.kind) }) : t('cond.title')}
      submitLabel={t('cond.save')}
      submitting={saving}
      error={error}
      testId="agents-conditions-form"
      onSubmit={async () => {
        if (parsed === null) return
        // Conditions are stored with a mode: on «По умолчанию» saving them would pin a mode the
        // person did not choose, so the kind needs its own mode first.
        if (!row) {
          setError(t('cond.needsMode'))
          return
        }
        setSaving(true)
        try {
          await onSave(parsed, own)
        } catch (e) {
          setError(errorText(e))
        } finally {
          setSaving(false)
        }
      }}
    >
      <p className={s.text}>{t('cond.lead')}</p>
      {!row && (
        <p className={s.info} data-testid="agents-conditions-default">
          <Icon name="info" size={16} />
          {t('cond.needsMode')}
        </p>
      )}
      <MoneyInput
        label={t('cond.maxLabel')}
        description={t('cond.maxHint')}
        optional
        value={max}
        onChange={setMax}
        data-testid="agents-conditions-max"
      />
      <Switch isSelected={own} description={t('cond.ownHint')} onChange={setOwn}>
        {t('cond.ownLabel')}
      </Switch>
    </FormDrawer>
  )
}

// «Что агент сможет сам»: the effective levels as sentences.
function CanDo({
  t,
  kinds,
  tokenName,
}: {
  t: ST
  kinds: readonly KindAutonomy[]
  tokenName?: string
}) {
  const kindName = useKindName()
  const apply = kinds.filter((k) => effectiveOf(k, 'mcp') === Mode.AGENT_APPLY)
  const forbidden = kinds.filter(
    (k) => effectiveOf(k, 'mcp') === Mode.FORBIDDEN || effectiveOf(k, 'chat') === Mode.FORBIDDEN,
  )
  const anyAgent = kinds.some((k) => ceilingOf(k, 'mcp') === Mode.AGENT_APPLY)
  return (
    <Card title={t('can.title')}>
      <ul className={s.can} data-testid="agents-can">
        {apply.length > 0 ? (
          <li data-tone="ok">
            <Icon name="check" size={16} />
            {t('can.apply', { list: apply.map((k) => kindName(k.actionKind)).join(', ') })}
          </li>
        ) : (
          <li data-tone="ask">
            <Icon name="clock" size={16} />
            {t('can.applyNone')}
          </li>
        )}
        {tokenName && anyAgent && apply.length === 0 && (
          <li data-tone="ask">
            <Icon name="lock" size={16} />
            {t('can.token', { name: tokenName })}
          </li>
        )}
        <li data-tone="ask">
          <Icon name="clock" size={16} />
          {t('can.app')}
        </li>
        <li data-tone="ask">
          <Icon name="lock" size={16} />
          {t('can.mail')}
        </li>
        {forbidden.length > 0 && (
          <li data-tone="no">
            <Icon name="x" size={16} />
            {t('can.forbidden', { list: forbidden.map((k) => kindName(k.actionKind)).join(', ') })}
          </li>
        )}
      </ul>
    </Card>
  )
}

function Changes({ t, changes }: { t: ST; changes: readonly PolicyChange[] }) {
  const { fmt } = useLocale()
  const kindName = useKindName()
  return (
    <Card title={t('changes.title')}>
      {changes.length === 0 ? (
        <p className={s.text}>{t('changes.empty')}</p>
      ) : (
        <ul className={s.changes} data-testid="agents-policy-changes">
          {changes.map((c) => {
            const subject = c.actionKind
              ? kindName(c.actionKind)
              : `${t('auto.wholeClass')} ${riskCode(c.risk ?? Risk.UNSPECIFIED) ?? ''}`
            const where =
              c.surface === Surface.MCP
                ? t('auto.col.mcp')
                : c.surface === Surface.CHAT
                  ? t('auto.col.chat')
                  : t('changes.everywhere')
            const same = c.before === c.after
            return (
              <li key={c.id} className={s.change}>
                <span className={s.muted}>{c.at ? fmt.dateTime(timestampDate(c.at)) : ''}</span>
                <span>
                  {subject}, {where}
                  {c.tokenId && ` (${t('changes.token')})`}:{' '}
                  {same ? (
                    t('changes.conditions')
                  ) : (
                    <>
                      <s>{c.before ? modeText(t, c.before) : t('changes.default')}</s> →{' '}
                      {c.after ? modeText(t, c.after) : t('changes.default')}
                    </>
                  )}
                </span>
              </li>
            )
          })}
        </ul>
      )}
    </Card>
  )
}
