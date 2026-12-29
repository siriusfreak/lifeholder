package shipments

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/google/uuid"

	shipv1 "github.com/siriusfreak/lifeholder/gen/go/lifeholder/shipments/v1"
	"github.com/siriusfreak/lifeholder/sdk/scope"
	"github.com/siriusfreak/lifeholder/sdk/vocab"
	"github.com/siriusfreak/lifeholder/sdk/vocab/vocabtest"
)

// The carriers the module registers are exactly the ones the closed CHECK listed before F5.
func TestVocabularyIsTodaysCarriers(t *testing.T) {
	m := &Module{}
	reg := vocabtest.Registry(t, vocabtest.Owner("shipments", m))
	var keys []string
	for _, e := range reg.Keys(SetCarrier) {
		keys = append(keys, e.Key)
	}
	want := []string{"amazon_logistics", "deutsche_post", "dhl", "dpd", "fedex", "gls", "hermes", "other", "ups"}
	if !slices.Equal(keys, want) {
		t.Fatalf("carriers = %v, want %v", keys, want)
	}
}

// A carrier a plugin registers is stored (the CHECK is a shape now); one nobody registers is
// refused before the database, with the vocabulary's error.
func TestCarrierWrites(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	vocabtest.CheckShapes(t, f.db, vocabularySets())

	if _, _, err := f.svc.Add(ctx, f.hh.A, AddInput{TrackingNumber: "CD123456789NL", Carrier: "postnl"}); !errors.Is(err, ErrInvalid) ||
		!errors.Is(err, vocab.ErrUnknown) {
		t.Fatalf("unregistered carrier: %v", err)
	}
	reg := vocabtest.Registry(t, vocabtest.Owner("shipments", &Module{}),
		vocab.Declared{Unit: "postnl", Entries: vocab.Values(SetCarrier, "postnl")})
	(&Module{svc: f.svc}).UseVocabulary(reg)
	sh := f.add(t, f.hh.A, AddInput{TrackingNumber: "CD123456789NL", Carrier: "postnl"})
	if sh.Carrier != "postnl" {
		t.Fatalf("carrier = %q", sh.Carrier)
	}
	got, err := f.svc.Get(ctx, f.hh.A, sh.ID)
	if err != nil || got.Carrier != "postnl" {
		t.Fatalf("read back: %+v %v", got.Carrier, err)
	}
	if !slices.Contains(f.svc.KnownCarriers(), CarrierID("postnl")) || f.svc.KnownCarriers()[0] != DHL {
		t.Errorf("KnownCarriers = %v", f.svc.KnownCarriers())
	}
	bad := CarrierID("bpost")
	if _, err := f.svc.Update(ctx, f.hh.A, sh.ID, Patch{Carrier: &bad}); !errors.Is(err, vocab.ErrUnknown) {
		t.Fatalf("update to an unregistered carrier: %v", err)
	}
	dhl := DHL
	if _, err := f.svc.Update(ctx, f.hh.A, sh.ID, Patch{Carrier: &dhl}); err != nil {
		t.Fatal(err)
	}
}

// Answers carry the carrier's key next to the enum: both for a core carrier, only the key for a
// plugin's (the enum has no value for it).
func TestCarrierKeysInAnswers(t *testing.T) {
	s := NewRPCServer(&fakeUseCases{})
	cs := NewCarriers(nil)
	core := s.shipmentToProto(Shipment{Carrier: DHL}, scope.Scope{}, cs)
	plugin := s.shipmentToProto(Shipment{Carrier: "postnl"}, scope.Scope{}, cs)
	if core.GetCarrier() != shipv1.Carrier_CARRIER_DHL || core.GetCarrierKey() != "dhl" {
		t.Errorf("core: %v %q", core.GetCarrier(), core.GetCarrierKey())
	}
	if plugin.GetCarrier() != shipv1.Carrier_CARRIER_UNSPECIFIED || plugin.GetCarrierKey() != "postnl" {
		t.Errorf("plugin: %v %q", plugin.GetCarrier(), plugin.GetCarrierKey())
	}
	resp, err := s.DetectCarrier(scope.With(context.Background(), scope.Scope{UserID: uuid.New(), HouseholdID: uuid.New()}), &shipv1.DetectCarrierRequest{Number: "00340434161094000501"})
	if err != nil || len(resp.GetCarrierKeys()) != len(resp.GetCarriers()) || resp.GetCarrierKeys()[0] != "dhl" {
		t.Errorf("detect: %v %v", resp, err)
	}
}
