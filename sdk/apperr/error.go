package apperr

import (
	"maps"

	commonv1 "github.com/siriusfreak/lifeholder/sdk/gen/go/lifeholder/common/v1"
)

// Error is a use case's failure with its catalogue code: the rpc error interceptor turns it into a
// *connect.Error with the code's Connect code and an ErrorDetail. Message is plain English for logs
// and API clients that print it; the web app shows its own translation of the reason instead.
//
// errors.Is matches two Errors by Code alone, so a use case can return New(NotFoundCode, "no such
// task") and a caller can still test errors.Is(err, apperr.NotFound); two extension errors
// (Extension, a unit's own reason) match by their reason.
type Error struct {
	Code    commonv1.AppError
	Message string
	// Params fill the localized message (error.<reason>), e.g. {"max": "200"}.
	Params map[string]string
	// Hint points an agent at what to do next (a help topic or a tool), never text for a person.
	Hint string
	// Fields are the field violations behind the error (a rule that does not type-check): the rpc
	// interceptor adds them as buf.validate.Violations beside the ErrorDetail, the code stays e's.
	Fields []*FieldError
	cause  error
	// ext is the unit's reason of an APP_ERROR_EXTENSION error (Extension).
	ext Reason
}

// New returns an Error for code. An unknown code is a programming error the rpc interceptor
// reports as internal.
func New(code commonv1.AppError, message string) *Error {
	return &Error{Code: code, Message: message}
}

// Sentinels for the common outcomes; compare with errors.Is, return New(...) or a With* copy to
// say more.
var (
	NotFound  = New(commonv1.AppError_APP_ERROR_NOT_FOUND, "not found")
	Invalid   = New(commonv1.AppError_APP_ERROR_INVALID, "invalid request")
	Forbidden = New(commonv1.AppError_APP_ERROR_FORBIDDEN, "forbidden")
	Conflict  = New(commonv1.AppError_APP_ERROR_CONFLICT, "conflict")
)

func (e *Error) Error() string {
	s, ok := e.Spec()
	reason := e.Code.String()
	if ok {
		reason = s.Reason
	}
	msg := reason
	if e.Message != "" {
		msg += ": " + e.Message
	}
	if e.cause != nil {
		msg += ": " + e.cause.Error()
	}
	return msg
}

// Unwrap returns the cause given to WithCause.
func (e *Error) Unwrap() error { return e.cause }

// Is matches another *Error with the same code (for APP_ERROR_EXTENSION: the same unit's reason).
func (e *Error) Is(target error) bool {
	t, ok := target.(*Error)
	return ok && t != nil && t.Code == e.Code &&
		(e.Code != commonv1.AppError_APP_ERROR_EXTENSION || t.ext.String() == e.ext.String())
}

// Spec is the catalogue entry e answers with: its code's, or for an extension error its unit's
// reason with that reason's Connect code and retryable (code APP_ERROR_EXTENSION). ok is false for
// a code outside the catalogue and an extension error whose reason is not valid, which the rpc
// interceptor answers as internal.
func (e *Error) Spec() (Spec, bool) {
	if e.Code == commonv1.AppError_APP_ERROR_EXTENSION {
		if e.ext.Validate() != nil {
			return Spec{}, false
		}
		return e.ext.spec(), true
	}
	return Lookup(e.Code)
}

// Extension returns the unit's reason of an extension error (Extension).
func (e *Error) Extension() (Reason, bool) {
	return e.ext, e.Code == commonv1.AppError_APP_ERROR_EXTENSION && e.ext.Validate() == nil
}

// WithMessage returns a copy with another message.
func (e *Error) WithMessage(message string) *Error {
	c := e.clone()
	c.Message = message
	return c
}

// WithParams returns a copy with the localized message's parameters.
func (e *Error) WithParams(params map[string]string) *Error {
	c := e.clone()
	c.Params = maps.Clone(params)
	return c
}

// WithHint returns a copy with an agent hint.
func (e *Error) WithHint(hint string) *Error {
	c := e.clone()
	c.Hint = hint
	return c
}

// WithFields returns a copy with the field violations behind it.
func (e *Error) WithFields(fields ...*FieldError) *Error {
	c := e.clone()
	c.Fields = append([]*FieldError(nil), fields...)
	return c
}

// WithCause returns a copy wrapping err: it shows in logs and errors.Is/As, never on the wire.
func (e *Error) WithCause(err error) *Error {
	c := e.clone()
	c.cause = err
	return c
}

// Detail is the ErrorDetail of e (catalogue reason and retryable, or the unit's for an extension
// error; e's params and hint).
func (e *Error) Detail() *commonv1.ErrorDetail {
	if r, ok := e.Extension(); ok {
		return extensionDetail(r, e.Params, e.Hint)
	}
	return Detail(e.Code, e.Params, e.Hint)
}

func (e *Error) clone() *Error {
	c := *e
	c.Params = maps.Clone(e.Params)
	c.Fields = append([]*FieldError(nil), e.Fields...)
	return &c
}
