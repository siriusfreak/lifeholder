import type { MessageInitShape } from '@bufbuild/protobuf'
import { timestampDate } from '@bufbuild/protobuf/wkt'
import { useMutation, useQuery } from '@connectrpc/connect-query'
import { useQueryClient } from '@tanstack/react-query'
import { useCallback, useRef, useState } from 'react'
import { useController } from 'react-hook-form'
import { svcKey } from '../../api/rpcKeys.ts'
import { TextCtl, useObligationForm } from '../../components/obligations/form.tsx'
import {
  CreateMcpTokenRequestSchema,
  type CreateMcpTokenResponse,
  type McpToken,
  McpTokenKind,
  McpTokenMode,
  TokenService,
} from '../../gen/lifeholder/mcp/v1/mcp_pb.ts'
import { useDescribeError } from '../../i18n/errors.ts'
import { useLocale, useT } from '../../i18n/I18nProvider.tsx'
import { Icon } from '../../ui/icons.tsx'
import { Button } from '../../ui/kit/Button.tsx'
import { Card } from '../../ui/kit/Card.tsx'
import { Chip } from '../../ui/kit/Chip.tsx'
import { question, useConfirm } from '../../ui/kit/Dialog.tsx'
import { FormDrawer } from '../../ui/kit/FormDrawer.tsx'
import { QueryState, Skeleton } from '../../ui/kit/QueryState.tsx'
import { Switch } from '../../ui/kit/Toggle.tsx'
import {
  AccessChips,
  AccessDrawer,
  AccessFields,
  DEFAULT_MASK,
  LastCall,
  MASK_CLASSES,
  type MaskClass,
  MaskLine,
  MaskPicker,
  type TokenMode,
  WRITE_SCOPES,
  type WriteScope,
} from './McpAccess.tsx'
import s from './mcp.module.css'
import { mcpMessages } from './mcpI18n.ts'

// The MCP server's address on this origin (the endpoint lives outside /api).
function endpointURL(path: string): string {
  return new URL(path || '/mcp', window.location.origin).href
}

export function claudeCodeCommand(url: string, secret: string): string {
  return `claude mcp add --transport http lifeholder ${url} --header "Authorization: Bearer ${secret}"`
}

// The local port Claude Code listens on for the OAuth redirect; the Keycloak client allows
// exactly http://localhost:33418/callback (ARCHITECTURE.md §9.70).
export const oauthCallbackPort = 33418

export function claudeCodeOAuthCommand(url: string, clientID: string): string {
  return `claude mcp add --transport http --callback-port ${oauthCallbackPort} --client-id ${clientID} lifeholder ${url}`
}

export function mcpJSONConfig(url: string, secret: string): string {
  return JSON.stringify(
    {
      mcpServers: {
        lifeholder: { type: 'http', url, headers: { Authorization: `Bearer ${secret}` } },
      },
    },
    null,
    2,
  )
}

function useInvalidateTokens(): () => Promise<void> {
  const queryClient = useQueryClient()
  return useCallback(
    () => queryClient.invalidateQueries({ queryKey: svcKey(TokenService) }),
    [queryClient],
  )
}

export interface McpCardProps {
  // The heading level in the page outline (h2 by default, h3 under a section heading).
  headingLevel?: 2 | 3
  // Each connection's latest call from the call journal («Система → Агенты → Подключения»).
  calls?: boolean
}

// «Подключения»: the caller's personal tokens for /mcp and the OAuth clients they signed in with:
// list, create (the secret and a Claude Code config are shown once), the rights of each (changes,
// mail), revoke or block. The server answers only the caller's own tokens; the partner never
// sees them.
export function McpCard({ headingLevel = 2, calls = false }: McpCardProps) {
  const t = useT(mcpMessages)
  const tokens = useQuery(TokenService.method.listMcpTokens, {})
  const [created, setCreated] = useState<CreateMcpTokenResponse | null>(null)
  const [creating, setCreating] = useState(false)
  const [editing, setEditing] = useState<McpToken | null>(null)
  const url = endpointURL(tokens.data?.path ?? '/mcp')
  return (
    <div data-testid="settings-mcp">
      <Card
        title={t('mcp.title')}
        level={headingLevel}
        actions={
          !created && (
            <Button
              size="sm"
              variant="pri"
              icon={<Icon name="plus" size={16} />}
              onPress={() => setCreating(true)}
              data-testid="settings-mcp-new"
            >
              {t('mcp.new')}
            </Button>
          )
        }
      >
        <div className={s.body}>
          <p className={s.lead}>{t('mcp.intro')}</p>
          {created && <SecretOnce created={created} url={url} onDone={() => setCreated(null)} />}
          <QueryState query={tokens} loading={<Skeleton rows={2} />} inline>
            {(data) => (
              <>
                {data.oauthClientId && <OAuthSetup url={url} clientID={data.oauthClientId} />}
                {data.items.length === 0 ? (
                  <p className={s.lead} data-testid="settings-mcp-empty">
                    {t('mcp.empty')}
                  </p>
                ) : (
                  <ul className={s.items}>
                    {data.items.map((tok) => (
                      <TokenRow
                        key={tok.id}
                        tok={tok}
                        calls={calls}
                        onEdit={() => setEditing(tok)}
                      />
                    ))}
                  </ul>
                )}
                <details className={s.more} data-testid="settings-mcp-tools">
                  <summary className={s.summary}>
                    {t('mcp.tools', { count: String(data.tools.length) })}
                  </summary>
                  <div className={s.moreBody}>
                    <p className={s.meta}>{data.tools.join(', ')}</p>
                    {data.mailTools.length > 0 && (
                      <p className={s.meta}>
                        {t('mcp.toolsMail', { list: data.mailTools.join(', ') })}
                      </p>
                    )}
                    {data.writeTools.length > 0 && (
                      <p className={s.meta}>
                        {t('mcp.toolsWrite', { list: data.writeTools.join(', ') })}
                      </p>
                    )}
                    <p className={s.meta}>{t('mcp.network', { url })}</p>
                  </div>
                </details>
              </>
            )}
          </QueryState>
        </div>
      </Card>
      <AccessDrawer tok={editing} onClose={() => setEditing(null)} />
      <CreateToken
        open={creating}
        onClose={() => setCreating(false)}
        onCreated={(c) => {
          setCreating(false)
          setCreated(c)
        }}
      />
    </div>
  )
}

function TokenRow({ tok, calls, onEdit }: { tok: McpToken; calls: boolean; onEdit: () => void }) {
  const t = useT(mcpMessages)
  const { fmt } = useLocale()
  const errorText = useDescribeError(mcpMessages)
  const invalidate = useInvalidateTokens()
  const { confirm, dialog } = useConfirm()
  const revoke = useMutation(TokenService.method.revokeMcpToken, { onSettled: invalidate })
  const patch = useMutation(TokenService.method.updateMcpToken, { onSettled: invalidate })
  const oauth = tok.kind === McpTokenKind.OAUTH
  const name = oauth ? t('mcp.oauth.name') : tok.name
  const revoked = Boolean(tok.revokedAt)
  const pending = patch.isPending ? patch.variables : undefined
  // «Чтение и запись» is every write scope; a token with some of them (plans only) shows its
  // scopes and has the switch off, which grants them all.
  const fullWrite =
    tok.scopes.length === 0 ? tok.allowWrite : WRITE_SCOPES.every((x) => tok.scopes.includes(x))
  const allowWrite = pending?.allowWrite ?? fullWrite
  // What the person must see at a glance: the token can change data (records:apply or jobs:run),
  // even when the switch is off because a write scope is missing (apply without jobs:run).
  const changesData =
    pending?.allowWrite ??
    (tok.scopes.length === 0
      ? tok.allowWrite
      : tok.scopes.includes('records:apply') || tok.scopes.includes('jobs:run'))
  const allowMail = pending?.allowMail ?? tok.allowMail
  const created = tok.createdAt ? fmt.date(timestampDate(tok.createdAt)) : '—'
  const meta = [
    oauth
      ? t('mcp.oauth.since', { when: created, client: tok.clientId ?? '' })
      : t('mcp.created', { when: created }),
    tok.lastUsedAt
      ? t('mcp.used', { when: fmt.dateTime(timestampDate(tok.lastUsedAt)) })
      : t('mcp.neverUsed'),
  ].join(' · ')
  const failed = revoke.error ?? patch.error
  return (
    <li
      className={s.item}
      data-testid="settings-mcp-token"
      data-id={tok.id}
      data-kind={oauth ? 'oauth' : 'personal'}
      data-revoked={revoked ? '' : undefined}
    >
      <div className={s.itemMain}>
        <div className={s.itemTitle}>
          <b className={s.name}>{name}</b>
          {!oauth && tok.hint && (
            <span className={s.hint}>{t('mcp.hint', { hint: tok.hint })}</span>
          )}
          {oauth && <Chip tone="outline">{t('mcp.oauth.chip')}</Chip>}
          {changesData && (
            <span data-testid="settings-mcp-rw">
              <Chip tone="danger">
                {allowWrite ? t('mcp.tokens.readWriteBadge') : t('mcp.tokens.changesBadge')}
              </Chip>
            </span>
          )}
          {allowMail && <Chip tone="warn">{t('mcp.chipMail')}</Chip>}
          {revoked && oauth && (
            <span data-testid="settings-mcp-blocked">
              <Chip tone="neutral">{t('mcp.oauth.blocked')}</Chip>
            </span>
          )}
          {revoked && !oauth && (
            <span data-testid="settings-mcp-revoked">
              <Chip tone="neutral">{t('mcp.chipRevoked')}</Chip>
            </span>
          )}
        </div>
        <p className={s.meta}>{meta}</p>
        <AccessChips tok={tok} />
        <MaskLine tok={tok} />
        {calls && !revoked && <LastCall tok={tok} />}
        {!revoked && (
          <>
            <Switch
              isSelected={allowWrite}
              isDisabled={patch.isPending}
              onChange={(v) => patch.mutate({ id: tok.id, allowWrite: v })}
              data-testid="settings-mcp-token-write"
            >
              {t('mcp.tokens.allowWrite')}
            </Switch>
            {changesData && !allowWrite && (
              <p className={s.meta} data-testid="settings-mcp-partial">
                {t('mcp.tokens.partialWrite')}
              </p>
            )}
            {/* A personal token's mail access is chosen when it is created. */}
            {oauth && (
              <Switch
                isSelected={allowMail}
                isDisabled={patch.isPending}
                onChange={(v) => patch.mutate({ id: tok.id, allowMail: v })}
                data-testid="settings-mcp-token-mail"
              >
                {t('mcp.allowMail')}
              </Switch>
            )}
          </>
        )}
        {failed && (
          <p className={s.error} role="alert">
            {errorText(failed)}
          </p>
        )}
      </div>
      <div className={s.actions}>
        {revoked && oauth && (
          <Button
            size="sm"
            isDisabled={patch.isPending}
            onPress={() => patch.mutate({ id: tok.id, enabled: true })}
            data-testid="settings-mcp-enable"
          >
            {t('mcp.oauth.enable')}
          </Button>
        )}
        {!revoked && (
          <Button size="sm" onPress={onEdit} data-testid="settings-mcp-edit">
            {t('mcp.edit')}
          </Button>
        )}
        {!revoked && (
          <Button
            size="sm"
            variant="danger-soft"
            isDisabled={revoke.isPending}
            data-testid="settings-mcp-revoke"
            onPress={() =>
              confirm({
                ...question(oauth ? t('mcp.oauth.blockConfirm') : t('mcp.revokeConfirm', { name })),
                confirmLabel: oauth ? t('mcp.oauth.blockYes') : t('mcp.revokeYes'),
                onConfirm: () => revoke.mutateAsync({ id: tok.id }),
              })
            }
          >
            {oauth ? t('mcp.oauth.block') : t('mcp.revoke')}
          </Button>
        )}
      </div>
      {dialog}
    </li>
  )
}

// Sign-in with Keycloak (§9.70): no secret to copy, the client opens the browser itself.
function OAuthSetup({ url, clientID }: { url: string; clientID: string }) {
  const t = useT(mcpMessages)
  return (
    <details className={s.more} data-testid="settings-mcp-oauth">
      <summary className={s.summary}>{t('mcp.oauth.title')}</summary>
      <div className={s.moreBody}>
        <p className={s.meta}>{t('mcp.oauth.intro')}</p>
        <CopyBlock
          text={claudeCodeOAuthCommand(url, clientID)}
          testId="settings-mcp-oauth-command"
        />
        <p className={s.meta}>{t('mcp.oauth.then')}</p>
      </div>
    </details>
  )
}

interface NewToken {
  name: string
  allowMail: boolean
  mode: TokenMode
  scopes: WriteScope[]
  mask: MaskClass[]
}

function CreateToken({
  open,
  onClose,
  onCreated,
}: {
  open: boolean
  onClose: () => void
  onCreated: (c: CreateMcpTokenResponse) => void
}) {
  const t = useT(mcpMessages)
  const invalidate = useInvalidateTokens()
  const create = useMutation(TokenService.method.createMcpToken)
  // The answer of the create, handed on once the drawer is done.
  const answer = useRef<CreateMcpTokenResponse | null>(null)
  const f = useObligationForm({
    open,
    initial: (): NewToken => ({
      name: '',
      allowMail: false,
      mode: 'interactive',
      scopes: [],
      mask: [...DEFAULT_MASK],
    }),
    schema: CreateMcpTokenRequestSchema,
    toRequest: (v: NewToken): MessageInitShape<typeof CreateMcpTokenRequestSchema> => ({
      name: v.name.trim(),
      allowMail: v.allowMail,
      // The rights as chosen (records:read always); the same fields as the access drawer.
      scopes: ['records:read', ...WRITE_SCOPES.filter((x) => v.scopes.includes(x))],
      mode: v.mode === 'autonomous' ? McpTokenMode.AUTONOMOUS : McpTokenMode.INTERACTIVE,
      masking: { classes: MASK_CLASSES.filter((c) => v.mask.includes(c)) },
    }),
    send: async (req) => {
      answer.current = await create.mutateAsync(req)
      await invalidate()
    },
    onDone: () => {
      const c = answer.current
      answer.current = null
      if (c) onCreated(c)
      else onClose()
    },
    errors: mcpMessages,
  })
  const { control } = f.form
  const mail = useController({ control, name: 'allowMail' }).field
  const mode = useController({ control, name: 'mode' }).field
  const scopes = useController({ control, name: 'scopes' }).field
  const mask = useController({ control, name: 'mask' }).field
  return (
    <FormDrawer
      open={open}
      onClose={onClose}
      kind={t('mcp.kind')}
      title={t('mcp.newTitle')}
      onSubmit={f.save}
      submitLabel={t('mcp.create')}
      submitting={f.submitting}
      error={f.error}
      testId="settings-mcp-form"
    >
      <TextCtl
        control={control}
        name="name"
        label={t('mcp.name')}
        errors={f.errors}
        maxLength={80}
        testId="settings-mcp-name"
      />
      <Switch
        isSelected={mail.value}
        description={t('mcp.allowMailHint')}
        onChange={mail.onChange}
        data-testid="settings-mcp-allow-mail"
      >
        {t('mcp.allowMail')}
      </Switch>
      <AccessFields
        mode={mode.value}
        onMode={mode.onChange}
        scopes={new Set(scopes.value)}
        onScopes={(next) => scopes.onChange([...next])}
      />
      <MaskPicker value={new Set(mask.value)} onChange={(next) => mask.onChange([...next])} />
    </FormDrawer>
  )
}

// The secret, shown once, with ready-to-paste client configuration.
function SecretOnce({
  created,
  url,
  onDone,
}: {
  created: CreateMcpTokenResponse
  url: string
  onDone: () => void
}) {
  const t = useT(mcpMessages)
  return (
    <div className={s.secret} role="status" data-testid="settings-mcp-secret">
      <p className={s.secretTitle}>{t('mcp.secretTitle', { name: created.token?.name ?? '' })}</p>
      <p className={s.meta}>{t('mcp.secretOnce')}</p>
      <CopyBlock text={created.secret} testId="settings-mcp-secret-value" />
      <p className={s.meta}>{t('mcp.claudeCode')}</p>
      <CopyBlock text={claudeCodeCommand(url, created.secret)} testId="settings-mcp-command" />
      <p className={s.meta}>{t('mcp.jsonConfig')}</p>
      <CopyBlock text={mcpJSONConfig(url, created.secret)} testId="settings-mcp-json" />
      <div className={s.buttons}>
        <Button variant="pri" onPress={onDone} data-testid="settings-mcp-done">
          {t('mcp.done')}
        </Button>
      </div>
    </div>
  )
}

function CopyBlock({ text, testId }: { text: string; testId: string }) {
  const t = useT(mcpMessages)
  const [copied, setCopied] = useState(false)
  const canCopy = typeof navigator !== 'undefined' && Boolean(navigator.clipboard)
  return (
    <div className={s.copy}>
      <pre className={s.code} data-testid={testId}>
        {text}
      </pre>
      {canCopy && (
        <Button
          size="sm"
          onPress={() => {
            void navigator.clipboard.writeText(text).then(() => setCopied(true))
          }}
        >
          {copied ? t('mcp.copied') : t('mcp.copy')}
        </Button>
      )}
    </div>
  )
}
