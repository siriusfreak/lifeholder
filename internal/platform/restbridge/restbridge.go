// Package restbridge serves a module's lifeholder.<m>.v1 RPCs from the handlers of its REST API
// (ARCH-V2 §7.2: while both APIs run, they answer from one implementation). It is for the modules
// whose REST handlers (the oapi-codegen strict server of api/<m>.yaml) hold all of an operation's
// logic, the Этап 8 modules: an RPC fills the operation's request object from its request message
// (Request), runs the strict handler, and turns the response object the handler returns into the
// response message (Answer). The response object writes itself exactly as REST sends it, so the
// RPC's data is the REST answer by construction; a problem answer becomes the catalogue error with
// the same code.
//
// It relies on the conventions of those messages, as protoconv does: field names are the REST JSON
// names, an enum value is the REST string as its short name.
package restbridge

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strconv"
	"strings"

	"github.com/google/uuid"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"

	"github.com/siriusfreak/lifeholder/sdk/apperr"
	commonv1 "github.com/siriusfreak/lifeholder/sdk/gen/go/lifeholder/common/v1"
	"github.com/siriusfreak/lifeholder/sdk/protoconv"
)

// Currency is the currency of a Money the REST API writes as a bare amount; the Этап 8 APIs write
// Money as an object, which keeps its own.
const Currency = "EUR"

// Request fills in (a pointer to an api.<Op>RequestObject) from req: its Body and Params from the
// fields req sets (protoconv.ToREST). path names req's fields that are the operation's path values,
// which the caller set on in itself. A field req sets that lands nowhere is an error, as is an enum
// set explicitly to its UNSPECIFIED value (REST has no word for it): the operation would silently
// drop or misread it. Both answer bad_request, what REST answers a body its decoder refuses with.
func Request(req proto.Message, path []string, in any) error {
	if err := checkEnums(req.ProtoReflect(), ""); err != nil {
		return err
	}
	rv := reflect.ValueOf(in).Elem()
	var dsts []any
	if f := rv.FieldByName("Body"); f.IsValid() && !f.IsNil() {
		dsts = append(dsts, f.Interface())
	}
	if f := rv.FieldByName("Params"); f.IsValid() {
		dsts = append(dsts, f.Addr().Interface())
	}
	if err := protoconv.ToREST(req, path, dsts...); err != nil {
		return apperr.New(commonv1.AppError_APP_ERROR_BAD_REQUEST, err.Error()).WithCause(err)
	}
	return nil
}

// checkEnums refuses an enum field set to its UNSPECIFIED value, at any depth.
func checkEnums(m protoreflect.Message, prefix string) error {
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
					if fd.Message().ParentFile().Package() != "google.protobuf" {
						err = checkEnums(l.Get(i).Message(), path+"."+strconv.Itoa(i)+".")
					}
				}
				if err != nil {
					return false
				}
			}
		case fd.Kind() == protoreflect.EnumKind:
			if v.Enum() == 0 {
				err = apperr.Field(path, "enum.defined_only", "value must not be unspecified")
			}
		case fd.Kind() == protoreflect.MessageKind && fd.Message().ParentFile().Package() != "google.protobuf":
			err = checkEnums(v.Message(), path+".")
		}
		return err == nil
	})
	return err
}

// Answer turns out, the response object a strict handler returned with err, into resp: a 2xx JSON
// answer fills resp (under its field wrap, or as resp itself when wrap is ""), an empty 2xx answer
// leaves resp empty, and a problem answer is the catalogue error of its code. err (the handler's
// unexpected failure, a 500 in REST) is returned as it is: the rpc error interceptor logs it and
// answers internal.
func Answer[M proto.Message](out any, err error, wrap string, resp M) (M, error) {
	var zero M
	if err != nil {
		return zero, err
	}
	status, body, err := record(out)
	if err != nil {
		return zero, err
	}
	if status/100 != 2 {
		return zero, problemError(status, body)
	}
	if len(bytes.TrimSpace(body)) == 0 {
		return resp, nil
	}
	view := any(json.RawMessage(body))
	if wrap != "" {
		view = map[string]json.RawMessage{wrap: body}
	}
	if err := protoconv.FromREST(view, resp, Currency); err != nil {
		return zero, err
	}
	return resp, nil
}

// record writes out as the REST API does: its generated Visit<Op>Response method.
func record(out any) (int, []byte, error) {
	v := reflect.ValueOf(out)
	if !v.IsValid() {
		return 0, nil, errors.New("restbridge: the handler returned no response")
	}
	for i := range v.NumMethod() {
		name := v.Type().Method(i).Name
		if !strings.HasPrefix(name, "Visit") || !strings.HasSuffix(name, "Response") {
			continue
		}
		visit, ok := v.Method(i).Interface().(func(http.ResponseWriter) error)
		if !ok {
			continue
		}
		rec := httptest.NewRecorder()
		if err := visit(rec); err != nil {
			return 0, nil, fmt.Errorf("restbridge: %T: %w", out, err)
		}
		return rec.Code, rec.Body.Bytes(), nil
	}
	return 0, nil, fmt.Errorf("restbridge: %T is no strict response object", out)
}

// problemError is the catalogue error of a REST problem answer, with its field errors.
func problemError(status int, body []byte) error {
	var p struct {
		Code   string `json:"code"`
		Detail string `json:"detail"`
		Errors []struct {
			Code    string `json:"code"`
			Field   string `json:"field"`
			Message string `json:"message"`
		} `json:"errors"`
	}
	if err := json.Unmarshal(body, &p); err != nil || p.Code == "" {
		return fmt.Errorf("restbridge: REST answered %d without a problem code", status)
	}
	spec, ok := apperr.ByReason(p.Code)
	if !ok {
		return fmt.Errorf("restbridge: REST answered %d with %q, which is not in the catalogue", status, p.Code)
	}
	e := apperr.New(spec.Code, p.Detail).WithCause(fmt.Errorf("REST %d %s", status, p.Code))
	if len(p.Errors) > 0 {
		// The problem's field errors (a rule's type errors) go along as violations: the field path
		// as REST names it (a JSON pointer becomes a dotted path), the item's code as the rule id.
		fields := make([]*apperr.FieldError, len(p.Errors))
		for i, fe := range p.Errors {
			rule := fe.Code
			if rule == "" {
				rule = p.Code
			}
			path := strings.ReplaceAll(strings.TrimPrefix(fe.Field, "/"), "/", ".")
			fields[i] = &apperr.FieldError{Field: path, RuleID: rule, Message: fe.Message}
		}
		e = e.WithFields(fields...)
	}
	return e
}

// ID reads a request's id field (a path value); protovalidate has checked its form already.
func ID(field, s string) (uuid.UUID, error) {
	id, err := uuid.Parse(s)
	if err != nil {
		return uuid.Nil, apperr.Field(field, "string.uuid", "must be a UUID")
	}
	return id, nil
}
