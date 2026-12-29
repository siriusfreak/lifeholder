package restbridge

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"

	llmlogv1 "github.com/siriusfreak/lifeholder/gen/go/lifeholder/llmlog/v1"
	"github.com/siriusfreak/lifeholder/sdk/apperr"
	commonv1 "github.com/siriusfreak/lifeholder/sdk/gen/go/lifeholder/common/v1"
)

// Strict response objects as oapi-codegen writes them: each writes itself in its Visit method.
type okJSON map[string]any

func (r okJSON) VisitOpResponse(w http.ResponseWriter) error {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	return json.NewEncoder(w).Encode(map[string]any(r))
}

type noContent struct{}

func (noContent) VisitOpResponse(w http.ResponseWriter) error {
	w.WriteHeader(http.StatusNoContent)
	return nil
}

type problem struct {
	status int
	body   string
}

func (p problem) VisitOpResponse(w http.ResponseWriter) error {
	w.Header().Set("Content-Type", "application/problem+json")
	w.WriteHeader(p.status)
	_, err := w.Write([]byte(p.body))
	return err
}

// A REST request object: path values, query parameters and a body.
type reqObject struct {
	ID     string
	Params struct {
		Cursor *string `json:"cursor,omitempty"`
		Limit  *int32  `json:"limit,omitempty"`
	}
	Body *struct {
		Task string `json:"task"`
	}
}

func TestRequest(t *testing.T) {
	cursor, limit := "abc", int32(5)
	req := &llmlogv1.ListLlmCallsRequest{Cursor: &cursor, Limit: &limit}
	var in reqObject
	if err := Request(req, nil, &in); err != nil || *in.Params.Cursor != "abc" || *in.Params.Limit != 5 {
		t.Fatalf("params %+v: %v", in.Params, err)
	}
	// task has no place in this request object (no body): refused, never dropped.
	task := "x"
	req.Task = &task
	err := Request(req, nil, &reqObject{})
	if ae, ok := errors.AsType[*apperr.Error](err); !ok || ae.Code != commonv1.AppError_APP_ERROR_BAD_REQUEST || !strings.Contains(err.Error(), "task") {
		t.Errorf("dropped field: %v", err)
	}
	// With a body it lands there; a path field is the caller's to set.
	in = reqObject{Body: &struct {
		Task string `json:"task"`
	}{}}
	if err := Request(req, nil, &in); err != nil || in.Body.Task != "x" {
		t.Errorf("body %+v: %v", in.Body, err)
	}
	if err := Request(req, []string{"task"}, &reqObject{}); err != nil {
		t.Errorf("path field: %v", err)
	}
	// An enum set to UNSPECIFIED is refused with its path.
	put := &llmlogv1.PutRedactionSettingsRequest{Disabled: []llmlogv1.RedactionClass{llmlogv1.RedactionClass_REDACTION_CLASS_IBAN, 0}}
	var fe *apperr.FieldError
	if err := Request(put, nil, &struct{}{}); !errors.As(err, &fe) || fe.Field != "disabled" {
		t.Errorf("unspecified enum: %v", err)
	}
}

func TestAnswer(t *testing.T) {
	// A 200 answer under the response's field, enum strings as values.
	out := okJSON{"classes": []any{map[string]any{"class": "iban", "masked": true}}, "task_keeps": []any{}}
	resp, err := Answer(out, nil, "settings", &llmlogv1.GetRedactionSettingsResponse{})
	if err != nil || len(resp.GetSettings().GetClasses()) != 1 ||
		resp.GetSettings().GetClasses()[0].GetClass() != llmlogv1.RedactionClass_REDACTION_CLASS_IBAN {
		t.Fatalf("wrapped: %v %v", resp, err)
	}
	// The answer's fields are the response's own.
	page, err := Answer(okJSON{"items": []any{}, "next_cursor": "n1", "summary": map[string]any{"days": 30, "calls": 2}}, nil, "",
		&llmlogv1.ListLlmCallsResponse{})
	if err != nil || page.GetNextCursor() != "n1" || page.GetSummary().GetCalls() != 2 {
		t.Fatalf("flat: %v %v", page, err)
	}
	// A field the message does not have is an error, not dropped.
	if _, err := Answer(okJSON{"items": []any{}, "surprise": 1}, nil, "", &llmlogv1.ListLlmCallsResponse{}); err == nil {
		t.Error("unknown field accepted")
	}
	if r, err := Answer(noContent{}, nil, "", &llmlogv1.ClearLlmCallsResponse{}); err != nil || r == nil {
		t.Errorf("204: %v %v", r, err)
	}
	// A problem is the catalogue error of its code, with its field errors.
	_, err = Answer(problem{http.StatusNotFound, `{"status":404,"code":"not_found","detail":"no such call"}`}, nil, "", &llmlogv1.ClearLlmCallsResponse{})
	if ae, ok := errors.AsType[*apperr.Error](err); !ok || ae.Code != commonv1.AppError_APP_ERROR_NOT_FOUND || ae.Message != "no such call" {
		t.Errorf("problem: %v", err)
	}
	_, err = Answer(problem{422, `{"status":422,"code":"invalid_rule","errors":[{"field":"/steps/0/params","message":"unknown","code":"invalid_rule"}]}`},
		nil, "", &llmlogv1.ClearLlmCallsResponse{})
	if ae, ok := errors.AsType[*apperr.Error](err); !ok || len(ae.Fields) != 1 || ae.Fields[0].Field != "steps.0.params" || ae.Fields[0].RuleID != "invalid_rule" {
		t.Errorf("field errors: %v", err)
	}
	if _, err := Answer(problem{400, `{"status":400,"code":"no_such_code"}`}, nil, "", &llmlogv1.ClearLlmCallsResponse{}); err == nil ||
		errors.As(err, new(*apperr.Error)) {
		t.Errorf("an unknown code must be internal: %v", err)
	}
	// The handler's own failure passes as it is (the interceptor answers internal); no object is one.
	boom := errors.New("boom")
	if _, err := Answer(nil, boom, "", &llmlogv1.ClearLlmCallsResponse{}); !errors.Is(err, boom) {
		t.Errorf("handler error: %v", err)
	}
	if _, err := Answer(42, nil, "", &llmlogv1.ClearLlmCallsResponse{}); err == nil {
		t.Error("a value without Visit accepted")
	}
}

func TestID(t *testing.T) {
	if _, err := ID("id", "nope"); !errors.As(err, new(*apperr.FieldError)) {
		t.Errorf("bad id: %v", err)
	}
	if id, err := ID("id", "6f1c1f0e-8a44-4b8e-9d0e-6d1b0b1f2a3c"); err != nil || id.String() != "6f1c1f0e-8a44-4b8e-9d0e-6d1b0b1f2a3c" {
		t.Errorf("id %v %v", id, err)
	}
}
