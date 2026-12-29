// Package apperr is the Go side of the error catalogue lifeholder.common.v1.AppError (be-Q02): the
// stable machine codes (reasons) every API answers with, the Connect code of each, and the
// ErrorDetail an RPC error carries. The catalogue holds every code the REST API returned when it
// was frozen; catalogue_test checks that against the source and against a golden list, so a code
// is only ever added.
//
// The catalogue is the core's. A pack or plugin answers with APP_ERROR_EXTENSION and a Reason of
// its own, "<unit>.<code>" (Extension, ErrorReasonsProvider, ADR 0002 §4), frozen in the unit's
// own error golden (apperrtest.Golden).
//
// It also has FieldError, a field violation found by hand-written checks (the proto converters in
// platform/money, clock, refs), reported with a field path and a rule id like protovalidate's.
//
// Stability: experimental
package apperr
