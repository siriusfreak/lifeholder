import { serviceKey } from '../../api/rpcKeys.ts'

// Every lifeholder.networth.v1 query, for the networth.*, finance.* and invest.* events. By service
// name: the manifest is in the main bundle, the generated code belongs to the page.
export const networthKeys = { all: serviceKey('lifeholder.networth.v1.NetWorthService') }
