// The REST JSON shape of RPC messages for test fixtures (ARCH-V2 R0.6 pilot): a module's tests keep
// their fixtures in the shape the contract tests pin and build the messages from it. The
// conversion lives in api/restShape.ts.
export { fromRest, toRest } from '../api/restShape.ts'
