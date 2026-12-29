package documents

import (
	"testing"

	"github.com/siriusfreak/lifeholder/sdk/jobs"
	"github.com/siriusfreak/lifeholder/sdk/module"
)

func TestLoadConfig(t *testing.T) {
	tests := []struct {
		name    string
		env     map[string]string
		want    Config
		wantErr bool
	}{
		{"defaults", nil, Config{MaxUploadBytes: DefaultMaxUploadBytes, LLMFallbackEnabled: true}, false},
		{"set", map[string]string{"DOCUMENTS_MAX_UPLOAD_MB": "10", "DOCUMENTS_LLM_FALLBACK": "false"}, Config{MaxUploadBytes: 10 << 20}, false},
		{"zero", map[string]string{"DOCUMENTS_MAX_UPLOAD_MB": "0"}, Config{}, true},
		{"huge", map[string]string{"DOCUMENTS_MAX_UPLOAD_MB": "501"}, Config{}, true},
		{"bad bool", map[string]string{"DOCUMENTS_LLM_FALLBACK": "maybe"}, Config{}, true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := LoadConfig(func(k string) string { return tc.env[k] })
			if (err != nil) != tc.wantErr || got != tc.want {
				t.Fatalf("got %+v %v", got, err)
			}
		})
	}
}

func TestModuleContributions(t *testing.T) {
	m := NewModule(Config{}, Deps{Logger: discard})
	set, err := module.NewSet(m)
	if err != nil {
		t.Fatal(err)
	}
	cat, err := set.EventCatalog()
	if err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{KindCreated, KindUpdated, KindDeleted, KindExtracted, KindExtractionFailed} {
		if _, ok := cat.Lookup(k); !ok {
			t.Errorf("kind %s not declared", k)
		}
	}
	c := jobs.NewCollector()
	if err := set.RegisterJobs(c); err != nil {
		t.Fatal(err)
	}
	if err := set.RegisterJobs(c); err == nil {
		t.Error("registering the extract worker twice must fail")
	}
	if ch, err := set.Chunkers(); err != nil || ch[SubjectKind] == nil {
		t.Errorf("chunkers = %v %v", ch, err)
	}
	if r, err := set.RefRegistry(); err != nil || len(r.Kinds()) != 1 {
		t.Errorf("resolvers = %v %v", r, err)
	}
	if m.Service().MaxUploadBytes() != DefaultMaxUploadBytes {
		t.Error("default upload limit not applied")
	}
}
