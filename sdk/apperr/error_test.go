package apperr

import (
	"errors"
	"fmt"
	"testing"

	commonv1 "github.com/siriusfreak/lifeholder/sdk/gen/go/lifeholder/common/v1"
)

func TestErrorIsMatchesByCode(t *testing.T) {
	cause := errors.New("no rows")
	err := fmt.Errorf("tasks: %w", NotFound.WithMessage("no such task").WithCause(cause))
	if !errors.Is(err, NotFound) || errors.Is(err, Conflict) || !errors.Is(err, cause) {
		t.Fatalf("errors.Is on %v", err)
	}
	if got := err.Error(); got != "tasks: not_found: no such task: no rows" {
		t.Fatalf("Error() = %q", got)
	}
	var ae *Error
	if !errors.As(err, &ae) || ae.Code != commonv1.AppError_APP_ERROR_NOT_FOUND {
		t.Fatalf("errors.As: %v", ae)
	}
}

func TestErrorCopiesLeaveSentinelsAlone(t *testing.T) {
	params := map[string]string{"max": "200"}
	e := Invalid.WithParams(params).WithHint("lh://help/tasks")
	params["max"] = "1"
	if Invalid.Params != nil || Invalid.Hint != "" || Invalid.Message != "invalid request" {
		t.Fatalf("sentinel changed: %+v", Invalid)
	}
	d := e.Detail()
	if d.GetReason() != "invalid" || d.GetParams()["max"] != "200" || d.GetHint() != "lh://help/tasks" {
		t.Fatalf("detail = %v", d)
	}
}
