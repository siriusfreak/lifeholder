//go:build lhcodemodtagged

package i18nfix

// taggedUse builds only with the tag lhcodemodtagged: lhcodemod i18n without it must keep tagged.
func taggedUse() string { return tagged("ru", "а", "b") }
