package finance

// Stories in the totals (summary.go): a story counts net. A booking that pays back a purchase (a
// person's reimbursement, the merchant's refund, the money sent back to a person when a resale was
// undone) is no income and no spending of its own: it counts as spending of that purchase's
// category, with its sign, on its own booking day (a refund next month lowers next month's
// spending). Only the caller's share of a split bill stays spending. A loan and its repayment (a
// return between people that pays back no purchase) count nowhere. Every other booking of a story
// (the purchase itself, bookings grouped by hand, a story of one booking the owner marked) counts as
// it is: finance_story_members.net (own, purchase, none) says which. Pairs between own accounts are
// is_transfer and untouched. finance_story_members is under RLS: a private story nets only for its
// owner, and the other member's totals show the shared bookings as they are.

// storyJoin adds sm (the booking's story membership when it does not count as it is) and st (the
// purchase it nets against) to a query over transactions t.
const storyJoin = `
	LEFT JOIN finance_story_members sm ON sm.tx_id = t.id AND sm.net <> 'own'
	LEFT JOIN transactions st ON st.id = sm.anchor_tx_id AND sm.net = 'purchase' AND st.id <> t.id AND NOT st.is_transfer`

// storyMember: the booking does not count as it is (it nets against a purchase, or counts nowhere).
const storyMember = `(sm.id IS NOT NULL AND (sm.net = 'none' OR st.id IS NOT NULL))`

// storySpending: the booking is spending: a debit of its own, or a booking netting against a
// story's purchase (rows over t × sp: incomeBack rows aside).
const storySpending = `(NOT t.is_transfer AND ((t.amount < 0 AND NOT ` + storyMember + `) OR st.id IS NOT NULL))`

// incomeBack: a debit (or a split part of one) under an income category (a salary paid back to
// the employer, a reversed credit) that nets against no story's purchase: it takes back income of
// that kind, like a refund lowers its purchase's category, and is never spending. Over t × sp
// (splitJoin) and after storyJoin.
const incomeBack = `(NOT t.is_transfer AND t.amount < 0 AND NOT ` + storyMember + `
	AND split_part(COALESCE(sp.category_key, t.category_key, ''), '.', 1) = 'income')`

// storyCategory is the category a booking counts under.
const storyCategory = `(CASE WHEN st.id IS NOT NULL THEN st.category_key ELSE t.category_key END)`

// Split bookings in the totals (§9.47): splitJoin adds sp, one row per part of a split payment that
// counts as it is (not a transfer, not netted by a story — a refund nets against its purchase as a
// whole), so a sum over t × sp counts each part once in its own category and the booking itself never.
// Rows of bookings are then counted with count(DISTINCT t.id).
const splitJoin = `
	LEFT JOIN finance_tx_split_parts sp ON sp.tx_id = t.id AND NOT t.is_transfer AND NOT ` + storyMember

// splitAmount and splitCategory are what a row counts: the part's, else the booking's.
const (
	splitAmount   = `COALESCE(sp.amount, t.amount)`
	splitCategory = `COALESCE(sp.category_key, ` + storyCategory + `)`
	splitTaxTag   = `COALESCE(sp.tax_tag, t.tax_tag)`
	// splitPerson is whose spending a row is: a shared booking's part named for a member is that
	// member's; everything else the booking owner's (a private booking is its owner's spending
	// whoever an item was for).
	splitPerson = `(CASE WHEN t.visibility = 'household' AND t.hidden_by IS NULL THEN COALESCE(sp.person_id, t.owner_id)
		ELSE t.owner_id END)`
)
