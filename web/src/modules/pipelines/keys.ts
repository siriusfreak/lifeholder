import { serviceKey } from '../../api/rpcKeys.ts'

// Every query of lifeholder.pipelines.v1.PipelineService, without importing its generated code:
// the manifests (pipeline.* events) and Home's queue are in the main bundle.
export const pipelinesKeys = { all: serviceKey('lifeholder.pipelines.v1.PipelineService') }
