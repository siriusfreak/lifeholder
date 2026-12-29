package finance

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"

	finport "github.com/siriusfreak/lifeholder/internal/finance/port"
	"github.com/siriusfreak/lifeholder/sdk/catalog"
)

// TaxTag marks which part of the income tax return a transaction may feed. It is orthogonal to the
// category: a category carries a default tag, a rule or the user may set another.
type TaxTag string

// Tax tags (research banks.md §4, tax module rules).
const (
	TagWerbungskosten   TaxTag = "werbungskosten"   // Anlage N
	TagVorsorge         TaxTag = "vorsorge"         // Anlage Vorsorgeaufwand
	TagSpende           TaxTag = "spende"           // Sonderausgaben
	TagKirchensteuer    TaxTag = "kirchensteuer"    // Sonderausgaben
	TagKinderbetreuung  TaxTag = "kinderbetreuung"  // Anlage Kind
	TagHaushaltsnah35a  TaxTag = "haushaltsnah_35a" // §35a Abs. 2 haushaltsnahe Dienstleistungen
	TagHandwerker35a    TaxTag = "handwerker_35a"   // §35a Abs. 3 Handwerkerleistungen
	TagKrankheitskosten TaxTag = "krankheitskosten" // außergewöhnliche Belastungen
	TagKapital          TaxTag = "kapital"          // Anlage KAP
)

// AllTaxTags lists every tag, in display order.
var AllTaxTags = []TaxTag{TagWerbungskosten, TagVorsorge, TagSpende, TagKirchensteuer, TagKinderbetreuung,
	TagHaushaltsnah35a, TagHandwerker35a, TagKrankheitskosten, TagKapital}

// Valid reports whether t is one of the module's own tags (a pack's are in the vocabulary: knownTaxTag).
func (t TaxTag) Valid() bool {
	for _, x := range AllTaxTags {
		if t == x {
			return true
		}
	}
	return false
}

// CategoryKind separates spending from income and from money moving between own accounts.
type CategoryKind string

// Category kinds.
const (
	KindExpense  CategoryKind = "expense"
	KindIncome   CategoryKind = "income"
	KindTransfer CategoryKind = "transfer"
)

// Category is one node of the two-level household taxonomy. Keys are stable identifiers ("housing"
// or "housing.rent"). The tree, its English and Russian names are the core's (coreCategories); the
// country pack names each category in its legal language (DE: the German name, for both UI
// languages' tooltips and the LLM prompt; the English name without a pack) and gives the default
// tax tag (finance/port.CategoriesKind).
type Category struct {
	Key    string
	Parent string
	Kind   CategoryKind
	DE     string
	RU     string
	EN     string
	TaxTag TaxTag
}

// Top returns the top-level key of a category key.
func Top(key string) string {
	top, _, _ := strings.Cut(key, ".")
	return top
}

// c builds a category of the tree with its names and tag (the stories run adds its categories so).
func c(key string, kind CategoryKind, de, ru, en string, tag TaxTag) Category {
	parent := ""
	if top := Top(key); top != key {
		parent = top
	}
	return Category{Key: key, Parent: parent, Kind: kind, DE: de, RU: ru, EN: en, TaxTag: tag}
}

// core is a category of the core tree: its Russian and English names, the English one as its label
// until a pack names it.
func core(key string, kind CategoryKind, ru, en string) Category { return c(key, kind, en, ru, en, "") }

const (
	ex = KindExpense
	in = KindIncome
)

// Categories is the household category tree as the installation reads it (parents before
// children): the core tree (with the categories the stories run adds, stories.go) labelled and
// tagged by the installation's pack, and the categories the pack adds (UseCatalogs). Until then it
// is the core tree with the English names as labels.
var Categories = slices.Clone(coreCategories)

// categoryByKey indexes the core tree for the stories run's additions (stories.go); reads go
// through LookupCategory, which reads the installed tree.
var categoryByKey = func() map[string]Category {
	m := make(map[string]Category, len(Categories))
	for _, cat := range Categories {
		m[cat.Key] = cat
	}
	return m
}()

// baseTree is the core tree as the package's init functions leave it (the stories run's
// categories inserted), taken before the first install replaces Categories.
var baseTree = sync.OnceValue(func() []Category { return slices.Clone(Categories) })

// coreCategories is the core household category tree (there is no standard one; it follows the
// split the German banking apps Finanzguru and Outbank use), parents before children.
var coreCategories = []Category{
	core("housing", ex, "Жильё", "Housing"),
	core("housing.rent", ex, "Аренда", "Rent"),
	core("housing.utilities", ex, "Коммунальные платежи", "Service charges"),
	core("housing.energy", ex, "Электричество и газ", "Electricity & gas"),
	core("housing.internet", ex, "Интернет и телефон", "Internet & phone"),
	core("housing.broadcast", ex, "Взнос за радио и ТВ", "Broadcasting fee"),
	core("housing.repairs", ex, "Ремонт и мастера", "Repairs & tradespeople"),
	core("housing.services", ex, "Бытовые услуги", "Household services"),
	core("housing.furnishing", ex, "Мебель и обустройство", "Furnishing"),

	core("groceries", ex, "Продукты", "Groceries"),
	core("groceries.supermarket", ex, "Супермаркет", "Supermarket"),
	core("groceries.drugstore", ex, "Дрогери", "Drugstore"),
	core("groceries.bakery", ex, "Пекарня и рынок", "Bakery & market"),

	core("dining", ex, "Кафе и рестораны", "Eating out"),
	core("dining.restaurant", ex, "Рестораны и кафе", "Restaurants & cafés"),
	core("dining.delivery", ex, "Доставка еды", "Food delivery"),

	core("mobility", ex, "Транспорт", "Mobility"),
	core("mobility.public_transport", ex, "Общественный транспорт", "Public transport"),
	core("mobility.rail", ex, "Поезда", "Rail"),
	core("mobility.fuel", ex, "Топливо и зарядка", "Fuel & charging"),
	core("mobility.car", ex, "Автомобиль", "Car & garage"),
	core("mobility.parking", ex, "Парковка", "Parking & tolls"),
	core("mobility.sharing", ex, "Такси и шеринг", "Taxi & sharing"),

	core("insurance", ex, "Страховки", "Insurance"),
	core("insurance.health", ex, "Медицинская страховка", "Health & care insurance"),
	core("insurance.liability", ex, "Страхование ответственности", "Liability insurance"),
	core("insurance.life", ex, "Жизнь и нетрудоспособность", "Life & disability"),
	core("insurance.car", ex, "Автостраховка", "Car insurance"),
	core("insurance.household", ex, "Страхование имущества", "Contents & building"),
	core("insurance.legal", ex, "Юридическая защита", "Legal protection"),

	core("health", ex, "Здоровье", "Health"),
	core("health.doctor", ex, "Врачи", "Doctors & dentists"),
	core("health.pharmacy", ex, "Аптека", "Pharmacy"),
	core("health.glasses", ex, "Очки и медизделия", "Glasses & aids"),
	core("health.fitness", ex, "Фитнес и спорт", "Fitness & sports"),

	core("children", ex, "Дети", "Children"),
	core("children.childcare", ex, "Детский сад и няня", "Childcare"),
	core("children.school", ex, "Школа", "School"),
	core("children.other", ex, "Детям прочее", "Children other"),

	core("leisure", ex, "Досуг", "Leisure"),
	core("leisure.culture", ex, "Культура и события", "Culture & events"),
	core("leisure.hobbies", ex, "Хобби", "Hobbies"),

	core("shopping", ex, "Покупки", "Shopping"),
	core("shopping.clothing", ex, "Одежда", "Clothing"),
	core("shopping.electronics", ex, "Электроника", "Electronics"),
	core("shopping.online", ex, "Онлайн-покупки", "Online shopping"),
	core("shopping.home", ex, "Хозтовары", "Home & DIY"),
	core("shopping.other", ex, "Прочие покупки", "Other shopping"),

	core("travel", ex, "Путешествия", "Travel"),
	core("travel.accommodation", ex, "Жильё в поездках", "Accommodation"),
	core("travel.flights", ex, "Авиабилеты", "Flights"),
	core("travel.other", ex, "Прочее в поездках", "Travel other"),

	core("subscriptions", ex, "Подписки", "Subscriptions"),
	core("subscriptions.streaming", ex, "Стриминг", "Streaming"),
	core("subscriptions.software", ex, "Софт и облака", "Software & cloud"),
	core("subscriptions.news", ex, "Пресса", "News & magazines"),

	core("work", ex, "Работа", "Work"),
	core("work.equipment", ex, "Рабочие принадлежности", "Work equipment"),
	core("work.training", ex, "Повышение квалификации", "Professional training"),
	core("work.union", ex, "Профсоюз и объединения", "Union & associations"),

	core("education", ex, "Образование", "Education"),
	core("education.courses", ex, "Курсы", "Courses"),
	core("education.books", ex, "Книги", "Books"),

	core("donations", ex, "Пожертвования", "Donations"),
	core("donations.charity", ex, "Благотворительность", "Charity"),

	core("taxes", ex, "Налоги и сборы", "Taxes & duties"),
	core("taxes.income", ex, "Подоходный налог", "Income tax"),
	core("taxes.church", ex, "Церковный налог", "Church tax"),
	core("taxes.other", ex, "Прочие налоги", "Other taxes"),

	core("fees", ex, "Комиссии", "Fees"),
	core("fees.bank", ex, "Обслуживание счёта", "Account fees"),

	core("cash", ex, "Наличные", "Cash"),
	core("cash.withdrawal", ex, "Снятие наличных", "Cash withdrawal"),

	core("income", in, "Доходы", "Income"),
	core("income.salary", in, "Зарплата", "Salary"),
	core("income.capital", in, "Доходы от капитала", "Capital income"),
	core("income.refunds", in, "Возвраты", "Refunds"),
	core("income.benefits", in, "Пособия", "Benefits"),
	core("income.other", in, "Прочие доходы", "Other income"),

	core("savings", ex, "Сбережения и инвестиции", "Savings & investing"),
	core("savings.investment", ex, "Брокер и сберплан", "Brokerage & savings plan"),
	core("savings.deposit", ex, "Вклады", "Savings accounts"),

	core("transfers", KindTransfer, "Переводы", "Transfers"),
	core("transfers.internal", KindTransfer, "Между своими счетами", "Between own accounts"),
	// A booking imported twice (a statement file and the bank sync, a pending row and its booked
	// one), confirmed in the review queue: it counts nowhere, the other copy does.
	core("transfers.duplicate", KindTransfer, "Дубликат проводки", "Duplicate booking"),

	core("other", ex, "Прочее", "Other"),
	core("other.misc", ex, "Без категории", "Miscellaneous"),
	// The monthly settlement of a credit card whose account is not connected: the purchases behind
	// it are unknown, so the settlement stays spending (pairs.go makes it a transfer once the card
	// account is connected or its statement imported).
	core("other.credit_card", ex, "Кредитная карта (не подключена)", "Credit card (not connected)"),
}

// LookupCategory returns the category for key.
func LookupCategory(key string) (Category, bool) {
	cat, ok := installedCatalog().categoryByKey[key]
	return cat, ok
}

// DefaultTaxTag is the tag a category implies (its own, else its parent's).
func DefaultTaxTag(key string) TaxTag {
	byKey := installedCatalog().categoryByKey
	cat, ok := byKey[key]
	if !ok {
		return ""
	}
	if cat.TaxTag != "" {
		return cat.TaxTag
	}
	if p, ok := byKey[cat.Parent]; ok {
		return p.TaxTag
	}
	return ""
}

// categoriesFrom is the core tree with the labels and tax tags of set's category files, followed
// by the categories they add (a child after its parent); nil set: the core tree with the English
// names as labels. A label or tag given twice for one key, a tag no module or pack knows, names
// or another kind for a category of the core tree, and an added category without its kind, English
// and Russian names or parent are errors.
func categoriesFrom(set *catalog.Set) ([]Category, error) {
	out := slices.Clone(baseTree())
	index := make(map[string]int, len(out))
	for i := range out {
		// A label and a tag are the pack's: the core's German names (the stories run's) are not.
		out[i].DE, out[i].TaxTag = "", ""
		index[out[i].Key] = i
	}
	labelled := map[string]string{}
	var errs []error
	for _, l := range set.Files(finport.CategoriesKind.ID) {
		f := l.Doc.(*catalog.File[finport.CategoryEntry, *finport.CategoryEntry])
		for _, e := range f.Entries {
			fail := func(format string, args ...any) {
				errs = append(errs, fmt.Errorf("%s: entry %q: %s", l.Path, e.Key, fmt.Sprintf(format, args...)))
			}
			if prev, dup := labelled[e.Key]; dup {
				fail("labelled in %s already", prev)
				continue
			}
			labelled[e.Key] = l.Path
			tag := TaxTag(e.TaxTag)
			if tag != "" && !tag.Valid() && !strings.Contains(e.TaxTag, ":") {
				fail("tax_tag %q is not a tax tag of finance (an own tag of a pack is namespaced)", e.TaxTag)
			}
			i, core := index[e.Key]
			if !core {
				parent := ""
				if top := Top(e.Key); top != e.Key {
					parent = top
					if _, ok := index[parent]; !ok {
						fail("adds a category whose parent %q is not in the tree (before it)", parent)
						continue
					}
				}
				if e.Kind == "" || e.Names["en"] == "" || e.Names["ru"] == "" {
					fail("adds a category: it needs kind and names (en, ru)")
					continue
				}
				index[e.Key] = len(out)
				out = append(out, Category{Key: e.Key, Parent: parent, Kind: CategoryKind(e.Kind), EN: e.Names["en"],
					RU: e.Names["ru"]})
				i = index[e.Key]
			} else {
				if e.Kind != "" && CategoryKind(e.Kind) != out[i].Kind {
					fail("kind %s is not the core tree's %s", e.Kind, out[i].Kind)
				}
				// The core tree's English and Russian names are the core's (ADR 0004 §3): a pack
				// names a category of the tree only in its legal language.
				if len(e.Names) > 0 {
					fail("names: the core tree names its categories; only a category the pack adds has names")
				}
			}
			out[i].DE, out[i].TaxTag = e.Label, tag
		}
	}
	for i := range out {
		if out[i].DE == "" {
			out[i].DE = out[i].EN
		}
	}
	return out, errors.Join(errs...)
}
