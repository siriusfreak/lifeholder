import { serviceKey } from '../../api/rpcKeys.ts'

// Every lifeholder.prices.v1 query, for the document and mail events (index.ts is in the main
// bundle: by service name, no generated code here).
export const pricesKeys = { all: serviceKey('lifeholder.prices.v1.PriceService') }
