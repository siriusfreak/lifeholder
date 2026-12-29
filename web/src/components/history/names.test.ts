import { describe, expect, it } from 'vitest'
import { parseRunLabel } from './names.ts'

describe('parseRunLabel', () => {
  it('reads REST routes, RPC procedures, MCP labels and job kinds', () => {
    expect(parseRunLabel('PATCH /api/finance/transactions/{id}')).toEqual({
      mcp: false,
      area: 'finance',
      kind: 'label.edit',
    })
    expect(parseRunLabel('DELETE /api/documents/{id}')).toMatchObject({ kind: 'label.delete' })
    // A web call over RPC is the person's edit in its area, never a background job.
    expect(parseRunLabel('/lifeholder.finance.v1.FinanceService/UpdateTransaction')).toEqual({
      mcp: false,
      area: 'finance',
      kind: 'label.edit',
    })
    expect(parseRunLabel('/lifeholder.tax.v1.TaxService/DeleteItem')).toMatchObject({
      area: 'tax',
      kind: 'label.delete',
    })
    expect(parseRunLabel('/lifeholder.finance.v1.ImportService/CommitImport')).toMatchObject({
      kind: 'label.create',
    })
    // MCP: a direct call, a call through the agent server, an applied plan and an undo.
    expect(parseRunLabel('mcp')).toEqual({ mcp: true, area: null, kind: 'label.request' })
    expect(
      parseRunLabel('mcp /lifeholder.subscriptions.v1.SubscriptionsAgentService/PlanChange'),
    ).toEqual({ mcp: true, area: 'subscriptions', kind: 'label.request' })
    expect(parseRunLabel('mcp:finance')).toEqual({
      mcp: true,
      area: 'finance',
      kind: 'label.apply',
    })
    expect(parseRunLabel('mcp:revert:tax')).toEqual({
      mcp: true,
      area: 'tax',
      kind: 'label.revert',
    })
    expect(parseRunLabel('finance.categorize')).toEqual({
      mcp: false,
      area: 'finance',
      kind: 'label.job',
    })
  })
})
