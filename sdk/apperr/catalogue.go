package apperr

import (
	"fmt"
	"maps"

	"connectrpc.com/connect/v2"
	"google.golang.org/protobuf/proto"

	commonv1 "github.com/siriusfreak/lifeholder/sdk/gen/go/lifeholder/common/v1"
)

// Spec is one catalogue entry: the (app_error) option of an AppError value.
type Spec struct {
	Code      commonv1.AppError
	Reason    string
	RPC       connect.Code
	Retryable bool
}

var (
	specs    []Spec
	byCode   = map[commonv1.AppError]Spec{}
	byReason = map[string]Spec{}
)

func init() {
	values := commonv1.AppError(0).Descriptor().Values()
	for i := range values.Len() {
		v := values.Get(i)
		if v.Number() == 0 {
			continue
		}
		opt, _ := proto.GetExtension(v.Options(), commonv1.E_AppError).(*commonv1.AppErrorSpec)
		if opt.GetReason() == "" || opt.GetCode() == commonv1.Code_CODE_UNSPECIFIED {
			// The catalogue test reports it; a value without its option has no meaning to serve.
			continue
		}
		s := Spec{Code: commonv1.AppError(v.Number()), Reason: opt.GetReason(), RPC: connect.Code(opt.GetCode()),
			Retryable: opt.GetRetryable()}
		specs = append(specs, s)
		byCode[s.Code] = s
		byReason[s.Reason] = s
	}
}

// All lists the catalogue in value order.
func All() []Spec { return append([]Spec(nil), specs...) }

// Lookup returns the entry of code.
func Lookup(code commonv1.AppError) (Spec, bool) {
	s, ok := byCode[code]
	return s, ok
}

// ByReason returns the entry whose reason is reason ("not_found").
func ByReason(reason string) (Spec, bool) {
	s, ok := byReason[reason]
	return s, ok
}

// Detail is the ErrorDetail for code with message params and an agent hint (both optional).
// retryable starts from the catalogue. An unknown code is a programming error and panics.
func Detail(code commonv1.AppError, params map[string]string, hint string) *commonv1.ErrorDetail {
	s, ok := byCode[code]
	if !ok {
		panic(fmt.Sprintf("apperr: %v is not in the catalogue", code))
	}
	return &commonv1.ErrorDetail{Code: code, Reason: s.Reason, Params: maps.Clone(params), Retryable: s.Retryable, Hint: hint}
}
