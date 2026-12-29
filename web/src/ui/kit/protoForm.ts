import {
  create,
  createRegistry,
  type DescMessage,
  type MessageInitShape,
  type MessageShape,
} from '@bufbuild/protobuf'
import type { Path } from '@bufbuild/protobuf/reflect'
import { createValidator, type Validator } from '@bufbuild/protovalidate'
import type { FieldErrors, FieldValues, Resolver } from 'react-hook-form'
import { file_lifeholder_common_v1_rules } from '../../gen/lifeholder/common/v1/rules_pb.ts'

// The forms of the redesign (ARCH-V2 §5.4): react-hook-form holds the values, and the request
// message's own protovalidate rules check them, the same rules the server's validate interceptor
// runs. A form names its values after the request's fields (protobuf-es names: taxTag, items.0.amount),
// so a rule's violation lands on the field that broke it, here and from the server alike
// (api/violations.ts applyViolations). Imported only by form code, which loads lazily: the
// validator brings CEL with it.

let shared: Validator | undefined

// The app's predefined rules (lifeholder.common.v1.iso_date, page_token) must be known to the
// validator, or a message using them fails to compile.
function validator(): Validator {
  shared ??= createValidator({ registry: createRegistry(file_lifeholder_common_v1_rules) })
  return shared
}

// fieldPath is a violation's path in protobuf-es names, list indexes and map keys as segments.
export function fieldPath(path: Path): string {
  const parts: string[] = []
  for (const el of path) {
    if ('kind' in el && el.kind === 'list_sub') parts.push(String(el.index))
    else if ('kind' in el && el.kind === 'map_sub') parts.push(String(el.key))
    else if ('localName' in el) parts.push(el.localName)
  }
  return parts.join('.')
}

export interface ProtoResolverOptions<V> {
  // Form field of a violation's path; undefined drops it (a field the form does not show, like
  // the record id it was opened for). Default: the path itself when the form has a field by that
  // top-level name.
  field?: (path: string, values: V) => string | undefined
}

// protoResolver checks the form by building the request (toMessage) and validating it. Errors
// carry the rule id as their type ("string.max_len", "required"), so the form picks the words;
// the valid values are the form's own (the submit handler builds the request again, or uses
// toMessage itself).
export function protoResolver<V extends FieldValues, D extends DescMessage>(
  schema: D,
  toMessage: (values: V) => MessageInitShape<D>,
  opts: ProtoResolverOptions<V> = {},
): Resolver<V> {
  const pick =
    opts.field ??
    ((path: string, values: V) => ((path.split('.')[0] ?? '') in values ? path : undefined))
  return async (values) => {
    const msg = create(schema, toMessage(values)) as MessageShape<D>
    const res = validator().validate(schema, msg)
    if (res.kind === 'valid') return { values, errors: {} }
    if (res.kind === 'error') throw res.error
    const errors: Record<string, { type: string; message: string }> = {}
    for (const v of res.violations) {
      const name = pick(fieldPath(v.field), values)
      if (name === undefined || errors[name]) continue
      errors[name] = { type: v.ruleId, message: '' }
    }
    if (Object.keys(errors).length === 0) return { values, errors: {} }
    return { values: {}, errors: nest(errors) as FieldErrors<V> }
  }
}

// react-hook-form wants nested errors ({ items: { 0: { amount } } }) for dotted names.
function nest(flat: Record<string, unknown>): Record<string, unknown> {
  const out: Record<string, unknown> = {}
  for (const [name, err] of Object.entries(flat)) {
    const parts = name.split('.')
    let at = out
    for (const p of parts.slice(0, -1)) {
      at[p] ??= {}
      at = at[p] as Record<string, unknown>
    }
    at[parts.at(-1) ?? name] = err
  }
  return out
}
