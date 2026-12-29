package export

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"

	"github.com/siriusfreak/lifeholder/sdk/scope"
)

var updateMembersGolden = flag.Bool("update-members-golden", false, "rewrite testdata/members.golden.json")

// rowsOf is a source whose bookings table has one shared row of every member, in member order, and a
// person column labelled through MemberLabel (as the root's tax items are).
type rowsOf struct{ owners []uuid.UUID }

func (rowsOf) Name() string { return "finance" }

func (r rowsOf) Export(_ context.Context, _ scope.Scope, _ Query, out Sink) error {
	rows, err := out.Table(TableSpec{Name: "finance/bookings", Title: L{RU: "Списания", EN: "Bookings", DE: "Buchungen"},
		Columns: []Column{
			{Key: "amount", Type: TypeMoney, Label: L{DE: "Betrag", EN: "Amount", RU: "Сумма"}},
			{Key: "person", Type: TypeText, Label: L{DE: "Person", EN: "Person", RU: "Человек"}},
		}})
	if err != nil {
		return err
	}
	for i, o := range r.owners {
		if err := rows.Add(Row{OwnerID: o, Shared: true, Values: []any{decimal.NewFromInt(int64(i + 1)),
			MemberLabel(out, o)}}); err != nil {
			return err
		}
	}
	return nil
}

// The export golden (ADR 0008 §6): for households of one, two and three members (two of them named
// alike, one without a name yet), the members manifest, the owner and person columns of every member's
// row and the README's owner line, in the archive of the first member.
func TestArchiveMembersGolden(t *testing.T) {
	ids := []uuid.UUID{
		uuid.MustParse("00000000-0000-0000-0000-0000000000a1"),
		uuid.MustParse("00000000-0000-0000-0000-0000000000b2"),
		uuid.MustParse("00000000-0000-0000-0000-0000000000c3"),
		uuid.MustParse("00000000-0000-0000-0000-0000000000d4"),
	}
	households := []struct {
		name    string
		members []member
	}{
		{"one", []member{{ids[0], "Anna"}}},
		{"two", []member{{ids[0], "Anna"}, {ids[1], "Boris"}}},
		{"three", []member{{ids[0], "Anna"}, {ids[1], "Boris"}, {ids[2], "Clara"}}},
		{"four, two alike, one nameless", []member{{ids[0], "Anna"}, {ids[1], "Boris"}, {ids[2], "boris"}, {ids[3], ""}}},
	}
	type view struct {
		Household string           `json:"household"`
		Members   []ManifestMember `json:"members"`
		Partner   string           `json:"partner"`
		Owners    []string         `json:"owners"`
		Persons   []string         `json:"persons"`
		Readme    []string         `json:"readme_owner_lines"`
	}
	var got []view
	for _, h := range households {
		var owners []uuid.UUID
		for _, m := range h.members {
			owners = append(owners, m.id)
		}
		var buf bytes.Buffer
		run := Run{Preset: PresetFull, Lang: "en", IncludeHousehold: true}
		b := newBuilder(context.Background(), &buf, run, Query{Preset: PresetFull, Household: true, Lang: "en", Now: now},
			newPeople(ids[0], h.members), t.TempDir())
		if err := b.source(scMe, rowsOf{owners: owners}); err != nil {
			t.Fatal(err)
		}
		if err := b.finish(); err != nil {
			t.Fatal(err)
		}
		a, err := ReadArchive(bytes.NewReader(buf.Bytes()), int64(buf.Len()))
		if err != nil {
			t.Fatal(err)
		}
		v := view{Household: h.name, Members: a.Manifest.Members, Partner: a.Manifest.Partner}
		for _, r := range a.Tables["finance/bookings"] {
			v.Owners = append(v.Owners, r["owner"].(string))
			v.Persons = append(v.Persons, r["person"].(string))
		}
		for _, lang := range Langs {
			for line := range strings.SplitSeq(zipFile(t, buf.Bytes(), "README."+lang+".md"), "\n") {
				if strings.Contains(line, "`owner`") {
					v.Readme = append(v.Readme, lang+": "+line)
				}
			}
		}
		got = append(got, v)
	}
	raw, err := json.MarshalIndent(got, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	raw = append(raw, '\n')
	path := filepath.Join("testdata", "members.golden.json")
	if *updateMembersGolden {
		if err := os.MkdirAll("testdata", 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, raw, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("%v (go test ./internal/export -run TestArchiveMembersGolden -update-members-golden)", err)
	}
	if !bytes.Equal(raw, want) {
		t.Errorf("members golden differs (go test ./internal/export -run TestArchiveMembersGolden -update-members-golden):\n%s", raw)
	}
}

// A source that is no archive asks MemberLabel all the same.
func TestMemberLabelOutsideAnArchive(t *testing.T) {
	if got := MemberLabel(nil, uuid.New()); got != "member" {
		t.Errorf("MemberLabel(nil) = %q", got)
	}
	p := newPeople(me, []member{{me, "Anna"}})
	if p.owner(uuid.New()) != "member" || p.owner(me) != OwnerMe {
		t.Errorf("owner of a stranger or me: %q %q", p.owner(uuid.New()), p.owner(me))
	}
}
