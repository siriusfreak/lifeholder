package finance

// csvProfiles are the installed statement profiles' importers, in the order Pick tries them.
func csvProfiles() Importers { return installedCatalog().profiles }
