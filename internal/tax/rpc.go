package tax

import (
	"errors"
	"fmt"
	"reflect"
	"strconv"
	"strings"
	"unicode"

	"github.com/google/uuid"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"

	"github.com/siriusfreak/lifeholder/sdk/apperr"
	commonv1 "github.com/siriusfreak/lifeholder/sdk/gen/go/lifeholder/common/v1"
	"github.com/siriusfreak/lifeholder/sdk/protoconv"
)

// The tax RPCs (ARCH-V2 §7.3, Этап 7): lifeholder.tax.v1 and the seven module packages
// (taxpurchases, taxinsurance, taxextras, taxunterhalt, taxbescheid, taxtrips, taxworkroom), 65
// operations of api/tax.yaml; the sheet's CSV and HTML exports stay plain HTTP downloads (§2.5).
//
// The use cases behind every one of them are the core's: they compute from the core's snapshot and
// rules, queue its evaluation and keep its findings fresh, even where the rows they change belong
// to a module's store. So the handlers live here, beside the views they run (views*.go), and each
// module registers its own service (its proto package) with the handler the core gives it: the
// module depends on the generated service interface only.
//
// The RPCs are the only API of these operations: their REST twin is retired (ADR 0006 §6), and
// api/tax.yaml stays the views' internal schema. A request becomes the REST request object of its
// operation (protoconv.ToREST: field names are the schema's JSON names), the view runs, and its
// view becomes the response (protoconv.FromREST); the contract tests (contract*_test.go) check per
// operation that the RPC carries everything its view computed, against the views served as JSON
// (views_json_test.go). Errors carry the catalogue code of the view's problem.

// currency is the currency of every Money in the tax messages: the views' amounts are euros.
const currency = "EUR"

// request fills the REST request object in (a pointer to an api.<Op>RequestObject) from req: its
// Body and Params from the fields req sets (protoconv.ToREST). Its other fields are the path
// values the handler set from req itself; their snake_case names are the request's path fields.
// A field req sets that lands nowhere is an error: the operation would silently drop it.
func request(req proto.Message, in any) error {
	if err := checkRequest(req.ProtoReflect(), ""); err != nil {
		return err
	}
	rv := reflect.ValueOf(in).Elem()
	var path []string
	var dsts []any
	for i := range rv.NumField() {
		f, v := rv.Type().Field(i), rv.Field(i)
		switch f.Name {
		case "Body":
			if !v.IsNil() {
				dsts = append(dsts, v.Interface())
			}
		case "Params":
			dsts = append(dsts, v.Addr().Interface())
		default:
			path = append(path, snake(f.Name))
		}
	}
	if err := protoconv.ToREST(req, path, dsts...); err != nil {
		// What REST answers a body its decoder refuses with (httpx.RequestError).
		return apperr.New(commonv1.AppError_APP_ERROR_BAD_REQUEST, err.Error()).WithCause(err)
	}
	return nil
}

var moneyName = (&commonv1.Money{}).ProtoReflect().Descriptor().FullName()

// checkRequest refuses what the REST shape would lose or misread: a Money in another currency than
// the euros every tax amount is (the REST body carries the amount alone), and an enum field set
// explicitly to its UNSPECIFIED value (an optional enum's "set to nothing", which REST has no word
// for). Both are invalid_argument with the field's path.
func checkRequest(m protoreflect.Message, prefix string) error {
	if m.Descriptor().FullName() == moneyName {
		if c := m.Get(m.Descriptor().Fields().ByName("currency")).String(); c != "" && c != currency {
			return apperr.Field(strings.TrimSuffix(prefix, ".")+".currency", "money.currency", "amounts are in "+currency)
		}
		return nil
	}
	var err error
	m.Range(func(fd protoreflect.FieldDescriptor, v protoreflect.Value) bool {
		path := prefix + string(fd.Name())
		switch {
		case fd.IsMap():
		case fd.IsList():
			l := v.List()
			for i := range l.Len() {
				switch fd.Kind() {
				case protoreflect.EnumKind:
					if l.Get(i).Enum() == 0 {
						err = apperr.Field(path, "enum.defined_only", "value must not be unspecified")
					}
				case protoreflect.MessageKind:
					err = checkRequest(l.Get(i).Message(), path+"."+strconv.Itoa(i)+".")
				}
				if err != nil {
					return false
				}
			}
		case fd.Kind() == protoreflect.EnumKind:
			if v.Enum() == 0 {
				err = apperr.Field(path, "enum.defined_only", "value must not be unspecified")
			}
		case fd.Kind() == protoreflect.MessageKind:
			err = checkRequest(v.Message(), path+".")
		}
		return err == nil
	})
	return err
}

// snake is a Go field name's snake_case form (UserId → user_id).
func snake(name string) string {
	var b strings.Builder
	for i, r := range name {
		if unicode.IsUpper(r) {
			if i > 0 {
				b.WriteByte('_')
			}
			r = unicode.ToLower(r)
		}
		b.WriteRune(r)
	}
	return b.String()
}

// answer is a view's response: view under field of resp, or the error with its catalogue code.
func answer[V any, M proto.Message](view V, err error, field string, resp M) (M, error) {
	var zero M
	if err != nil {
		return zero, rpcError(err)
	}
	if err := protoconv.FromREST(map[string]V{field: view}, resp, currency); err != nil {
		return zero, err
	}
	return resp, nil
}

// done is the empty response of an operation that answers 204 in REST.
func done[M proto.Message](err error, resp M) (M, error) {
	if err != nil {
		var zero M
		return zero, rpcError(err)
	}
	return resp, nil
}

// parseID reads a request id; protovalidate checked its form.
func parseID(field, s string) (uuid.UUID, error) {
	id, err := uuid.Parse(s)
	if err != nil {
		return uuid.Nil, apperr.Field(field, "string.uuid", "must be a UUID")
	}
	return id, nil
}

// rpcError gives a view's error the catalogue code of the problem REST answers it with.
func rpcError(err error) error {
	if err == nil {
		return nil
	}
	if _, ok := errors.AsType[*apperr.Error](err); ok {
		return err
	}
	if _, ok := errors.AsType[*apperr.FieldError](err); ok {
		return err
	}
	pr, ok := unterhaltProblem(err) // errProblem and the Unterhalt register's own problems
	if !ok || pr.body.Code == nil {
		return err
	}
	spec, ok := apperr.ByReason(*pr.body.Code)
	if !ok {
		return fmt.Errorf("tax: problem %q has no catalogue code: %w", *pr.body.Code, err)
	}
	msg := ""
	if pr.body.Detail != nil {
		msg = *pr.body.Detail
	}
	return apperr.New(spec.Code, msg).WithCause(err)
}
