package tax

import (
	"github.com/siriusfreak/lifeholder/internal/taxbescheid"
	"github.com/siriusfreak/lifeholder/internal/taxextras"
	"github.com/siriusfreak/lifeholder/internal/taxinsurance"
	"github.com/siriusfreak/lifeholder/internal/taxpurchases"
	"github.com/siriusfreak/lifeholder/internal/taxtrips"
	"github.com/siriusfreak/lifeholder/internal/taxunterhalt"
	"github.com/siriusfreak/lifeholder/internal/taxworkroom"
)

// withModules wires the real tax modules the core reads through their ports (ARCH §4.3), as main
// does, so the core's tests see the same stores as before the cut (archtest testComposition).
func withModules(s *Service) *Service {
	return s.WithWorkroom(taxworkroom.Store{}).WithNotices(taxbescheid.Store{}).WithUnterhalt(taxunterhalt.Store{}).
		WithTrips(taxtrips.Store{}).WithInsurance(insStore).WithExtras(taxextras.Store{}).
		WithPurchaseRegister(purStore)
}

// insStore is taxinsurance's store, for the tests that write policies directly.
var insStore taxinsurance.Store

// purStore is taxpurchases's store, for the tests that write the register directly.
var purStore taxpurchases.Store
