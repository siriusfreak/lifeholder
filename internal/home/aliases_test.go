package home

import (
	"strings"
	"testing"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"

	budgetv1 "github.com/siriusfreak/lifeholder/gen/go/lifeholder/budget/v1"
	tasksv1 "github.com/siriusfreak/lifeholder/gen/go/lifeholder/tasks/v1"
	taxv1 "github.com/siriusfreak/lifeholder/gen/go/lifeholder/tax/v1"
	actionsv1 "github.com/siriusfreak/lifeholder/sdk/gen/go/lifeholder/actions/v1"
	"github.com/siriusfreak/lifeholder/sdk/protoconv"
	"github.com/siriusfreak/lifeholder/sdk/rpc"
)

// The household API's names for households of any size (ADR 0008 §7) next to the two-member names
// of the previous releases, in the packages Home reads across. A client sends either name and the
// server gets the same request; answers still write the old names (the old name is declared first)
// and the modules still see their old short names, so nothing changes for a client or a module
// until the order flips in a later release.

// aliasCase is one renamed enum value as a JSON request carries it.
type aliasCase struct {
	name     string
	msg      func() proto.Message
	field    string // proto field name, as the API's codec writes it
	old, new string // JSON enum names
	short    string // the short name the REST API and the module read (protoconv.Short)
}

var aliasCases = []aliasCase{
	{"actions Whose", func() proto.Message { return &actionsv1.ListDecisionsRequest{} }, "whose",
		"WHOSE_SPOUSE", "WHOSE_OTHERS", "spouse"},
	{"tasks Assignee", func() proto.Message { return &tasksv1.CreateTaskRequest{} }, "assignee",
		"ASSIGNEE_PARTNER", "ASSIGNEE_OTHER", "partner"},
	{"tasks Rotation", func() proto.Message { return &tasksv1.CreateTaskRequest{} }, "rotation",
		"ROTATION_ALTERNATE", "ROTATION_ROUND_ROBIN", "alternate"},
	{"tasks AssignTo", func() proto.Message { return &tasksv1.UpdateTaskRequest{} }, "assignee",
		"ASSIGN_TO_PARTNER", "ASSIGN_TO_MEMBER", "partner"},
	{"budget Person", func() proto.Message { return &budgetv1.SaveBudgetSettingsRequest{} }, "payday_person",
		"PERSON_PARTNER", "PERSON_OTHER", "partner"},
	{"tax TaxPersonRole", func() proto.Message { return &taxv1.TaxPerson{} }, "role",
		"TAX_PERSON_ROLE_SPOUSE", "TAX_PERSON_ROLE_PARTNER", "spouse"},
}

func TestRenamedEnumNamesParseAlike(t *testing.T) {
	codec := rpc.Codec()
	for _, tc := range aliasCases {
		t.Run(tc.name, func(t *testing.T) {
			parse := func(name string) proto.Message {
				t.Helper()
				m := tc.msg()
				if err := codec.UnmarshalOptions.Unmarshal([]byte(`{"`+tc.field+`":"`+name+`"}`), m); err != nil {
					t.Fatalf("%s: %v", name, err)
				}
				return m
			}
			old, renamed := parse(tc.old), parse(tc.new)
			if !proto.Equal(old, renamed) {
				t.Fatalf("%s and %s parse differently: %v / %v", tc.old, tc.new, old, renamed)
			}
			fd := old.ProtoReflect().Descriptor().Fields().ByName(protoreflect.Name(tc.field))
			v := old.ProtoReflect().Get(fd).Enum()
			if v == 0 {
				t.Fatalf("%s parsed as the zero value", tc.old)
			}
			// The answer and the module's short name stay the previous release's.
			out, err := codec.MarshalOptions.Marshal(renamed)
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(string(out), `"`+tc.old+`"`) {
				t.Errorf("%s writes %s, want the old name %s", tc.new, out, tc.old)
			}
			if got := protoconv.ShortName(fd.Enum().Values().ByNumber(v)); got != tc.short {
				t.Errorf("short name of %s = %q, want %q", tc.new, got, tc.short)
			}
			// Both names are values of the same number.
			if a, b := fd.Enum().Values().ByName(protoreflect.Name(tc.old)), fd.Enum().Values().ByName(protoreflect.Name(tc.new)); a == nil ||
				b == nil || a.Number() != b.Number() {
				t.Errorf("%s and %s are not aliases: %v %v", tc.old, tc.new, a, b)
			}
		})
	}
}
