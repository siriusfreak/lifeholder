package main

import (
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	validatepb "buf.build/gen/go/bufbuild/protovalidate/protocolbuffers/go/buf/validate"
	"google.golang.org/protobuf/encoding/prototext"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protodesc"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"
	"google.golang.org/protobuf/types/descriptorpb"
	"google.golang.org/protobuf/types/known/timestamppb"
	"google.golang.org/protobuf/types/pluginpb"

	tasksv1 "github.com/siriusfreak/lifeholder/gen/go/lifeholder/tasks/v1"
	"github.com/siriusfreak/lifeholder/sdk/agenttools"
	agentv1 "github.com/siriusfreak/lifeholder/sdk/gen/go/lifeholder/agent/v1"
	commonv1 "github.com/siriusfreak/lifeholder/sdk/gen/go/lifeholder/common/v1"
)

const tasksFile = "lifeholder/tasks/v1/tasks_agent.proto"

// module is the Go module path (lifeholder, or its public path after the publication rename), read
// off a generated package: the import paths the plugin writes start with it.
var module = strings.TrimSuffix(reflect.TypeFor[tasksv1.AgentTask]().PkgPath(), "/gen/go/lifeholder/tasks/v1")

// fileProto is a registered file as the plugin receives it (without comments: the Go descriptors
// carry none, so tests add them with setComment()).
func fileProto(t *testing.T, path string) *descriptorpb.FileDescriptorProto {
	t.Helper()
	fd, err := protoregistry.GlobalFiles.FindFileByPath(path)
	if err != nil {
		t.Fatal(err)
	}
	return protodesc.ToFileDescriptorProto(fd)
}

// deps are the files every test request carries, dependencies first.
func deps(t *testing.T) []*descriptorpb.FileDescriptorProto {
	var out []*descriptorpb.FileDescriptorProto
	seen := map[string]bool{}
	var add func(fd protoreflect.FileDescriptor)
	add = func(fd protoreflect.FileDescriptor) {
		if seen[fd.Path()] {
			return
		}
		seen[fd.Path()] = true
		imps := fd.Imports()
		for i := range imps.Len() {
			add(imps.Get(i).FileDescriptor)
		}
		out = append(out, protodesc.ToFileDescriptorProto(fd))
	}
	for _, f := range []protoreflect.FileDescriptor{tasksv1.File_lifeholder_tasks_v1_tasks_agent_proto, timestamppb.File_google_protobuf_timestamp_proto,
		commonv1.File_lifeholder_common_v1_scope_proto, commonv1.File_lifeholder_common_v1_rules_proto} {
		add(f)
	}
	// The tasks file is the one under test; drop it from the dependencies.
	return slices.DeleteFunc(out, func(f *descriptorpb.FileDescriptorProto) bool { return f.GetName() == tasksFile })
}

// setComment sets the leading comment of the element at path.
func setComment(f *descriptorpb.FileDescriptorProto, text string, path ...int32) {
	if f.SourceCodeInfo == nil {
		f.SourceCodeInfo = &descriptorpb.SourceCodeInfo{}
	}
	f.SourceCodeInfo.Location = append(f.SourceCodeInfo.Location, &descriptorpb.SourceCodeInfo_Location{
		Path: path, Span: []int32{0, 0, 0}, LeadingComments: proto.String(text)})
}

// Paths into a FileDescriptorProto (descriptor.proto field numbers).
const (
	pathMessage = 4
	pathService = 6
	pathMethod  = 2
	pathField   = 2
)

// tasksWithComments is the pilot's file with its method comments, as buf sends it.
func tasksWithComments(t *testing.T) *descriptorpb.FileDescriptorProto {
	f := fileProto(t, tasksFile)
	setComment(f, " Lists the user's to-dos.\n", pathService, 0, pathMethod, 0)
	setComment(f, " buf:lint:ignore RPC_RESPONSE_STANDARD_NAME\n\n Plans to-dos.\n Second line.\n", pathService, 0, pathMethod, 1)
	return f
}

func run(t *testing.T, files ...*descriptorpb.FileDescriptorProto) (*pluginpb.CodeGeneratorResponse, error) {
	t.Helper()
	return runWith(t, "paths=source_relative", files...)
}

// runWith runs the plugin with the parameter param (buf.gen.yaml's opt list, comma-separated).
func runWith(t *testing.T, param string, files ...*descriptorpb.FileDescriptorProto) (*pluginpb.CodeGeneratorResponse, error) {
	t.Helper()
	req := &pluginpb.CodeGeneratorRequest{ProtoFile: append(deps(t), files...), Parameter: proto.String(param)}
	for _, f := range files {
		req.FileToGenerate = append(req.FileToGenerate, f.GetName())
	}
	// Generation reads options as the plugin binary does: through the registered extensions.
	b, err := proto.Marshal(req)
	if err != nil {
		t.Fatal(err)
	}
	req = &pluginpb.CodeGeneratorRequest{}
	if err := proto.Unmarshal(b, req); err != nil {
		t.Fatal(err)
	}
	var cfg config
	p, err := options(&cfg).New(req)
	if err != nil {
		t.Fatal(err)
	}
	if err := generate(p, cfg); err != nil {
		return nil, err
	}
	return p.Response(), nil
}

func TestGeneratesTheTasksTools(t *testing.T) {
	resp, err := run(t, tasksWithComments(t))
	if err != nil {
		t.Fatal(err)
	}
	files := map[string]string{}
	for _, f := range resp.GetFile() {
		files[f.GetName()] = f.GetContent()
	}
	tools, reg := files["lifeholder/tasks/v1/tasks_agent.lhtools.go"], files["lhtools/registry.lhtools.go"]
	for _, want := range []string{
		`Description: "Lists the user's to-dos."`,
		`Description: "Plans to-dos. Second line."`, // the lint directive is not part of it
		"func TasksAgentServiceTools(c TasksAgentServiceToolClient)",
		`Name: "plan_task_update"`,
		`UntrustedSources: []v1.Source{v1.Source_SOURCE_STATEMENT}`,
	} {
		if !strings.Contains(spaced(tools), want) {
			t.Errorf("tools file lacks %q:\n%s", want, tools)
		}
	}
	for _, want := range []string{`"/lifeholder.tasks.v1.TasksAgentService/PlanTaskUpdate": {"records:plan"}`, "func ScopesFor(spec v2.Spec) []string", `"tasks.update": {Risk: `,
		"tasksv1connect.NewTasksAgentServiceClient(c)", "package lhtools",
		`"list_tasks": {Untrusted: []string{"statement"}}`, `var Sources = agenttools.SourceTable{`} {
		if !strings.Contains(spaced(reg), want) {
			t.Errorf("registry lacks %q:\n%s", want, reg)
		}
	}
}

// spaced is s with every run of spaces as one (gofmt aligns the fields of a literal).
func spaced(s string) string {
	return strings.Join(strings.FieldsFunc(s, func(r rune) bool { return r == ' ' }), " ")
}

// methodOpt returns the tool option of the tasks file's method i, to change it.
func methodOpt(f *descriptorpb.FileDescriptorProto, i int) *agentv1.Tool {
	return proto.GetExtension(f.GetService()[0].GetMethod()[i].GetOptions(), agentv1.E_Tool).(*agentv1.Tool)
}

func TestToolRules(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(f *descriptorpb.FileDescriptorProto)
		want   string
	}{
		{"bad name", func(f *descriptorpb.FileDescriptorProto) { methodOpt(f, 0).Name = "List-Tasks" }, "name must match"},
		{"taken name", func(f *descriptorpb.FileDescriptorProto) { methodOpt(f, 1).Name = "list_tasks" }, "is taken"},
		{"read that writes", func(f *descriptorpb.FileDescriptorProto) { methodOpt(f, 0).ReadOnly = false }, "read tool is read_only"},
		{"read with side effects", func(f *descriptorpb.FileDescriptorProto) {
			f.GetService()[0].GetMethod()[0].GetOptions().IdempotencyLevel = nil
		}, "idempotency_level"},
		{"plan not returning Plan", func(f *descriptorpb.FileDescriptorProto) {
			f.GetService()[0].GetMethod()[1].OutputType = proto.String(".lifeholder.tasks.v1.TasksAgentServiceListTasksResponse")
		}, "returns lifeholder.agent.v1.Plan"},
		{"plan without action kind", func(f *descriptorpb.FileDescriptorProto) { methodOpt(f, 1).ActionKind = "" }, "action_kind"},
		{"mail plan applied by the agent", func(f *descriptorpb.FileDescriptorProto) {
			methodOpt(f, 1).Scopes = []string{"records:plan", "mail:read:self"}
		}, "HUMAN_IN_APP"},
		{"gmail action below X", func(f *descriptorpb.FileDescriptorProto) {
			o := methodOpt(f, 1)
			o.ActionKind, o.DefaultMode = "gmail.label", agentv1.Mode_MODE_HUMAN_IN_APP
		}, "risk X"},
		{"unknown scope", func(f *descriptorpb.FileDescriptorProto) { methodOpt(f, 0).Scopes = []string{"records:everything"} }, "unknown scope"},
		{"no surfaces", func(f *descriptorpb.FileDescriptorProto) { methodOpt(f, 0).Surfaces = nil }, "surfaces are required"},
		{"apply on a schedule", func(f *descriptorpb.FileDescriptorProto) {
			o := methodOpt(f, 1)
			o.Kind = agentv1.ToolKind_TOOL_KIND_APPLY
		}, "schedule applies nothing"},
		{"long description", func(f *descriptorpb.FileDescriptorProto) {
			methodOpt(f, 0).Frozen = false
			f.SourceCodeInfo = nil
			setComment(f, strings.Repeat("word ", 130), pathService, 0, pathMethod, 0)
			setComment(f, " Plans.\n", pathService, 0, pathMethod, 1)
		}, "at most 600"},
		{"no comment", func(f *descriptorpb.FileDescriptorProto) { f.SourceCodeInfo = nil }, "method comment"},
		{"method without the option", func(f *descriptorpb.FileDescriptorProto) {
			proto.ClearExtension(f.GetService()[0].GetMethod()[0].GetOptions(), agentv1.E_Tool)
		}, "every method of an *AgentService"},
		{"tool outside an AgentService", func(f *descriptorpb.FileDescriptorProto) {
			f.GetService()[0].Name = proto.String("TasksService")
		}, "tools live on an *AgentService"},
		{"another module's import", func(f *descriptorpb.FileDescriptorProto) {
			f.Dependency = append(f.Dependency, "lifeholder/finance/v1/x.proto")
		}, "imports lifeholder/finance/v1/x.proto"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := tasksWithComments(t)
			tc.change(f)
			files := []*descriptorpb.FileDescriptorProto{f}
			if tc.name == "another module's import" {
				files = []*descriptorpb.FileDescriptorProto{{Name: proto.String("lifeholder/finance/v1/x.proto"), Package: proto.String("lifeholder.finance.v1"),
					Syntax: proto.String("proto3"), Options: &descriptorpb.FileOptions{GoPackage: proto.String(module + "/gen/go/lifeholder/finance/v1;financev1")}}, f}
			}
			_, err := run(t, files...)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want %q", err, tc.want)
			}
		})
	}
}

// demoFile is a tool whose messages use every mapping the schema builder knows.
func demoFile(t *testing.T) *descriptorpb.FileDescriptorProto {
	t.Helper()
	rules := func(r *validatepb.FieldRules) *descriptorpb.FieldOptions {
		o := &descriptorpb.FieldOptions{}
		proto.SetExtension(o, validatepb.E_Field, r)
		return o
	}
	isoDate := &validatepb.StringRules{}
	proto.SetExtension(isoDate, commonv1.E_IsoDate, true)
	hidden := &descriptorpb.FieldOptions{}
	proto.SetExtension(hidden, agentv1.E_Field, &agentv1.Field{Hidden: true})
	field := func(name string, n int32, typ descriptorpb.FieldDescriptorProto_Type, typeName string, label descriptorpb.FieldDescriptorProto_Label,
		opts *descriptorpb.FieldOptions) *descriptorpb.FieldDescriptorProto {
		f := &descriptorpb.FieldDescriptorProto{Name: proto.String(name), Number: proto.Int32(n), Type: typ.Enum(), Label: label.Enum(),
			JsonName: proto.String(name), Options: opts}
		if typeName != "" {
			f.TypeName = proto.String(typeName)
		}
		return f
	}
	opt := descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL
	rep := descriptorpb.FieldDescriptorProto_LABEL_REPEATED
	T := descriptorpb.FieldDescriptorProto_TYPE_STRING
	req := &descriptorpb.DescriptorProto{Name: proto.String("DemoAgentServiceFindRequest"), Field: []*descriptorpb.FieldDescriptorProto{
		field("query", 1, T, "", opt, rules(&validatepb.FieldRules{Required: proto.Bool(true), Type: &validatepb.FieldRules_String_{String_: &validatepb.StringRules{MaxLen: proto.Uint64(200)}}})),
		field("whose", 2, descriptorpb.FieldDescriptorProto_TYPE_ENUM, ".lifeholder.common.v1.ListScope", opt,
			rules(&validatepb.FieldRules{Type: &validatepb.FieldRules_Enum{Enum: &validatepb.EnumRules{NotIn: []int32{3}}}})),
		field("id", 3, T, "", opt, rules(&validatepb.FieldRules{Type: &validatepb.FieldRules_String_{String_: &validatepb.StringRules{WellKnown: &validatepb.StringRules_Uuid{Uuid: true}}}})),
		field("day", 4, T, "", opt, rules(&validatepb.FieldRules{Type: &validatepb.FieldRules_String_{String_: isoDate}})),
		field("page_size", 5, descriptorpb.FieldDescriptorProto_TYPE_INT32, "", opt,
			rules(&validatepb.FieldRules{Type: &validatepb.FieldRules_Int32{Int32: &validatepb.Int32Rules{GreaterThan: &validatepb.Int32Rules_Gte{Gte: 0}, LessThan: &validatepb.Int32Rules_Lte{Lte: 200}}}})),
		field("tags", 6, T, "", rep, rules(&validatepb.FieldRules{Type: &validatepb.FieldRules_Repeated{Repeated: &validatepb.RepeatedRules{MaxItems: proto.Uint64(5),
			Items: &validatepb.FieldRules{Type: &validatepb.FieldRules_String_{String_: &validatepb.StringRules{MaxLen: proto.Uint64(20)}}}}}})),
		field("labels", 7, descriptorpb.FieldDescriptorProto_TYPE_MESSAGE, ".lifeholder.demo.v1.DemoAgentServiceFindRequest.LabelsEntry", rep, nil),
		field("since", 8, descriptorpb.FieldDescriptorProto_TYPE_MESSAGE, ".google.protobuf.Timestamp", opt, nil),
		field("token_id", 9, T, "", opt, hidden),
		field("job_id", 10, descriptorpb.FieldDescriptorProto_TYPE_INT64, "", opt, nil),
	}, NestedType: []*descriptorpb.DescriptorProto{{Name: proto.String("LabelsEntry"), Options: &descriptorpb.MessageOptions{MapEntry: proto.Bool(true)},
		Field: []*descriptorpb.FieldDescriptorProto{field("key", 1, T, "", opt, nil), field("value", 2, T, "", opt, nil)}}}}
	resp := &descriptorpb.DescriptorProto{Name: proto.String("DemoAgentServiceFindResponse"), Field: []*descriptorpb.FieldDescriptorProto{
		field("total", 1, descriptorpb.FieldDescriptorProto_TYPE_INT64, "", opt, nil),
		field("whose", 2, descriptorpb.FieldDescriptorProto_TYPE_ENUM, ".lifeholder.common.v1.ListScope", opt, nil),
	}}
	mopts := &descriptorpb.MethodOptions{IdempotencyLevel: descriptorpb.MethodOptions_NO_SIDE_EFFECTS.Enum()}
	proto.SetExtension(mopts, agentv1.E_Tool, &agentv1.Tool{Name: "demo_find", Kind: agentv1.ToolKind_TOOL_KIND_READ, Risk: agentv1.Risk_RISK_R,
		ReadOnly: true, Surfaces: []agentv1.Surface{agentv1.Surface_SURFACE_MCP}, Scopes: []string{"records:read"},
		UntrustedSources: []agentv1.Source{agentv1.Source_SOURCE_NONE}})
	f := &descriptorpb.FileDescriptorProto{
		Name: proto.String("lifeholder/demo/v1/demo.proto"), Package: proto.String("lifeholder.demo.v1"), Syntax: proto.String("proto3"),
		Dependency: []string{"buf/validate/validate.proto", "google/protobuf/timestamp.proto", "lifeholder/agent/v1/options.proto",
			"lifeholder/common/v1/scope.proto", "lifeholder/common/v1/rules.proto"},
		Options:     &descriptorpb.FileOptions{GoPackage: proto.String(module + "/gen/go/lifeholder/demo/v1;demov1")},
		MessageType: []*descriptorpb.DescriptorProto{req, resp},
		Service: []*descriptorpb.ServiceDescriptorProto{{Name: proto.String("DemoAgentService"), Method: []*descriptorpb.MethodDescriptorProto{{
			Name: proto.String("Find"), InputType: proto.String(".lifeholder.demo.v1.DemoAgentServiceFindRequest"),
			OutputType: proto.String(".lifeholder.demo.v1.DemoAgentServiceFindResponse"), Options: mopts}}}},
	}
	setComment(f, " Finds demo records.\n", pathService, 0, pathMethod, 0)
	setComment(f, " what to look for\n", pathMessage, 0, pathField, 0)
	return f
}

func TestSchemas(t *testing.T) {
	resp, err := run(t, demoFile(t), tasksWithComments(t))
	if err != nil {
		t.Fatal(err)
	}
	var content string
	for _, f := range resp.GetFile() {
		if f.GetName() == "lifeholder/demo/v1/demo.lhtools.go" {
			content = f.GetContent()
		}
	}
	schema := func(key string) map[string]any {
		_, rest, ok := strings.Cut(content, key+": `")
		raw, _, ok2 := strings.Cut(rest, "`")
		if !ok || !ok2 {
			t.Fatalf("no %s in\n%s", key, content)
		}
		var m map[string]any
		if err := json.Unmarshal([]byte(raw), &m); err != nil {
			t.Fatal(err)
		}
		return m
	}
	want := `{"additionalProperties":false,"properties":{` +
		`"day":{"format":"date","type":"string"},` +
		`"id":{"format":"uuid","type":"string"},` +
		`"job_id":{"type":"integer"},` +
		`"labels":{"additionalProperties":{"type":"string"},"type":["null","object"]},` +
		`"page_size":{"maximum":200,"minimum":0,"type":"integer"},` +
		`"query":{"description":"what to look for","maxLength":200,"type":"string"},` +
		`"since":{"format":"date-time","type":["null","string"]},` +
		`"tags":{"items":{"maxLength":20,"type":"string"},"maxItems":5,"type":["null","array"]},` +
		`"whose":{"enum":["mine","household"],"type":"string"}},` +
		`"required":["query"],"type":"object"}`
	if got, _ := json.Marshal(schema("InputSchema")); string(got) != want {
		t.Errorf("input schema\n got %s\nwant %s", got, want)
	}
	wantOut := `{"properties":{"total":{"type":"string"},"whose":{"enum":["","mine","household","all"],"type":"string"}},"type":"object"}`
	if got, _ := json.Marshal(schema("OutputSchema")); string(got) != wantOut {
		t.Errorf("output schema\n got %s\nwant %s", got, wantOut)
	}
}

// The taint declaration and the autonomy ceiling hold for the core's tools too (ADR 0001 §7, §9).
func TestTaintAndAutonomyRules(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(o *agentv1.Tool)
		want   string
	}{
		{"no declaration", func(o *agentv1.Tool) { o.UntrustedSources = nil }, "declare what the result can carry"},
		{"unspecified source", func(o *agentv1.Tool) { o.UntrustedSources = []agentv1.Source{agentv1.Source_SOURCE_UNSPECIFIED} }, "unspecified or repeated"},
		{"repeated source", func(o *agentv1.Tool) {
			o.UntrustedSources = []agentv1.Source{agentv1.Source_SOURCE_SCAN, agentv1.Source_SOURCE_SCAN}
		}, "unspecified or repeated"},
		{"none with a source", func(o *agentv1.Tool) {
			o.UntrustedSources = []agentv1.Source{agentv1.Source_SOURCE_NONE, agentv1.Source_SOURCE_SCAN}
		}, "SOURCE_NONE stands alone"},
		{"none with mail", func(o *agentv1.Tool) {
			o.UntrustedSources, o.ReadsMail = []agentv1.Source{agentv1.Source_SOURCE_NONE}, true
		}, "SOURCE_NONE stands alone"},
		{"C3 applied by the agent", func(o *agentv1.Tool) { o.Risk = agentv1.Risk_RISK_C3 }, "C2 or higher"},
		{"C2 applied by the agent", func(o *agentv1.Tool) { o.Risk = agentv1.Risk_RISK_C2 }, "C2 or higher"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := tasksWithComments(t)
			o := methodOpt(f, 1) // plan_task_update: C1, MODE_AGENT_APPLY
			tc.change(o)
			if _, err := run(t, f); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want %q", err, tc.want)
			}
		})
	}
	// Mail alone is a declaration (a parcel list read from mail), and C3 in the app is fine.
	f := tasksWithComments(t)
	o := methodOpt(f, 0)
	o.UntrustedSources, o.ReadsMail = nil, true
	p := methodOpt(f, 1)
	p.Risk, p.DefaultMode = agentv1.Risk_RISK_C3, agentv1.Mode_MODE_HUMAN_IN_APP
	if _, err := run(t, f); err != nil {
		t.Fatal(err)
	}
}

// Every source the generator writes is one the server knows (agenttools.Source*).
func TestSourceNames(t *testing.T) {
	known := []string{agenttools.SourceMail, agenttools.SourceScan, agenttools.SourceStatement, agenttools.SourceWeb, agenttools.SourceUser}
	for n := range agentv1.Source_name {
		s := agentv1.Source(n)
		if s == agentv1.Source_SOURCE_UNSPECIFIED || s == agentv1.Source_SOURCE_NONE {
			continue
		}
		if !slices.Contains(known, sourceName(s)) {
			t.Errorf("%v is %q, not one of %v", s, sourceName(s), known)
		}
	}
}

// exampleFile is the tasks file as a plugin "example" would have it: package lifeholder.example.v1
// under the plugin's own go_package prefix, its tools named example_*.
func exampleFile(t *testing.T) *descriptorpb.FileDescriptorProto {
	t.Helper()
	b, err := prototext.Marshal(tasksWithComments(t))
	if err != nil {
		t.Fatal(err)
	}
	s := strings.NewReplacer("lifeholder.tasks.v1", "lifeholder.example.v1", "lifeholder/tasks/v1", "lifeholder/example/v1",
		"tasksv1", "examplev1",
		"TasksAgentService", "ExampleAgentService", "tasks_agent", "example_agent", `"tasks.update"`, `"example.update"`, `"list_tasks"`, `"example_list"`, `"plan_task_update"`, `"example_plan"`).Replace(string(b))
	s = strings.ReplaceAll(s, module+"/gen/go/lifeholder/example/v1", module+"/plugins/example/gen/go/lifeholder/example/v1")
	f := &descriptorpb.FileDescriptorProto{}
	if err := prototext.Unmarshal([]byte(s), f); err != nil {
		t.Fatal(err)
	}
	for i := range f.GetService()[0].GetMethod() {
		methodOpt(f, i).Frozen = false // only the core's tools of today are
	}
	return f
}

// manifest writes a lifeholder.unit.yaml of unit example with the capabilities caps.
func manifest(t *testing.T, caps ...string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "lifeholder.unit.yaml")
	body := "id: example\nkind: plugin\ncapabilities: [" + strings.Join(append([]string{"rpc"}, caps...), ", ") + "]\n"
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

// pluginParam is a plugin's opt list (its buf.gen.yaml).
func pluginParam(manifestPath string) string {
	return "paths=source_relative,agenttools_import=" + module + "/sdk/agenttools,registry_package=" + module + "/plugins/example/gen/go/lhtools,manifest=" +
		manifestPath
}

// A plugin's registry (ADR 0001 §9): its own tools only, under its output root, over the SDK's
// agenttools; options.proto is an import with the SDK's go_package.
func TestPluginRegistry(t *testing.T) {
	resp, err := runWith(t, pluginParam(manifest(t)), exampleFile(t))
	if err != nil {
		t.Fatal(err)
	}
	files := map[string]string{}
	for _, f := range resp.GetFile() {
		files[f.GetName()] = f.GetContent()
	}
	if len(files) != 2 {
		t.Errorf("files %v, want the example's tools and its registry", slices.Sorted(maps.Keys(files)))
	}
	tools, reg := files["lifeholder/example/v1/example_agent.lhtools.go"], files["lhtools/registry.lhtools.go"]
	for _, want := range []string{`"` + module + `/sdk/agenttools"`, "func ExampleAgentServiceTools(c ExampleAgentServiceToolClient)"} {
		if !strings.Contains(tools, want) {
			t.Errorf("tools file lacks %q:\n%s", want, tools)
		}
	}
	for _, want := range []string{"package lhtools", `"` + module + `/sdk/agenttools"`, ` "` + module + `/sdk/gen/go/lifeholder/agent/v1"`, `"example.update": {Risk: `,
		`examplev1connect "` + module + `/plugins/example/gen/go/lifeholder/example/v1/examplev1connect"`,
		`"/lifeholder.example.v1.ExampleAgentService/ListTasks": {"records:read"}`, `"example_plan": {Untrusted: []string{"statement"}}`} {
		if !strings.Contains(spaced(reg), want) {
			t.Errorf("registry lacks %q:\n%s", want, reg)
		}
	}
	if strings.Contains(reg, module+"/internal/") || strings.Contains(reg, "tasks") {
		t.Errorf("a plugin's registry names the core:\n%s", reg)
	}
}

// The rules of a unit's registry (ADR 0001 §7) on top of the core's.
func TestPluginRules(t *testing.T) {
	plain := manifest(t)
	for _, tc := range []struct {
		name     string
		change   func(o *agentv1.Tool)
		manifest string
		want     string
	}{
		{"without a declaration", func(o *agentv1.Tool) { o.UntrustedSources = nil }, plain, "declare what the result can carry"},
		{"unknown scope", func(o *agentv1.Tool) { o.Scopes = []string{"records:plan", "finance:write"} }, plain, "unknown scope"},
		{"C3 agent_apply default", func(o *agentv1.Tool) { o.Risk = agentv1.Risk_RISK_C3 }, plain, "C2 or higher"},
		{"unprefixed name", func(o *agentv1.Tool) { o.Name = "plan_example" }, plain, "is named example_<name>"},
		{"frozen", func(o *agentv1.Tool) { o.Frozen = true }, plain, "frozen"},
		{"another unit's action kind", func(o *agentv1.Tool) { o.ActionKind = "tasks.update" }, plain, "action kind of unit example"},
		{"reads mail without the capability", func(o *agentv1.Tool) { o.ReadsMail = true }, plain, `"mail" capability`},
		{"mail scope without the capability", func(o *agentv1.Tool) {
			o.Scopes, o.DefaultMode = []string{"records:plan", "mail:read:self"}, agentv1.Mode_MODE_HUMAN_IN_APP
		}, plain, `"mail" capability`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := exampleFile(t)
			tc.change(methodOpt(f, 1))
			if _, err := runWith(t, pluginParam(tc.manifest), f); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want %q", err, tc.want)
			}
		})
	}
	t.Run("mail with the capability", func(t *testing.T) {
		f := exampleFile(t)
		o := methodOpt(f, 1)
		o.ReadsMail, o.Scopes, o.DefaultMode = true, []string{"records:plan", "mail:read:self"}, agentv1.Mode_MODE_HUMAN_IN_APP
		if _, err := runWith(t, pluginParam(manifest(t, "mail")), f); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("another unit's package", func(t *testing.T) {
		if _, err := runWith(t, pluginParam(plain), tasksWithComments(t)); err == nil || !strings.Contains(err.Error(), "lives in package lifeholder.example.*") {
			t.Fatalf("err = %v", err)
		}
	})
	for _, tc := range []struct{ name, param, want string }{
		{"registry without a manifest", "paths=source_relative,registry_package=" + module + "/plugins/example/gen/go/lhtools", "needs manifest="},
		{"registry outside the output root", "paths=source_relative,registry_package=" + module + "/elsewhere/lhtools,manifest=" + plain, "not under the output root"},
		{"paths=import without a registry_package", "paths=import,manifest=" + plain, "needs registry_package="},
		{"bad manifest id", "paths=source_relative,manifest=" + badManifest(t), "must match"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := runWith(t, tc.param, exampleFile(t)); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want %q", err, tc.want)
			}
		})
	}
}

func badManifest(t *testing.T) string {
	p := filepath.Join(t.TempDir(), "lifeholder.unit.yaml")
	if err := os.WriteFile(p, []byte("id: Example-1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

// With paths=import the generated names are import paths, and the registry goes to registry_package.
func TestPluginRegistryPathsImport(t *testing.T) {
	param := strings.Replace(pluginParam(manifest(t)), "paths=source_relative", "paths=import", 1)
	resp, err := runWith(t, param, exampleFile(t))
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, f := range resp.GetFile() {
		names = append(names, f.GetName())
	}
	for _, want := range []string{module + "/plugins/example/gen/go/lifeholder/example/v1/example_agent.lhtools.go",
		module + "/plugins/example/gen/go/lhtools/registry.lhtools.go"} {
		if !slices.Contains(names, want) {
			t.Errorf("files %v lack %s", names, want)
		}
	}
}
