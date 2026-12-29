import type { MessageInitShape } from '@bufbuild/protobuf'
import { timestampFromDate } from '@bufbuild/protobuf/wkt'
import { screen, waitFor, within } from '@testing-library/react'
import { describe, expect, it } from 'vitest'
import { AppError } from '../../gen/lifeholder/common/v1/errors_pb.ts'
import {
  McpTokenKind,
  McpTokenMode,
  type McpTokenSchema,
  TokenService,
} from '../../gen/lifeholder/mcp/v1/mcp_pb.ts'
import { confirmIn } from '../../test/confirm.ts'
import { setupMswServer } from '../../test/msw.ts'
import { createTestTransport, rpcError } from '../../test/transport.ts'
import { renderSection } from './cards/harness.tsx'
import { claudeCodeCommand, claudeCodeOAuthCommand, McpCard, mcpJSONConfig } from './McpCard.tsx'

setupMswServer()

type Tok = MessageInitShape<typeof McpTokenSchema>

const at = (iso: string) => timestampFromDate(new Date(iso))

// An in-memory TokenService over a list of the caller's tokens (the server scopes them to the
// caller; the client shows what it gets).
function tokensServer(
  initial: Tok[],
  opts: { oauthClientId?: string; createFails?: boolean } = {},
) {
  const items = [...initial]
  const created: unknown[] = []
  const revoked: string[] = []
  const patched: { id: string; body: Record<string, boolean> }[] = []
  const transport = createTestTransport((r) =>
    r.service(TokenService, {
      listMcpTokens: () => ({
        items,
        path: '/mcp',
        tools: ['list_tasks', 'query_transactions'],
        mailTools: ['search_mail_extractions'],
        writeTools: ['apply_changes'],
        ...(opts.oauthClientId ? { oauthClientId: opts.oauthClientId } : {}),
      }),
      createMcpToken: (req) => {
        created.push({
          name: req.name,
          allowMail: req.allowMail,
          scopes: req.scopes,
          mode: req.mode,
        })
        if (opts.createFails) throw rpcError(AppError.MCP_TOO_MANY_TOKENS, 'mcp_too_many_tokens')
        const tok: Tok = {
          id: '00000000-0000-4000-8000-000000000009',
          kind: McpTokenKind.PERSONAL,
          name: req.name,
          hint: 'WXYZ',
          allowMail: req.allowMail ?? false,
          allowWrite: req.allowWrite ?? false,
          createdAt: at('2026-12-01T09:00:00Z'),
        }
        items.unshift(tok)
        return { token: tok, secret: 'lhmcp_s3cretWXYZ' }
      },
      updateMcpToken: (req) => {
        const body: Record<string, boolean> = {}
        if (req.allowWrite !== undefined) body.allowWrite = req.allowWrite
        if (req.allowMail !== undefined) body.allowMail = req.allowMail
        if (req.enabled !== undefined) body.enabled = req.enabled
        patched.push({ id: req.id, body })
        const tok = items.find((x) => x.id === req.id)
        if (!tok) throw rpcError(AppError.NOT_FOUND, 'not_found')
        if (req.allowWrite !== undefined) tok.allowWrite = req.allowWrite
        if (req.allowMail !== undefined) tok.allowMail = req.allowMail
        if (req.enabled) delete tok.revokedAt
        return { mcpToken: tok }
      },
      revokeMcpToken: (req) => {
        revoked.push(req.id)
        const tok = items.find((x) => x.id === req.id)
        if (tok) tok.revokedAt = at('2026-12-01T10:00:00Z')
        return {}
      },
    }),
  )
  const view = renderSection(<McpCard />, { transport })
  return { ...view, created, revoked, patched }
}

function rowOf(card: HTMLElement, id: string): HTMLElement {
  const row = within(card)
    .getAllByTestId('settings-mcp-token')
    .find((r) => r.dataset.id === id)
  if (!row) throw new Error(`row ${id} missing`)
  return row
}

describe('McpCard', () => {
  it('builds the Claude Code command and the JSON config', () => {
    expect(claudeCodeCommand('https://lh.test/mcp', 'lhmcp_x')).toBe(
      'claude mcp add --transport http lifeholder https://lh.test/mcp --header "Authorization: Bearer lhmcp_x"',
    )
    expect(JSON.parse(mcpJSONConfig('https://lh.test/mcp', 'lhmcp_x'))).toEqual({
      mcpServers: {
        lifeholder: {
          type: 'http',
          url: 'https://lh.test/mcp',
          headers: { Authorization: 'Bearer lhmcp_x' },
        },
      },
    })
  })

  it('creates a token, shows the secret once with a config snippet, and revokes', async () => {
    const OLD = '00000000-0000-4000-8000-000000000001'
    const api = tokensServer([
      {
        id: OLD,
        kind: McpTokenKind.PERSONAL,
        name: 'Old laptop',
        hint: 'abcd',
        allowMail: true,
        createdAt: at('2026-11-01T09:00:00Z'),
        lastUsedAt: at('2026-11-20T09:00:00Z'),
      },
    ])
    const { user } = api
    const card = await screen.findByTestId('settings-mcp')
    expect(within(card).getByRole('heading', { level: 2 })).toHaveTextContent('MCP')
    const row = await within(card).findByTestId('settings-mcp-token')
    expect(row).toHaveTextContent('Old laptop')
    expect(row).toHaveTextContent('…abcd')
    expect(row).toHaveTextContent('почта')
    expect(row).toHaveTextContent('использован')
    expect(within(card).getByTestId('settings-mcp-tools')).toHaveTextContent('list_tasks')
    expect(within(card).getByTestId('settings-mcp-tools')).toHaveTextContent('apply_changes')

    await user.click(within(card).getByTestId('settings-mcp-new'))
    const form = await screen.findByTestId('settings-mcp-form')
    // The name is required before anything is sent.
    await user.click(screen.getByTestId('settings-mcp-form-save'))
    expect(await within(form).findByText('Заполните поле')).toBeInTheDocument()
    expect(api.created).toEqual([])
    await user.type(within(form).getByRole('textbox', { name: 'Название' }), 'Claude Code')
    await user.click(screen.getByTestId('settings-mcp-form-save'))

    const secret = await within(card).findByTestId('settings-mcp-secret')
    expect(api.created).toEqual([
      {
        name: 'Claude Code',
        allowMail: false,
        scopes: ['records:read'],
        mode: McpTokenMode.INTERACTIVE,
      },
    ])
    expect(within(secret).getByTestId('settings-mcp-secret-value')).toHaveTextContent(
      'lhmcp_s3cretWXYZ',
    )
    expect(within(secret).getByTestId('settings-mcp-command')).toHaveTextContent(
      `claude mcp add --transport http lifeholder ${window.location.origin}/mcp --header "Authorization: Bearer lhmcp_s3cretWXYZ"`,
    )
    expect(within(secret).getByTestId('settings-mcp-json')).toHaveTextContent('"mcpServers"')
    // A new token waits until the secret was acknowledged; then the secret is gone.
    expect(within(card).queryByTestId('settings-mcp-new')).toBeNull()
    await user.click(within(secret).getByTestId('settings-mcp-done'))
    expect(within(card).queryByTestId('settings-mcp-secret')).toBeNull()
    expect(screen.queryByText('lhmcp_s3cretWXYZ')).toBeNull()
    await waitFor(() => expect(within(card).getAllByTestId('settings-mcp-token')).toHaveLength(2))

    await user.click(within(rowOf(card, OLD)).getByTestId('settings-mcp-revoke'))
    await confirmIn(user, 'Отозвать «Old laptop»?', 'Да, отозвать')
    expect(api.revoked).toEqual([OLD])
    await waitFor(() =>
      expect(within(rowOf(card, OLD)).getByTestId('settings-mcp-revoked')).toHaveTextContent(
        'отозван',
      ),
    )
    expect(within(rowOf(card, OLD)).queryByTestId('settings-mcp-revoke')).toBeNull()
  })

  it('sends allow_mail when asked and translates the token cap', async () => {
    const api = tokensServer([], { createFails: true })
    const { user } = api
    const card = await screen.findByTestId('settings-mcp')
    expect(await within(card).findByTestId('settings-mcp-empty')).toHaveTextContent(
      'Токенов пока нет.',
    )
    await user.click(within(card).getByTestId('settings-mcp-new'))
    const form = await screen.findByTestId('settings-mcp-form')
    await user.type(within(form).getByRole('textbox', { name: 'Название' }), 'Desktop')
    await user.click(within(form).getByRole('switch', { name: /Разрешить поиск по моей почте/ }))
    await user.click(screen.getByTestId('settings-mcp-form-save'))
    expect(await within(form).findByRole('alert')).toHaveTextContent(
      'слишком много активных токенов',
    )
    expect(api.created).toEqual([
      {
        name: 'Desktop',
        allowMail: true,
        scopes: ['records:read'],
        mode: McpTokenMode.INTERACTIVE,
      },
    ])
  })

  it('marks a token that applies without jobs:run as able to change data', async () => {
    tokensServer([
      {
        id: '00000000-0000-4000-8000-000000000003',
        kind: McpTokenKind.PERSONAL,
        name: 'Apply only',
        hint: 'ijkl',
        allowWrite: true,
        scopes: ['records:read', 'records:plan', 'records:apply'],
        createdAt: at('2026-11-01T09:00:00Z'),
      },
    ])
    const row = await within(await screen.findByTestId('settings-mcp')).findByTestId(
      'settings-mcp-token',
    )
    expect(within(row).getByTestId('settings-mcp-rw')).toHaveTextContent('может менять данные')
    expect(within(row).getByRole('switch', { name: /Разрешить изменения/ })).not.toBeChecked()
    expect(within(row).getByTestId('settings-mcp-partial')).toHaveTextContent(
      'Токен уже может менять данные',
    )
  })

  it('creates a read-write token and toggles write access with a badge', async () => {
    const ID = '00000000-0000-4000-8000-000000000002'
    const api = tokensServer([
      {
        id: ID,
        kind: McpTokenKind.PERSONAL,
        name: 'Desktop',
        hint: 'efgh',
        createdAt: at('2026-11-01T09:00:00Z'),
      },
    ])
    const { user } = api
    const card = await screen.findByTestId('settings-mcp')
    const row = await within(card).findByTestId('settings-mcp-token')
    expect(within(row).queryByTestId('settings-mcp-rw')).toBeNull()
    expect(row).toHaveTextContent('ещё не использовался')
    // A personal token's mail access is chosen at creation.
    expect(within(row).queryByRole('switch', { name: /почте/ })).toBeNull()
    await user.click(within(row).getByRole('switch', { name: /Разрешить изменения/ }))
    await waitFor(() => expect(api.patched).toEqual([{ id: ID, body: { allowWrite: true } }]))
    expect(await within(row).findByTestId('settings-mcp-rw')).toHaveTextContent('чтение и запись')

    await user.click(within(card).getByTestId('settings-mcp-new'))
    const form = await screen.findByTestId('settings-mcp-form')
    await user.type(within(form).getByRole('textbox', { name: 'Название' }), 'Code')
    // The new token's mode, rights and masking are set right in the form.
    expect(within(form).getByTestId('settings-mcp-rights')).toBeInTheDocument()
    expect(within(form).getByTestId('settings-mcp-mask')).toBeInTheDocument()
    await user.click(within(form).getByRole('radio', { name: 'Автономный' }))
    await user.click(within(form).getByTestId('settings-mcp-scope-records-apply'))
    await user.click(screen.getByTestId('settings-mcp-form-save'))
    await within(card).findByTestId('settings-mcp-secret')
    expect(api.created).toEqual([
      {
        name: 'Code',
        allowMail: false,
        scopes: ['records:read', 'records:plan', 'records:apply'],
        mode: McpTokenMode.AUTONOMOUS,
      },
    ])
  })

  it('shows the OAuth sign-in and an OAuth client row the owner allows, blocks and enables', async () => {
    expect(claudeCodeOAuthCommand('https://lh.test/mcp', 'lifeholder-mcp')).toBe(
      'claude mcp add --transport http --callback-port 33418 --client-id lifeholder-mcp lifeholder https://lh.test/mcp',
    )
    const id = '00000000-0000-4000-8000-000000000003'
    const api = tokensServer(
      [
        {
          id,
          kind: McpTokenKind.OAUTH,
          clientId: 'lifeholder-mcp',
          name: 'lifeholder-mcp',
          hint: '',
          createdAt: at('2026-11-01T09:00:00Z'),
          lastUsedAt: at('2026-11-21T09:00:00Z'),
        },
      ],
      { oauthClientId: 'lifeholder-mcp' },
    )
    const { user } = api
    const card = await screen.findByTestId('settings-mcp')
    const setup = await within(card).findByTestId('settings-mcp-oauth')
    expect(within(setup).getByTestId('settings-mcp-oauth-command')).toHaveTextContent(
      `claude mcp add --transport http --callback-port 33418 --client-id lifeholder-mcp lifeholder ${window.location.origin}/mcp`,
    )
    const row = await within(card).findByTestId('settings-mcp-token')
    expect(row).toHaveTextContent('Claude Code (OAuth)')
    expect(row).toHaveTextContent('lifeholder-mcp')
    expect(row).toHaveTextContent('использован')
    expect(row).not.toHaveTextContent('…')
    await user.click(within(row).getByRole('switch', { name: /Разрешить изменения/ }))
    await waitFor(() => expect(api.patched).toHaveLength(1))
    await waitFor(() => expect(within(row).getByRole('switch', { name: /почте/ })).toBeEnabled())
    await user.click(within(row).getByRole('switch', { name: /почте/ }))
    await waitFor(() =>
      expect(api.patched).toEqual([
        { id, body: { allowWrite: true } },
        { id, body: { allowMail: true } },
      ]),
    )
    await user.click(within(row).getByTestId('settings-mcp-revoke'))
    await confirmIn(user, /Заблокировать этот клиент/, 'Да, заблокировать')
    expect(api.revoked).toEqual([id])
    const enable = await within(row).findByTestId('settings-mcp-enable')
    expect(within(row).getByTestId('settings-mcp-blocked')).toHaveTextContent('заблокирован')
    await user.click(enable)
    await waitFor(() => expect(api.patched.at(-1)).toEqual({ id, body: { enabled: true } }))
    await waitFor(() => expect(within(row).queryByTestId('settings-mcp-blocked')).toBeNull())
  })

  it('hides the OAuth sign-in while OAuth is off', async () => {
    tokensServer([])
    const card = await screen.findByTestId('settings-mcp')
    await within(card).findByTestId('settings-mcp-empty')
    expect(within(card).queryByTestId('settings-mcp-oauth')).toBeNull()
  })
})
