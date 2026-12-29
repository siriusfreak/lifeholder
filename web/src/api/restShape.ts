import {
  type DescEnum,
  type DescField,
  type DescMessage,
  fromJson,
  type JsonValue,
  type MessageShape,
  toJson,
} from '@bufbuild/protobuf'

// The REST API's JSON shape of an RPC message and back (ARCH-V2 §7.2: both APIs side by side while
// the web app moves over). The contract tests (sdk/rpc/rpctest) pin the two to the
// same answers: field names are the proto names, an enum value is its short name in lower case
// (TASK_STATUS_OPEN ↔ "open"), Money is an amount string (tasks) or an {amount, currency} object
// (finance). Tests write their fixtures in this shape; a screen whose parts still speak the REST
// types (Money's drawer sections until their own pages move) reads the RPC answers through it.

export interface RestShapeOptions {
  // How the REST API writes Money: "string" an amount in euros (tasks), "object" {amount,
  // currency} like the RPC (finance).
  money?: 'string' | 'object'
  // Write fields at their default value too (false, 0, "", [], UNSPECIFIED), as REST bodies do for
  // required fields; proto3 optional fields that are unset stay out.
  emitDefaults?: boolean
}

// fromRest builds a message from REST JSON: a short enum value ("open") becomes its proto name,
// an amount string becomes Money in euros. Unknown fields fail, as in fromJson.
export function fromRest<Desc extends DescMessage>(
  schema: Desc,
  rest: unknown,
): MessageShape<Desc> {
  return fromJson(schema, message(schema, rest) as JsonValue)
}

function message(desc: DescMessage, v: unknown): unknown {
  if (desc.typeName === 'lifeholder.common.v1.Money') {
    return typeof v === 'string' ? { amount: v, currency: 'EUR' } : v
  }
  if (v === null || typeof v !== 'object' || Array.isArray(v)) return v
  const out: Record<string, unknown> = {}
  for (const [key, val] of Object.entries(v)) {
    const f = desc.fields.find((x) => x.name === key)
    out[key] = f ? field(f, val) : val
  }
  return out
}

function field(f: DescField, v: unknown): unknown {
  switch (f.fieldKind) {
    case 'enum':
      return enumValue(f.enum, v)
    case 'message':
      return message(f.message, v)
    case 'list':
      if (!Array.isArray(v)) return v
      if (f.listKind === 'enum') return v.map((x) => enumValue(f.enum, x))
      if (f.listKind === 'message') return v.map((x) => message(f.message, x))
      return v
  }
  return v
}

function enumValue(e: DescEnum, v: unknown): unknown {
  if (typeof v !== 'string') return v
  return e.values.find((x) => x.localName.toLowerCase() === v)?.name ?? v
}

// toRest is a message in the REST API's JSON: proto field names, short enum values, Money as the
// REST API writes it; default values are left out unless emitDefaults.
export function toRest<Desc extends DescMessage>(
  schema: Desc,
  msg: MessageShape<Desc>,
  opts: RestShapeOptions = {},
): unknown {
  const json = toJson(schema, msg, {
    useProtoFieldName: true,
    alwaysEmitImplicit: opts.emitDefaults ?? false,
  })
  return restMessage(schema, json, opts.money ?? 'string')
}

function restMessage(desc: DescMessage, v: unknown, money: 'string' | 'object'): unknown {
  if (desc.typeName === 'lifeholder.common.v1.Money') {
    return money === 'string' && v !== null && typeof v === 'object' && 'amount' in v ? v.amount : v
  }
  if (v === null || typeof v !== 'object' || Array.isArray(v)) return v
  const out: Record<string, unknown> = {}
  for (const [key, val] of Object.entries(v)) {
    const f = desc.fields.find((x) => x.name === key)
    out[key] = f ? restField(f, val, money) : val
  }
  return out
}

function restField(f: DescField, v: unknown, money: 'string' | 'object'): unknown {
  switch (f.fieldKind) {
    case 'enum':
      return shortName(f.enum, v)
    case 'message':
      return restMessage(f.message, v, money)
    case 'list':
      if (!Array.isArray(v)) return v
      if (f.listKind === 'enum') return v.map((x) => shortName(f.enum, x))
      if (f.listKind === 'message') return v.map((x) => restMessage(f.message, x, money))
      return v
  }
  return v
}

function shortName(e: DescEnum, v: unknown): unknown {
  const value = e.values.find((x) => x.name === v)
  return value ? value.localName.toLowerCase() : v
}

// enumName is an enum value's short name ("handwerker_35a" for TAX_TAG_HANDWERKER_35A), the name
// the REST API and the messages keys use; "" for the zero value.
export function enumName(e: DescEnum, value: number | undefined): string {
  if (value === undefined || value === 0) return ''
  return e.values.find((x) => x.number === value)?.localName.toLowerCase() ?? ''
}

// enumOf is the value of a short name, undefined for an unknown one.
export function enumOf(e: DescEnum, name: string | undefined): number | undefined {
  if (!name) return undefined
  return e.values.find((x) => x.localName.toLowerCase() === name)?.number
}
