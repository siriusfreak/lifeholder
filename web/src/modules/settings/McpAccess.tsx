import { timestampDate } from '@bufbuild/protobuf/wkt'
import { useMutation, useQuery } from '@connectrpc/connect-query'
import { useQueryClient } from '@tanstack/react-query'
import { useState } from 'react'
import { Link } from 'react-router'
import { svcKey } from '../../api/rpcKeys.ts'
import { AgentCallService } from '../../gen/lifeholder/agent/v1/system_pb.ts'
import {
  type McpToken,
  McpTokenKind,
  McpTokenMode,
  TokenService,
} from '../../gen/lifeholder/mcp/v1/mcp_pb.ts'
import { useDescribeError } from '../../i18n/errors.ts'
import { useLocale, useT } from '../../i18n/I18nProvider.tsx'
import { Chip } from '../../ui/kit/Chip.tsx'
import { FormDrawer } from '../../ui/kit/FormDrawer.tsx'
import { SegmentedControl } from '../../ui/kit/SegmentedControl.tsx'
import { Checkbox, Switch } from '../../ui/kit/Toggle.tsx'
import s from './mcp.module.css'
import { mcpMessages } from './mcpI18n.ts'

// The scopes a person grants beside records:read (AGENT-FIRST §3.5); mail:read:self is chosen
// when a personal token is made, and on an OAuth client's row.
export const WRITE_SCOPES = ['records:plan', 'records:apply', 'jobs:run'] as const
export type WriteScope = (typeof WRITE_SCOPES)[number]

const SCOPE_KEY = {
  'records:read': 'mcp.scope.read',
  'records:plan': 'mcp.scope.plan',
  'records:apply': 'mcp.scope.apply',
  'jobs:run': 'mcp.scope.jobs',
  'mail:read:self': 'mcp.scope.mail',
} as const

// What the server can mask in a token's answers (mcp_tokens.mask), in the server's order; a new
// token masks the identifiers.
export const MASK_CLASSES = [
  'iban',
  'card',
  'social_security',
  'tax_id',
  'id_document',
  'phone',
  'amount',
  'member_name',
  'document_text',
] as const
export type MaskClass = (typeof MASK_CLASSES)[number]
export const DEFAULT_MASK: readonly MaskClass[] = [
  'iban',
  'card',
  'social_security',
  'tax_id',
  'id_document',
]

const MASK_KEY = {
  iban: 'mcp.mask.iban',
  card: 'mcp.mask.card',
  social_security: 'mcp.mask.social_security',
  tax_id: 'mcp.mask.tax_id',
  id_document: 'mcp.mask.id_document',
  phone: 'mcp.mask.phone',
  amount: 'mcp.mask.amount',
  member_name: 'mcp.mask.member_name',
  document_text: 'mcp.mask.document_text',
} as const

function isMask(x: string): x is MaskClass {
  return (MASK_CLASSES as readonly string[]).includes(x)
}

// The ticks of what to mask, for the token drawers.
export function MaskPicker({
  value,
  onChange,
}: {
  value: ReadonlySet<MaskClass>
  onChange: (next: Set<MaskClass>) => void
}) {
  const t = useT(mcpMessages)
  return (
    <fieldset className={s.mask} data-testid="settings-mcp-mask">
      <legend className={s.maskTitle}>{t('mcp.mask.title')}</legend>
      <p className={s.meta}>{t('mcp.mask.hint')}</p>
      <div className={s.maskGrid}>
        {MASK_CLASSES.map((c) => (
          <Checkbox
            key={c}
            isSelected={value.has(c)}
            onChange={(on) => {
              const next = new Set(value)
              if (on) next.add(c)
              else next.delete(c)
              onChange(next)
            }}
            data-testid={`settings-mcp-mask-${c}`}
          >
            {t(MASK_KEY[c])}
          </Checkbox>
        ))}
      </div>
    </fieldset>
  )
}

// The token's masking as one line.
export function MaskLine({ tok }: { tok: McpToken }) {
  const t = useT(mcpMessages)
  if (tok.revokedAt) return null
  const list = tok.mask.filter(isMask).map((c) => t(MASK_KEY[c]))
  return (
    <p className={s.meta} data-testid="settings-mcp-mask-line">
      {list.length ? t('mcp.mask.list', { list: list.join(', ') }) : t('mcp.mask.none')}
    </p>
  )
}

// The token's scopes and mode as chips (a revoked token shows none).
export function AccessChips({ tok }: { tok: McpToken }) {
  const t = useT(mcpMessages)
  if (tok.revokedAt) return null
  const auto = tok.mode === McpTokenMode.AUTONOMOUS
  return (
    <span className={s.chips} data-testid="settings-mcp-access">
      <Chip tone={auto ? 'warn' : 'outline'}>
        {t(auto ? 'mcp.mode.autonomous' : 'mcp.mode.interactive')}
      </Chip>
      {tok.scopes.map((sc) => (
        <Chip key={sc} tone="neutral">
          <span className={s.scope}>{sc}</span>
        </Chip>
      ))}
    </span>
  )
}

// The connection's latest call, from the call journal.
export function LastCall({ tok }: { tok: McpToken }) {
  const t = useT(mcpMessages)
  const { fmt } = useLocale()
  const q = useQuery(AgentCallService.method.listAgentCalls, { tokenId: tok.id, pageSize: 1 })
  const c = q.data?.items[0]
  if (!c) return null
  return (
    <p className={s.meta} data-testid="settings-mcp-last-call">
      {t('mcp.lastCall', {
        tool: c.tool,
        when: c.at ? fmt.dateTime(timestampDate(c.at)) : '',
        n: q.data?.page?.totalSize ?? 1,
      })}{' '}
      <Link to={`/system/agents/calls?token=${tok.id}`}>{t('mcp.allCalls')}</Link>
    </p>
  )
}

// The drawer «Изменить» of a token: interactive or autonomous, and what it may do beyond reading.
export type TokenMode = 'interactive' | 'autonomous'

// The mode and the rights of a token, in its access drawer and in the form that makes one.
export function AccessFields({
  mode,
  onMode,
  scopes,
  onScopes,
}: {
  mode: TokenMode
  onMode: (m: TokenMode) => void
  scopes: ReadonlySet<WriteScope>
  onScopes: (next: Set<WriteScope>) => void
}) {
  const t = useT(mcpMessages)
  const toggle = (sc: WriteScope, on: boolean) => {
    const next = new Set(scopes)
    if (on) next.add(sc)
    else next.delete(sc)
    // Applying is applying one's own plans: it needs «Готовить планы», which keeps it.
    if (sc === 'records:apply' && on) next.add('records:plan')
    if (sc === 'records:plan' && !on) next.delete('records:apply')
    onScopes(next)
  }
  return (
    <>
      <SegmentedControl
        label={t('mcp.access.mode')}
        options={[
          { value: 'interactive', label: t('mcp.mode.interactiveTitle') },
          { value: 'autonomous', label: t('mcp.mode.autonomousTitle') },
        ]}
        value={mode}
        onChange={onMode}
      />
      <p className={s.meta}>
        {t(mode === 'autonomous' ? 'mcp.access.autonomousHint' : 'mcp.access.interactiveHint')}
      </p>
      <fieldset className={s.mask} data-testid="settings-mcp-rights">
        <legend className={s.maskTitle}>{t('mcp.access.rights')}</legend>
        <Switch isSelected isDisabled>
          {t(SCOPE_KEY['records:read'])} <span className={s.scope}>records:read</span>
        </Switch>
        {WRITE_SCOPES.map((sc) => (
          <Switch
            key={sc}
            isSelected={scopes.has(sc)}
            onChange={(on) => toggle(sc, on)}
            data-testid={`settings-mcp-scope-${sc.replace(':', '-')}`}
          >
            {t(SCOPE_KEY[sc])} <span className={s.scope}>{sc}</span>
          </Switch>
        ))}
      </fieldset>
    </>
  )
}

export function AccessDrawer({ tok, onClose }: { tok: McpToken | null; onClose: () => void }) {
  const t = useT(mcpMessages)
  const errorText = useDescribeError(mcpMessages)
  const queryClient = useQueryClient()
  const patch = useMutation(TokenService.method.updateMcpToken, {
    onSettled: () => queryClient.invalidateQueries({ queryKey: svcKey(TokenService) }),
  })
  const [seed, setSeed] = useState<string | null>(null)
  const [mode, setMode] = useState<TokenMode>('interactive')
  const [scopes, setScopes] = useState<Set<WriteScope>>(new Set())
  const [mail, setMail] = useState(false)
  const [mask, setMask] = useState<Set<MaskClass>>(new Set())
  if ((tok?.id ?? null) !== seed) {
    setSeed(tok?.id ?? null)
    setMode(tok?.mode === McpTokenMode.AUTONOMOUS ? 'autonomous' : 'interactive')
    setScopes(new Set(WRITE_SCOPES.filter((x) => tok?.scopes.includes(x))))
    setMail(tok?.allowMail ?? false)
    setMask(new Set(tok?.mask.filter(isMask)))
  }
  const oauth = tok?.kind === McpTokenKind.OAUTH
  return (
    <FormDrawer
      open={tok !== null}
      onClose={onClose}
      kind={t('mcp.kind')}
      title={t('mcp.access.title', { name: tok ? (oauth ? t('mcp.oauth.name') : tok.name) : '' })}
      submitLabel={t('mcp.access.save')}
      submitting={patch.isPending}
      error={patch.error ? errorText(patch.error) : undefined}
      testId="settings-mcp-access-form"
      onSubmit={async () => {
        if (!tok) return
        await patch.mutateAsync({
          id: tok.id,
          mode: mode === 'autonomous' ? McpTokenMode.AUTONOMOUS : McpTokenMode.INTERACTIVE,
          scopes: ['records:read', ...WRITE_SCOPES.filter((x) => scopes.has(x))],
          ...(oauth && mail !== tok.allowMail ? { allowMail: mail } : {}),
          masking: { classes: MASK_CLASSES.filter((c) => mask.has(c)) },
        })
        onClose()
      }}
    >
      <AccessFields mode={mode} onMode={setMode} scopes={scopes} onScopes={setScopes} />
      {oauth ? (
        <Switch isSelected={mail} onChange={setMail}>
          {t(SCOPE_KEY['mail:read:self'])} <span className={s.scope}>mail:read:self</span>
        </Switch>
      ) : (
        <p className={s.meta}>{t(tok?.allowMail ? 'mcp.access.mailOn' : 'mcp.access.mailFixed')}</p>
      )}
      <MaskPicker value={mask} onChange={setMask} />
    </FormDrawer>
  )
}
