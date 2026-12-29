import { create, createFileRegistry, type Message } from '@bufbuild/protobuf'
import type { GenMessage, GenService } from '@bufbuild/protobuf/codegenv2'
import {
  FieldDescriptorProto_Label,
  FieldDescriptorProto_Type,
  FileDescriptorProtoSchema,
  MethodOptions_IdempotencyLevel,
} from '@bufbuild/protobuf/wkt'

// A service only the transport tests know, built from a descriptor at runtime so they need no
// generated module service: lh.test.v1.EchoService with a read method (NO_SIDE_EFFECTS, sent as
// GET) and a write method (POST). Field names are snake_case like the real API's.
//
//   message EchoRequest  { string item_id = 1; int32 page_size = 2; }
//   message EchoResponse { string display_name = 1; int32 count = 2; }
//   service EchoService {
//     rpc GetEcho(EchoRequest) returns (EchoResponse) { option idempotency_level = NO_SIDE_EFFECTS; }
//     rpc SetEcho(EchoRequest) returns (EchoResponse);
//   }
const field = (
  name: string,
  number: number,
  type: FieldDescriptorProto_Type,
  jsonName: string,
) => ({
  name,
  number,
  type,
  jsonName,
  label: FieldDescriptorProto_Label.OPTIONAL,
})

const registry = createFileRegistry(
  create(FileDescriptorProtoSchema, {
    name: 'lh/test/v1/echo.proto',
    package: 'lh.test.v1',
    syntax: 'proto3',
    messageType: [
      {
        name: 'EchoRequest',
        field: [
          field('item_id', 1, FieldDescriptorProto_Type.STRING, 'itemId'),
          field('page_size', 2, FieldDescriptorProto_Type.INT32, 'pageSize'),
        ],
      },
      {
        name: 'EchoResponse',
        field: [
          field('display_name', 1, FieldDescriptorProto_Type.STRING, 'displayName'),
          field('count', 2, FieldDescriptorProto_Type.INT32, 'count'),
        ],
      },
    ],
    service: [
      {
        name: 'EchoService',
        method: [
          {
            name: 'GetEcho',
            inputType: '.lh.test.v1.EchoRequest',
            outputType: '.lh.test.v1.EchoResponse',
            options: { idempotencyLevel: MethodOptions_IdempotencyLevel.NO_SIDE_EFFECTS },
          },
          {
            name: 'SetEcho',
            inputType: '.lh.test.v1.EchoRequest',
            outputType: '.lh.test.v1.EchoResponse',
          },
        ],
      },
    ],
  }),
  () => undefined,
)

export type EchoRequest = Message<'lh.test.v1.EchoRequest'> & { itemId: string; pageSize: number }
export type EchoResponse = Message<'lh.test.v1.EchoResponse'> & {
  displayName: string
  count: number
}
type Unary = {
  methodKind: 'unary'
  input: GenMessage<EchoRequest>
  output: GenMessage<EchoResponse>
}

const service = registry.getService('lh.test.v1.EchoService')
if (!service) throw new Error('echo service descriptor did not build')

// Typed the way protoc-gen-es types a generated service, so tests use EchoService.method.getEcho
// exactly as modules use theirs.
export const EchoService = service as GenService<{ getEcho: Unary; setEcho: Unary }>
export const EchoResponseSchema = EchoService.method.getEcho.output
