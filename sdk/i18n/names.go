package i18n

// names is the core interface catalogue: the name of every locale with server texts, in each locale
// (the language pickers). Together with the units' interface catalogues it decides which locales a
// build offers (Registry.Locales): en, ru and, since I4, de (its texts are the units' overlays,
// locales/de.yaml) are complete here.
var names = Register("i18n", Messages{
	"locale.en": {EN: "English", RU: "Английский", DE: "Englisch"},
	"locale.ru": {EN: "Russian", RU: "Русский", DE: "Russisch"},
	"locale.de": {EN: "German", RU: "Немецкий", DE: "Deutsch"},
})

// Name is the name of the locale l in the locale in, l itself when the catalogue has none.
func Name(l, in Locale) string {
	if _, ok := names.Text("locale." + string(l)); !ok {
		return string(l)
	}
	return names.For(in).T("locale."+string(l), nil)
}
