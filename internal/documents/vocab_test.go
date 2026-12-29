package documents

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	documentsv1 "github.com/siriusfreak/lifeholder/gen/go/lifeholder/documents/v1"
	"github.com/siriusfreak/lifeholder/sdk/scope"
	"github.com/siriusfreak/lifeholder/sdk/vocab"
	"github.com/siriusfreak/lifeholder/sdk/vocab/vocabtest"
)

// The set holds exactly the sources the closed CHECK listed before F5.
func TestVocabularyIsTodaysSources(t *testing.T) {
	reg := vocabtest.Registry(t, vocabtest.Owner("documents", &Module{}))
	var keys []string
	for _, e := range reg.Keys(SetSource) {
		keys = append(keys, e.Key)
	}
	if !slices.Equal(keys, []string{"broker", "drive", "gmail", "upload"}) {
		t.Fatalf("sources = %v", keys)
	}
}

// A plugin's source is stored on a document and in a scan profile once registered; before that the
// write paths refuse it with the vocabulary's error. The database checks the shape only.
func TestSourceWrites(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	A := f.hh.A
	vocabtest.CheckShapes(t, f.db, vocabularySets())
	pdf := []byte("%PDF-1.4\n% nextcloud\n")
	in := UploadInput{Filename: "scan.pdf", Data: pdf, Source: "nextcloud"}
	if _, _, err := f.svc.Upload(ctx, A, in); !errors.Is(err, vocab.ErrUnknown) || !errors.Is(err, ErrInvalid) {
		t.Fatalf("unregistered source: %v", err)
	}
	profile := DefaultScanProfile()
	profile.Sources = []Source{SourceDrive, "nextcloud"}
	if _, err := f.svc.SaveScanProfile(ctx, A, profile); !errors.Is(err, vocab.ErrUnknown) {
		t.Fatalf("unregistered profile source: %v", err)
	}
	if _, err := f.svc.List(ctx, A, ListFilter{Source: "nextcloud"}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("filter by an unregistered source: %v", err)
	}

	(&Module{svc: f.svc}).UseVocabulary(vocabtest.Registry(t, vocabtest.Owner("documents", &Module{}),
		vocab.Declared{Unit: "nextcloud", Entries: vocab.Values(SetSource, "nextcloud")}))
	d, created, err := f.svc.Upload(ctx, A, in)
	if err != nil || !created || d.Source != "nextcloud" {
		t.Fatalf("upload: %+v %v %v", d.Source, created, err)
	}
	saved, err := f.svc.SaveScanProfile(ctx, A, profile)
	if err != nil || !slices.Equal(saved.Sources, profile.Sources) {
		t.Fatalf("profile: %v %v", saved.Sources, err)
	}
	page, err := f.svc.List(ctx, A, ListFilter{Source: "nextcloud"})
	if err != nil || len(page.Items) != 1 || page.Items[0].ID != d.ID {
		t.Fatalf("list: %+v %v", page.Items, err)
	}
	many := DefaultScanProfile()
	for range maxScanSources + 1 {
		many.Sources = append(many.Sources, SourceUpload)
	}
	if _, err := f.svc.SaveScanProfile(ctx, A, many); !errors.Is(err, ErrInvalid) {
		t.Fatalf("21 sources: %v", err)
	}
	// The profile's CHECK takes up to twenty names of the shape, and only names of it.
	f.db.MustExec(t, A, `UPDATE document_scan_profiles SET sources = '{upload,gmail,drive,broker,nextcloud}' WHERE owner_id = $1`, A.UserID)
	err = f.db.InScope(ctx, A, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE document_scan_profiles SET sources = '{"Next Cloud"}' WHERE owner_id = $1`, A.UserID)
		return err
	})
	if err == nil {
		t.Fatal("a source of the wrong shape was stored")
	}
}

func TestSourceKeysInAnswers(t *testing.T) {
	sc := scope.Scope{UserID: uuid.New(), HouseholdID: uuid.New()}
	core := toProto(Document{Source: SourceDrive, CreatedAt: time.Now()}, sc, time.UTC)
	plugin := toProto(Document{Source: "nextcloud", CreatedAt: time.Now()}, sc, time.UTC)
	if core.GetSource() != documentsv1.Source_SOURCE_DRIVE || core.GetSourceKey() != "drive" {
		t.Errorf("core: %v %q", core.GetSource(), core.GetSourceKey())
	}
	if plugin.GetSource() != documentsv1.Source_SOURCE_UNSPECIFIED || plugin.GetSourceKey() != "nextcloud" {
		t.Errorf("plugin: %v %q", plugin.GetSource(), plugin.GetSourceKey())
	}
	p := profileToProto(ScanProfile{Sources: []Source{SourceGmail, "nextcloud"}})
	if !slices.Equal(p.GetSourceKeys(), []string{"gmail", "nextcloud"}) || len(p.GetSources()) != 2 {
		t.Errorf("profile: %v %v", p.GetSources(), p.GetSourceKeys())
	}
}
