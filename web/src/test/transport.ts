import { create, type DescMessage, type MessageInitShape } from '@bufbuild/protobuf'
import {
  type FieldPath,
  type FieldPathElement,
  FieldPathElementSchema,
  FieldPathSchema,
  ViolationSchema,
  ViolationsSchema,
} from '@bufbuild/protovalidate/gen/buf/validate/validate_pb.js'
import {
  Code,
  ConnectError,
  type ConnectRouter,
  createRouterTransport,
  type Interceptor,
  type Transport,
} from '@connectrpc/connect'
import { csrfInterceptor } from '../api/transport.ts'
import {
  type AppError,
  type ErrorDetail,
  ErrorDetailSchema,
} from '../gen/lifeholder/common/v1/errors_pb.ts'
import { restBacked } from './restBacked.ts'
import { rpcDefaults } from './rpcDefaults.ts'

// The in-memory RPC server of the web tests (ARCH-V2 §5.1), in place of MSW mocks of REST: a test
// implements only the methods it needs, the rest answer Unimplemented.
//
//   const transport = createTestTransport((router) =>
//     router.service(TaskService, { listTasks: async (req) => ({ tasks: [...] }) }))
//   renderApp({ transport })
//
// Requests pass the app's own client interceptors (the CSRF header), so a handler can check
// ctx.requestHeader. Messages go through the JSON codec like in the browser: a field the fake
// fills but the schema lacks fails here, not in production.
//
// Services in rpcDefaults answer their defaults for the methods a test leaves out; the services
// Money moved in stage 3 go to the MSW handlers of their REST twins (restBacked.ts).
export function createTestTransport(
  routes: (router: ConnectRouter) => void = () => undefined,
  interceptors: Interceptor[] = [],
): Transport {
  const defaults = [...rpcDefaults]
  for (const r of restBacked) {
    const i = defaults.findIndex((d) => d.service.typeName === r.service.typeName)
    if (i < 0) defaults.push(r)
    else defaults[i] = { service: r.service, impl: { ...r.impl, ...defaults[i]?.impl } }
  }
  return createRouterTransport(
    (router) => {
      const done = new Set<string>()
      const withDefaults: ConnectRouter = {
        handlers: router.handlers,
        service(service, impl, options) {
          done.add(service.typeName)
          const d = defaults.find((x) => x.service.typeName === service.typeName)?.impl ?? {}
          router.service(service, { ...d, ...impl } as typeof impl, options)
          return this
        },
        rpc(method, impl, options) {
          router.rpc(method, impl, options)
          return this
        },
      }
      routes(withDefaults)
      for (const d of defaults) {
        if (!done.has(d.service.typeName)) router.service(d.service, d.impl as never)
      }
    },
    { transport: { useBinaryFormat: false, interceptors: [csrfInterceptor, ...interceptors] } },
  )
}

export interface TestErrorOptions {
  code?: Code
  params?: Record<string, string>
  retryable?: boolean
  // Field violations as the validate interceptor sends them: proto path ("items.0.amount") -> rule.
  violations?: Record<string, string>
}

// rpcError builds the error the server's rpcerr interceptor answers with: a Connect code and an
// ErrorDetail with the catalogue reason (and violations for field errors), so a fake handler can
// throw exactly what production sends.
export function rpcError(
  appError: AppError,
  reason: string,
  options: TestErrorOptions = {},
): ConnectError {
  const detail: ErrorDetail = create(ErrorDetailSchema, {
    code: appError,
    reason,
    params: options.params ?? {},
    retryable: options.retryable ?? false,
  })
  const details: { desc: DescMessage; value: MessageInitShape<DescMessage> }[] = [
    { desc: ErrorDetailSchema, value: detail },
  ]
  if (options.violations) {
    details.push({
      desc: ViolationsSchema,
      value: create(ViolationsSchema, {
        violations: Object.entries(options.violations).map(([path, ruleId]) =>
          create(ViolationSchema, {
            field: fieldPath(path),
            ruleId,
            message: `${path}: ${ruleId}`,
          }),
        ),
      }),
    })
  }
  return new ConnectError(reason, options.code ?? Code.InvalidArgument, undefined, details)
}

function fieldPath(path: string): FieldPath {
  const elements: FieldPathElement[] = []
  for (const part of path.split('.')) {
    const last = elements[elements.length - 1]
    if (/^\d+$/.test(part) && last) {
      last.subscript = { case: 'index', value: BigInt(part) }
      continue
    }
    elements.push(create(FieldPathElementSchema, { fieldName: part }))
  }
  return create(FieldPathSchema, { elements })
}
