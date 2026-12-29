import { serviceKey } from '../../api/rpcKeys.ts'

// Every lifeholder.fees.v1 query, for the fees.* events (index.ts is in the main bundle: by
// service name, no generated code here).
export const feesKeys = { all: serviceKey('lifeholder.fees.v1.FeeService') }
