package apperr

import (
	"errors"
	"fmt"
)

// FieldError is a field violation found by hand-written checks: Field is the path from the
// request message (dotted proto names, "price.amount"), RuleID the rule it broke, named like
// protovalidate's ("string.pattern", "required", "lifeholder.iso_date") so the web app maps both
// the same way. Rpc interceptors turn it into buf.validate.Violations; its AppError is
// invalid_argument.
type FieldError struct {
	Field   string
	RuleID  string
	Message string
}

// Field returns a FieldError.
func Field(field, ruleID, message string) error {
	return &FieldError{Field: field, RuleID: ruleID, Message: message}
}

func (e *FieldError) Error() string {
	if e.Field == "" {
		return fmt.Sprintf("invalid: %s (%s)", e.Message, e.RuleID)
	}
	return fmt.Sprintf("invalid %s: %s (%s)", e.Field, e.Message, e.RuleID)
}

// Under puts a FieldError in err under the field prefix: a converter reports "amount", the caller
// knows it was the request's "price" and gets "price.amount". Other errors pass unchanged.
func Under(prefix string, err error) error {
	var fe *FieldError
	if prefix == "" || !errors.As(err, &fe) {
		return err
	}
	field := prefix
	if fe.Field != "" {
		field += "." + fe.Field
	}
	return &FieldError{Field: field, RuleID: fe.RuleID, Message: fe.Message}
}
