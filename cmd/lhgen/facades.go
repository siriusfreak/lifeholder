package main

// facades is the part of the SDK (ADR 0001 §8) that is still type aliases of the core's own
// packages, so the composition root accepts its values as they are. Since the flip (roadmap F10)
// the platform's code lives in sdk/ itself (sdk/plugin, sdk/host, sdk/db, ...: no facade); what
// stays here are the published ports (§8: identity, fx, finance, tasks, documents, mail readers,
// shipments, calendar, the agent's web search, and the extension points of export, notify,
// finance's statement formats and lump debits, and invest's brokers), which take the module's port
// package and, where an adapter of today needs it, a named part of the module's kit, until those
// move into sdk/ports too. German-shaped ports (payroll, invest's capital tax) stay unpublished
// until they are generic. The compat entries go the other way: internal/platform/<name> as an
// alias of the moved package, for code outside this module that has not moved yet.
var facades = []facade{
	// --- deprecated aliases of moved packages (the distribution's overlay tests import them) ---
	compat("scope"),
	compat("plugin"),
	compat("events"),
	compat("dbtest"),
	compat("clock"),
	// --- the modules' aliases of the ports that moved into sdk/ports (roadmap F10b) ---
	modulePort("identity"),
	modulePort("fx"),
	modulePort("finance"),
	modulePort("tasks"),
	modulePort("mail"),
	modulePort("drive"),
	modulePort("shipments"),
	modulePort("calendar"),
	// --- the modules' aliases of the kit that moved into sdk/ports (roadmap F10b) ---
	moduleKit("calendar", "APISession", "APISessionCredentials", "Berlin", "Client", "ClientFactory", "Date", "DayOf", "ErrBadFile", "ErrInvalid", "ErrNeedsReauth", "ErrNotConnected", "ErrSourceOff", "ErrSyncTokenExpired", "Event", "EventsLink", "EventsPage", "FileImport", "HiBobBadResponse", "HiBobBlocked", "HiBobError", "HiBobKind", "HiBobNoPolicies", "HiBobPolicyKey", "HiBobRef", "HiBobSessionExpired", "HiBobThrottled", "HiBobTimeout", "HiBobTooLarge", "HiBobUnreachable", "IsHalfDayPortion", "Kind", "KindBusinessTrip", "KindHoliday", "KindHomeOffice", "KindOff", "KindOffice", "KindSick", "KindVacation", "KindWeekend", "Leave", "NewEvent", "ParseExport", "ParseICS", "SessionEnv", "SessionReader", "SetDaySource", "SetEvidenceSource", "Source", "SourceHiBob", "SplitHalfDays", "TimeOffCredentials", "TimeOffSession", "TimeOffSource", "TimeOffSync"),
	moduleKit("shipments", "Adapter", "AdapterEnv", "AdapterFactory", "AdapterService", "AllCarriers", "AmazonLogistics", "Carrier", "CarrierID", "DHL", "DPD", "DetectsNumber", "DeutschePost", "ErrUnknownNumber", "Event", "FedEx", "GLS", "Gate", "GateBackoff", "GateConfig", "GateDisabled", "GateEnabled", "GateNotConfigured", "GateState", "GateUnused", "Hermes", "MaxCarrierBody", "NewGate", "NormalizeNumber", "OtherCarrier", "ParseCarrierTime", "ParseJSON", "ReadJSON", "Status", "StatusCode", "StatusDelivered", "StatusException", "StatusExpired", "StatusFromEvents", "StatusInTransit", "StatusOutForDelivery", "StatusPending", "StatusReadyForPickup", "StatusReturned", "UPS", "UnavailableError", "UntilRestart", "UseNumberDetector", "UseTrackingLinks", "WordingCode"),
	moduleKitOf("agent", "agent", "RegisterWebSearch", "RegisteredWebSearch", "WebSearchHit", "WebSearchProvider", "WebSearchRequest", "WebSearcher"),
	moduleKitOf("export", "export", "ColType", "Column", "DefaultLang", "L", "Part", "PresetTaxAdvisor", "Query", "Row", "Rows", "Sink", "Skipped", "Source", "Summaries", "Summary", "TableSpec", "TypeBool", "TypeDate", "TypeDateTime", "TypeID", "TypeInt", "TypeList", "TypeMoney", "TypeNumber", "TypeText"),
	moduleKitOf("notify", "notify", "ChannelDriver", "ChannelKind", "DefaultNtfyServer", "Deliver", "ErrHostNotAllowed", "ErrInvalid", "Hosts", "Message", "NewHosts", "NoRedirects", "Reason", "ReasonDigest", "ReasonDue", "ReasonDueToday", "ReasonEvent", "ReasonTest", "SendError", "SetChannelKind", "Sign", "Target"),
	moduleKitOf("mail", "mail/workday", "DatedText", "FindDates", "KnownCity", "LabelledDates", "UseMonthNames", "WorkdayMail", "WorkdayRead", "WorkdayRule"),
	moduleKitOf("invest", "invest", "AllEventKinds", "AllocTransfer", "AllocVest", "Batch", "Broker", "BrokerEquatePlus", "BrokerIBKR", "BrokerOther", "BrokerSource", "BrokerTradeRepublic", "DateDMY", "DateMDY", "EquatePlusAllocations", "EquatePlusBatch", "EquatePlusFile", "EquatePlusOptions", "EquatePlusOrder", "EquatePlusRow", "EquatePlusTransfer", "ErrBadFile", "ErrBaseCurrency", "ErrBrokerOff", "ErrFlexPending", "ErrInvalid", "ErrMissingFX", "EventKind", "FeedReader", "FlexAccountStats", "FlexError", "FlexEvent", "FlexFetcher", "FlexRange", "FlexReport", "FlexStatement", "FlexStats", "HeldPosition", "HoldingSnapshot", "InstrumentBond", "InstrumentETF", "InstrumentFund", "InstrumentInfo", "InstrumentKind", "InstrumentOther", "InstrumentStock", "KindBuy", "KindCorporateAction", "KindDeposit", "KindDividend", "KindFee", "KindInterest", "KindSell", "KindTax", "KindTransferIn", "KindTransferOut", "KindVorabpauschale", "KindWithdrawal", "KindWithholding", "MaxFlexRangeDays", "MergeFlexStatements", "NewEvent", "NewPrice", "OrderDelivery", "OrderPurchase", "OrderSell", "OrderSellToCover", "OrderTransfer", "PayslipVest", "PlanAllocations", "PlanDividend", "PlanExtraction", "PlanFile", "PlanHistory", "PlanOrders", "PlanPurchase", "PlanReader", "PlanRowKind", "PlanSell", "PlanSellToCover", "PlanTransferOut", "PlanVest", "PlanWithhold", "PurchaseSourcePrefix", "SectionCount", "SellToCoverSourcePrefix", "SetBroker", "SetEventSource", "SetImportSource", "SetPriceSource", "Source", "SourceEquatePlus", "SourceIBKR", "SourceTRCSV", "StatementReader", "UpcomingVest", "ValidISIN", "VestFit", "VestMatcher", "VestSourcePrefix", "WithholdSourcePrefix"),
	moduleKits("finance",
		kitSource("finance/lumpdebits", "LumpAmbiguous", "LumpBooking", "LumpDebit", "LumpDebitBooking", "LumpDebitSplitter", "LumpMatch", "LumpNoExactSum", "LumpNoMails", "LumpNone", "LumpOrder", "LumpShop", "LumpShopBooking", "LumpSingleOrder", "LumpTooMany", "LumpTooManyParts"),
		kitSource("finance/statements", "AccountKind", "AllAccountKinds", "CAMT053", "CSVImporter", "ErrInvalid", "ErrTooLarge", "ErrUnknownFormat", "FileImporter", "Importers", "KindBNPL", "KindCard", "KindChecking", "KindOther", "KindSavings", "KindWallet", "Layouts", "MT940", "MT940In", "NewStatementFormat", "NormalizeIBAN", "RawTransaction", "ReadLayouts", "ReadStatement", "Statement", "StatementFormat", "TxCAMT053", "TxMT940", "TxSource", "UseInstalledMT940", "XLSXImporter")),
	// --- the published ports ---
	port("documents", "Package documents is the documents' published port: the derived-record followers a unit contributes for content derived from documents, transactions and mail (ADR 0001 §7), and evidence links (evidence.go).",
		source{Path: "github.com/siriusfreak/lifeholder/sdk/module", Only: []string{"Derived", "DerivedProvider", "DocumentFollower",
			"TransactionFollower", "MailFollower", "ExtractionFollower"}}),
}

// compat is internal/platform/<name>, the deprecated alias of sdk/<name> after the flip (roadmap
// F10: the internal package becomes the alias, then disappears). No package of this module imports
// one (archtest TestNoMovedPlatformImports); it goes when nothing outside does.
func compat(name string) facade {
	return facade{Dir: "internal/platform/" + name, Stability: "deprecated",
		Doc: "Package " + name + " is the deprecated alias of " + modulePath + "/sdk/" + name + ", where its code moved (roadmap F10).\n\n" +
			"Deprecated: import " + modulePath + "/sdk/" + name + ".",
		From: []source{{Path: modulePath + "/sdk/" + name}}}
}

// modulePort is internal/<m>/port, the alias of sdk/ports/<m> after its declarations moved there
// (roadmap F10b): the module and the core import it as before, and get the SDK's own types.
func modulePort(m string) facade {
	return facade{Dir: "internal/" + m + "/port",
		Doc: "Package port is " + m + "'s alias of " + modulePath + "/sdk/ports/" + m + ", where the port's declarations moved " +
			"(roadmap F10b): the module and the rest of the core import it as before.",
		From: []source{{Path: modulePath + "/sdk/ports/" + m, AllVars: true}}}
}

// moduleKit is the part of internal/<m> that aliases the kit names that moved into sdk/ports/<m>
// (roadmap F10b), a file next to the module's own: the module's code and what imports it (the
// distribution's overlay tests) keep their names.
func moduleKit(m string, names ...string) facade {
	return facade{Dir: "internal/" + m, Embedded: true,
		Doc:  "The names of " + m + "'s kit that moved into " + modulePath + "/sdk/ports/" + m + " (roadmap F10b), for the module and its importers.",
		From: []source{{Path: modulePath + "/sdk/ports/" + m, Only: names, AllVars: true}}}
}

// moduleKitOf is moduleKit for a port package of another name than the module's
// (sdk/ports/finance/statements for internal/finance).
func moduleKitOf(m, port string, names ...string) facade {
	f := moduleKit(m, names...)
	f.Doc = "The names of " + m + "'s kit that moved into " + modulePath + "/sdk/ports/" + port + " (roadmap F10b), for the module and its importers."
	f.From[0].Path = modulePath + "/sdk/ports/" + port
	return f
}

// moduleKits is moduleKit over several ports of one module (finance's statements and lump debits).
func moduleKits(m string, from ...source) facade {
	return facade{Dir: "internal/" + m, Embedded: true,
		Doc:  "The names of " + m + "'s kit that moved into " + modulePath + "/sdk/ports (roadmap F10b), for the module and its importers.",
		From: from}
}

// kitSource is the names of one port that moved (moduleKits).
func kitSource(port string, names ...string) source {
	return source{Path: modulePath + "/sdk/ports/" + port, Only: names, AllVars: true}
}

// kit is the generated part of sdk/ports/<name> whose declarations are still a module's: a file
// next to the port's own, so its comment is no package comment.
func kit(name, doc string, from ...source) facade {
	return facade{Dir: "sdk/ports/" + name, Doc: doc, Embedded: true, From: from}
}

// port is a facade sdk/ports/<name>.
func port(name, doc string, from ...source) facade {
	return facade{Dir: "sdk/ports/" + name, Doc: doc, Stability: "experimental", From: from}
}
