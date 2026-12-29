import { create } from '@bufbuild/protobuf'
import { timestampFromDate } from '@bufbuild/protobuf/wkt'
import { describe, expect, it } from 'vitest'
import {
  type BankConnection,
  BankConnectionSchema,
} from '../../gen/lifeholder/finance/v1/bank_pb.ts'
import { ConnectionStatus } from '../../gen/lifeholder/finance/v1/finance_pb.ts'
import { visibleBankConnections } from './financeApi.ts'

type Over = {
  id?: string
  bankName?: string
  country?: string
  status?: ConnectionStatus
  accounts?: string[]
  created?: string
}

const conn = ({ created = '2026-11-20T14:00:00Z', ...over }: Over): BankConnection =>
  create(BankConnectionSchema, {
    id: 'x',
    bankName: 'Klarna',
    country: 'DE',
    status: ConnectionStatus.ACTIVE,
    validUntil: timestampFromDate(new Date('2027-05-01T00:00:00Z')),
    accounts: [],
    createdAt: timestampFromDate(new Date(created)),
    ...over,
  })

describe('visibleBankConnections', () => {
  it('keeps one row per bank login after a re-login', () => {
    // Each bank linked twice, the accounts moved to the newer login.
    const got = visibleBankConnections([
      conn({
        id: 'sp-new',
        bankName: 'Beispielsparkasse',
        created: '2026-11-20T14:20:00Z',
        accounts: ['Giro'],
      }),
      conn({ id: 'kl-new', created: '2026-11-20T14:21:00Z', accounts: ['Klarna Card'] }),
      conn({ id: 'kl-old', created: '2026-11-20T14:07:00Z' }),
      conn({ id: 'sp-old', bankName: 'Beispielsparkasse', created: '2026-11-20T14:00:00Z' }),
    ])
    expect(got.map((c) => c.id)).toEqual(['sp-new', 'kl-new'])
  })

  it('hides replaced and revoked, keeps partial overlap and a lone empty login', () => {
    const got = visibleBankConnections([
      conn({ id: 'replaced', status: ConnectionStatus.REPLACED, accounts: ['A'] }),
      conn({ id: 'revoked', status: ConnectionStatus.REVOKED }),
      conn({ id: 'new', created: '2026-11-20T15:00:00Z', accounts: ['Card'] }),
      conn({ id: 'partial', created: '2026-11-20T10:00:00Z', accounts: ['Savings'] }),
      conn({ id: 'lone', bankName: 'Musterbank' }),
      // The same bank in another country is another login.
      conn({ id: 'at', country: 'AT', created: '2026-11-19T10:00:00Z' }),
    ])
    expect(got.map((c) => c.id)).toEqual(['new', 'partial', 'lone', 'at'])
  })

  it('hides an expired or failed login without accounts once a newer one took over (a renewal)', () => {
    const got = visibleBankConnections([
      conn({ id: 'new', created: '2026-11-20T15:00:00Z', accounts: ['Card'] }),
      conn({ id: 'expired', status: ConnectionStatus.EXPIRED }),
      conn({ id: 'error', status: ConnectionStatus.ERROR, created: '2026-11-20T13:00:00Z' }),
    ])
    expect(got.map((c) => c.id)).toEqual(['new'])
  })

  it('keeps a lone expired login without accounts and an expired one that still owns accounts', () => {
    const got = visibleBankConnections([
      conn({ id: 'new', created: '2026-11-20T15:00:00Z', accounts: ['Card'] }),
      conn({ id: 'expired-owns', status: ConnectionStatus.EXPIRED, accounts: ['Savings'] }),
      conn({ id: 'lone', bankName: 'Musterbank', status: ConnectionStatus.EXPIRED }),
    ])
    expect(got.map((c) => c.id)).toEqual(['new', 'expired-owns', 'lone'])
  })
})
