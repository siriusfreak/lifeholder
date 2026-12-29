// Package protoconv holds the generic conversions between the protobuf API
// (gen/go/lifeholder/...) and the Go code: enum short names, and the REST bridge (rest.go) a module
// uses to serve its messages from its REST views while both APIs run. Type-specific converters sit
// next to their Go types (platform/money, clock, refs, scope, page, apperr). Its tests also check
// the validation rules of lifeholder.common.v1 under protovalidate.
//
// Stability: experimental
package protoconv
