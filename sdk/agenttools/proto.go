package agenttools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connectproto"
	"github.com/google/jsonschema-go/jsonschema"
	"google.golang.org/adk/agent"
	"google.golang.org/adk/tool"
	"google.golang.org/adk/tool/functiontool"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/known/structpb"

	agentv1 "github.com/siriusfreak/lifeholder/sdk/gen/go/lifeholder/agent/v1"
	commonv1 "github.com/siriusfreak/lifeholder/sdk/gen/go/lifeholder/common/v1"
	"github.com/siriusfreak/lifeholder/sdk/protoconv"
	"github.com/siriusfreak/lifeholder/sdk/rpc"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// Spec is one generated tool (protoc-gen-lh-tools, ARCH-V2 §3.2): a method of an *AgentService
// with its (lifeholder.agent.v1.tool) option, the method comment as Description and JSON Schemas
// built from the request and response messages (proto field names, short enum values, field
// comments as descriptions, buf.validate rules as constraints).
type Spec struct {
	// Procedure is the Connect procedure the tool calls on the in-process Agent server.
	Procedure    string
	Tool         *agentv1.Tool
	Description  string
	InputSchema  string
	OutputSchema string
}

// ActionDefault is what the registry's policy table says about an action kind (be-Q15): the class
// of its plans, the default mode and the surfaces of the tools that record it.
type ActionDefault struct {
	Risk     agentv1.Risk
	Mode     agentv1.Mode
	Surfaces []agentv1.Surface
}

// Token scopes of agent calls (AGENT-FIRST §3.5): the Agent server's rpcauth checks them against
// the tool's scopes.
const (
	ScopeRecordsRead  = "records:read"
	ScopeRecordsPlan  = "records:plan"
	ScopeRecordsApply = "records:apply"
	ScopeJobsRun      = "jobs:run"
	ScopeMailReadSelf = "mail:read:self"
)

// protoTool is a generated tool: Build binds the scope, Run decodes the arguments into the request
// message, calls the Agent server in-process (its interceptors check the caller's scopes, validate
// the request and map errors) and encodes the response with the same JSON conventions.
type protoTool struct {
	spec    Spec
	in, out *jsonschema.Schema
	run     func(ctx context.Context, args map[string]any) (map[string]any, error)
}

// protoProposing is a plan, propose or ask tool: it changes nothing by itself, so NewRegistry
// admits it like NewPlanning's and NewProposing's tools.
type protoProposing struct{ *protoTool }

func (protoProposing) proposesOnly() {}

// Correction reports whether the tool is a plan_* tool (served with allow_write on MCP).
func (t protoProposing) Correction() bool {
	return t.spec.Tool.GetKind() == agentv1.ToolKind_TOOL_KIND_PLAN
}

// protoOperator is an apply or ops tool: only NewOpsRegistry admits it.
type protoOperator struct{ *protoTool }

func (t protoOperator) operator() OpSpec {
	op := OpSpec{ReadOnly: t.spec.Tool.GetReadOnly(), Destructive: t.spec.Tool.GetDestructive()}
	for _, s := range t.spec.Tool.GetScopes() {
		if s != ScopeRecordsRead && s != ScopeMailReadSelf {
			op.Scope = s
		}
	}
	return op
}

// NewProto makes the tool of spec; call is the method of the service's generated client
// (tasksv1connect.TasksAgentServiceClient over rpc.Servers.AgentClient). The generated
// <Service>Tools functions call it; modules do not.
func NewProto[Req, Resp proto.Message](spec Spec, call func(context.Context, Req) (Resp, error)) (Tool, error) {
	if spec.Tool == nil || spec.Tool.GetName() == "" || call == nil {
		return nil, fmt.Errorf("agenttools: generated tool %q needs its option, a name and a call", spec.Procedure)
	}
	t := &protoTool{spec: spec}
	for _, s := range []struct {
		dst  **jsonschema.Schema
		json string
	}{{&t.in, spec.InputSchema}, {&t.out, spec.OutputSchema}} {
		if s.json == "" {
			continue
		}
		*s.dst = &jsonschema.Schema{}
		if err := json.Unmarshal([]byte(s.json), *s.dst); err != nil {
			return nil, fmt.Errorf("agenttools: %s: schema: %w", spec.Tool.GetName(), err)
		}
	}
	var zero Req
	reqType := zero.ProtoReflect().Type()
	t.run = func(ctx context.Context, args map[string]any) (map[string]any, error) {
		req, ok := reqType.New().Interface().(Req)
		if !ok {
			return nil, fmt.Errorf("agenttools: %s: request type", spec.Tool.GetName())
		}
		if err := DecodeArgs(args, req); err != nil {
			return nil, &ToolError{Code: "invalid_argument", Message: err.Error()}
		}
		resp, err := call(ctx, req)
		if err != nil {
			return nil, toolError(err)
		}
		out, err := EncodeResult(resp)
		if err != nil || spec.Tool.GetKind() != agentv1.ToolKind_TOOL_KIND_PLAN {
			return out, err
		}
		// A plan answers {"result": plan} as NewPlanning's tools always have: ADK wraps their
		// PlanOutput (its raw preview has no object schema), and MCP clients read it there.
		return map[string]any{"result": out}, nil
	}
	if _, err := t.build(scope.Scope{}); err != nil {
		return nil, fmt.Errorf("agenttools: %s: %w", spec.Tool.GetName(), err)
	}
	switch spec.Tool.GetKind() {
	case agentv1.ToolKind_TOOL_KIND_READ:
		return t, nil
	case agentv1.ToolKind_TOOL_KIND_PLAN, agentv1.ToolKind_TOOL_KIND_PROPOSE, agentv1.ToolKind_TOOL_KIND_ASK:
		return protoProposing{t}, nil
	case agentv1.ToolKind_TOOL_KIND_APPLY, agentv1.ToolKind_TOOL_KIND_OPS:
		return protoOperator{t}, nil
	}
	return nil, fmt.Errorf("agenttools: %s: kind %v", spec.Tool.GetName(), spec.Tool.GetKind())
}

func (t *protoTool) Name() string { return t.spec.Tool.GetName() }

// Mutating: reads do not; plan, propose and ask tools only record (NewRegistry admits them as
// proposers); apply and ops tools do unless they are read-only.
func (t *protoTool) Mutating() bool {
	switch t.spec.Tool.GetKind() {
	case agentv1.ToolKind_TOOL_KIND_READ:
		return false
	case agentv1.ToolKind_TOOL_KIND_APPLY, agentv1.ToolKind_TOOL_KIND_OPS:
		return !t.spec.Tool.GetReadOnly()
	}
	return true
}

func (t *protoTool) protoSpec() Spec { return t.spec }

func (t *protoTool) Build(s scope.Scope) tool.Tool {
	built, err := t.build(s)
	if err != nil {
		panic(fmt.Sprintf("agenttools: %s: %v", t.Name(), err)) // see funcTool.Build
	}
	return built
}

func (t *protoTool) build(s scope.Scope) (tool.Tool, error) {
	return functiontool.New(functiontool.Config{Name: t.Name(), Description: t.spec.Description, InputSchema: t.in, OutputSchema: t.out},
		func(ctx agent.ToolContext, args map[string]any) (map[string]any, error) {
			if err := s.Validate(); err != nil {
				return nil, err
			}
			surface, caller, ok := agentCaller(ctx)
			if !ok {
				return nil, &ToolError{Code: "forbidden_scope", Message: t.Name() + " was called without a caller"}
			}
			if !slices.Contains(t.spec.Tool.GetSurfaces(), surface) {
				return nil, &ToolError{Code: "forbidden_scope", Message: t.Name() + " is not offered on " + string(caller.Surface)}
			}
			return t.run(rpc.WithCaller(scope.With(ctx, s), caller), args)
		})
}

type specced interface{ protoSpec() Spec }

// ProtoSpec returns the generated spec of t; ok is false for a hand-written tool.
func ProtoSpec(t Tool) (Spec, bool) {
	if x, ok := t.(specced); ok {
		return x.protoSpec(), true
	}
	return Spec{}, false
}

// agentCaller is the Agent server's Caller for a tool call: an MCP token's scopes and mode
// (mcp_tokens.scopes, AGENT-FIRST §3.5; a caller without scopes has those of its allow_write and
// allow_mail, interactive), or the in-app
// assistant (ChatCaller), which plans (the person approves in the app) and reads the person's own
// mail, or a scheduled run (SurfaceSchedule: reads and plans, mail only if its schedule allows).
// Any other context fails closed (ok false): a job that runs generated tools must say who it is,
// never inherit the assistant's mail scope.
func agentCaller(ctx context.Context) (agentv1.Surface, rpc.Caller, bool) {
	c, ok := CallerFrom(ctx)
	if !ok {
		return agentv1.Surface_SURFACE_UNSPECIFIED, rpc.Caller{}, false
	}
	switch c.Surface {
	case SurfaceMCP:
		mode := rpc.ModeInteractive
		if c.Mode == ModeAutonomous {
			mode = rpc.ModeAutonomous
		}
		return agentv1.Surface_SURFACE_MCP, rpc.Caller{Surface: rpc.SurfaceMCP, Scopes: c.ScopesOf(), Mode: mode,
			Mail: c.Mail, TokenID: c.Ref}, true
	case SurfaceChat:
		return agentv1.Surface_SURFACE_CHAT, rpc.Caller{Surface: rpc.SurfaceChat,
			Scopes: []string{ScopeRecordsRead, ScopeRecordsPlan, ScopeMailReadSelf}, Mode: rpc.ModeInteractive, Mail: true}, true
	case SurfaceSchedule:
		// A schedule reads and plans, autonomously; mail only when its owner allowed it. A
		// schedule caller that does not name its schedule fails closed.
		if c.Ref == "" {
			return agentv1.Surface_SURFACE_UNSPECIFIED, rpc.Caller{}, false
		}
		scopes := []string{ScopeRecordsRead, ScopeRecordsPlan}
		if c.Mail {
			scopes = append(scopes, ScopeMailReadSelf)
		}
		return agentv1.Surface_SURFACE_SCHEDULE, rpc.Caller{Surface: rpc.SurfaceSchedule, Scopes: scopes, Mode: rpc.ModeAutonomous,
			Mail: c.Mail, TokenID: c.Ref}, true
	}
	return agentv1.Surface_SURFACE_UNSPECIFIED, rpc.Caller{}, false
}

// ToolError is a tool failure the agent can act on (AGENT-FIRST §3.1): the catalogue reason, the
// server's message, whether retrying may help and a hint. Its text is that object as JSON, which
// MCP returns as the isError content and the assistant sees as the function's error.
type ToolError struct {
	Code      string `json:"code"`
	Message   string `json:"message"`
	Retryable bool   `json:"retryable,omitempty"`
	Hint      string `json:"hint,omitempty"`
	// RetryAfter is when a retryable call can pass again, in seconds (CodeRateLimited, CodeBudgetExceeded).
	RetryAfter int `json:"retry_after_seconds,omitempty"`
}

func (e *ToolError) Error() string {
	b, _ := json.Marshal(e)
	return string(b)
}

// toolError turns the Agent server's *connect.Error (with its ErrorDetail) into a ToolError.
func toolError(err error) error {
	ce, ok := errors.AsType[*connect.Error](err)
	if !ok {
		return err
	}
	out := &ToolError{Code: strings.ToLower(ce.Code().String()), Message: ce.Message()}
	for _, d := range ce.Details() {
		m, uerr := connectproto.UnmarshalErrorDetail(d)
		if ed, ok := m.(*commonv1.ErrorDetail); uerr == nil && ok {
			out.Code, out.Retryable, out.Hint = ed.GetReason(), ed.GetRetryable(), ed.GetHint()
			break
		}
	}
	return out
}

// DecodeArgs fills msg from a tool call's JSON arguments: short enum values (mine) become their
// proto names (LIST_SCOPE_MINE), then protojson parses strictly, so an unknown or misspelt
// argument is an error instead of being dropped. A hidden field cannot be set.
func DecodeArgs(args map[string]any, msg proto.Message) error {
	b, err := json.Marshal(args)
	if err != nil {
		return err
	}
	var v any
	if err := json.Unmarshal(b, &v); err != nil {
		return err
	}
	if v == nil {
		v = map[string]any{}
	}
	if err := walkEnums(v, msg.ProtoReflect().Descriptor(), true); err != nil {
		return err
	}
	if b, err = json.Marshal(v); err != nil {
		return err
	}
	return protojson.UnmarshalOptions{}.Unmarshal(b, msg)
}

// EncodeResult writes msg as the API's JSON (proto field names, default values written out) with
// short enum values, as a JSON object.
func EncodeResult(msg proto.Message) (map[string]any, error) {
	b, err := protojson.MarshalOptions{UseProtoNames: true, EmitDefaultValues: true}.Marshal(msg)
	if err != nil {
		return nil, err
	}
	out := map[string]any{}
	if err := json.Unmarshal(b, &out); err != nil {
		return nil, err
	}
	if err := walkEnums(out, msg.ProtoReflect().Descriptor(), false); err != nil {
		return nil, err
	}
	return out, nil
}

// walkEnums converts the enum values of v (JSON of message md) between short names and proto
// names: toProto for arguments, the other way for results. Well-known types are left alone.
func walkEnums(v any, md protoreflect.MessageDescriptor, toProto bool) error {
	if isWellKnown(md) {
		return nil
	}
	obj, ok := v.(map[string]any)
	if !ok {
		return nil // protojson reports the wrong shape
	}
	for key, val := range obj {
		fd := md.Fields().ByName(protoreflect.Name(key))
		if fd == nil {
			fd = md.Fields().ByJSONName(key)
		}
		if fd == nil {
			continue // protojson refuses it
		}
		if toProto && hidden(fd) {
			return fmt.Errorf("unknown argument %q", key)
		}
		conv := func(x any) (any, error) { return convertValue(x, fd, toProto) }
		switch {
		case fd.IsMap():
			if m, ok := val.(map[string]any); ok {
				for k, x := range m {
					y, err := convertValue(x, fd.MapValue(), toProto)
					if err != nil {
						return err
					}
					m[k] = y
				}
			}
		case fd.IsList():
			if l, ok := val.([]any); ok {
				for i, x := range l {
					y, err := conv(x)
					if err != nil {
						return err
					}
					l[i] = y
				}
			}
		default:
			y, err := conv(val)
			if err != nil {
				return err
			}
			obj[key] = y
		}
	}
	return nil
}

func convertValue(x any, fd protoreflect.FieldDescriptor, toProto bool) (any, error) {
	switch fd.Kind() {
	case protoreflect.EnumKind:
		s, ok := x.(string)
		if !ok {
			return x, nil
		}
		return convertEnum(s, fd.Enum(), toProto)
	case protoreflect.MessageKind, protoreflect.GroupKind:
		return x, walkEnums(x, fd.Message(), toProto)
	}
	return x, nil
}

// convertEnum maps "mine" ↔ "LIST_SCOPE_MINE" (protoconv's short names). In arguments "" is the
// zero value and anything else must be a short name; in results the zero value is "".
func convertEnum(s string, ed protoreflect.EnumDescriptor, toProto bool) (string, error) {
	if toProto {
		if s == "" {
			return string(ed.Values().ByNumber(0).Name()), nil
		}
		n, ok := protoconv.Parse(ed, s)
		if !ok {
			return "", fmt.Errorf("%q is not one of the values of %s", s, ed.Name())
		}
		return string(ed.Values().ByNumber(n).Name()), nil
	}
	v := ed.Values().ByName(protoreflect.Name(s))
	if v == nil || v.Number() == 0 {
		return "", nil
	}
	return protoconv.ShortName(v), nil
}

func isWellKnown(md protoreflect.MessageDescriptor) bool {
	return md.ParentFile().Package() == "google.protobuf"
}

func hidden(fd protoreflect.FieldDescriptor) bool {
	f, ok := proto.GetExtension(fd.Options(), agentv1.E_Field).(*agentv1.Field)
	return ok && f.GetHidden()
}

// PlanProto is out as the lifeholder.agent.v1.Plan a generated plan method answers: the same
// fields and JSON names, so an MCP client sees the answer of the hand-written tool it replaces.
func PlanProto(out PlanOutput) (*agentv1.Plan, error) {
	p := &agentv1.Plan{ProposalId: out.ProposalID, Status: out.Status, Summary: out.Summary, Next: out.Next}
	if out.ExpiresAt != "" {
		p.ExpiresAt = &out.ExpiresAt
	}
	if out.DecideURL != "" {
		p.DecideUrl = &out.DecideURL
	}
	if len(out.Preview) > 0 && string(out.Preview) != "null" {
		p.Preview = &structpb.Value{}
		if err := protojson.Unmarshal(out.Preview, p.Preview); err != nil {
			return nil, fmt.Errorf("agenttools: plan preview: %w", err)
		}
	}
	return p, nil
}
