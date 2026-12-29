package share

import "github.com/siriusfreak/lifeholder/sdk/module"

// The capabilities the platform collects from this module (ADR 0002 §1, sdk/module).

var _ module.PublicRouter = (*Module)(nil) // PublicRoutes
