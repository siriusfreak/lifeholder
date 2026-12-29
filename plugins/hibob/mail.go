package hibob

import (
	"regexp"
	"time"

	port "github.com/siriusfreak/lifeholder/sdk/ports/mail"
	mail "github.com/siriusfreak/lifeholder/sdk/ports/mail/workday"
)

// HiBob's time-off notice mails (ARCHITECTURE.md §9.73): «Your Holiday request for 3 Mar 2025 -
// 7 Mar 2025 has been approved». A mail.WorkdayRule the mail module's workday scan asks after the
// built-in desk bookings and before travel bookings (moved here from internal/mail in R2 wave 6,
// X8; the signals it writes are the same: method rule, the sender's domain).

var (
	noticeRevoked  = regexp.MustCompile(`(?i)(cancel|storn|withdrawn|zurückgezogen|widerrufen|отмен|отозван)`)
	noticeApproved = regexp.MustCompile(`(?i)(approved|genehmigt|bewilligt|accepted|angenommen|bestätigt|одобрен|согласован)`)
	noticeNoise    = regexp.MustCompile(`(?i)(declin|reject|abgelehnt|cancel|storn|zurückgezogen|withdrawn|pending|awaiting|` +
		`wartet|requested|submitted|beantragt|reminder|erinnerung|balance|kontingent|отклон|отмен)`)
	noticeSick     = regexp.MustCompile(`(?i)(sick|illness|krank|arbeitsunfähig|\bAU\b|больнич|болезн)`)
	noticeHomeWork = regexp.MustCompile(`(?i)(work from home|working from home|home ?office|remote work|mobiles arbeiten|wfh)`)
	noticeTrip     = regexp.MustCompile(`(?i)(business trip|dienstreise|geschäftsreise|командировк)`)
	halfDayWords   = regexp.MustCompile(`(?i)(half[- ]day|halber tag|halbtag|halbe[rn]? tag|0[.,]5 (days?|tage?)|\b(am|pm) only|` +
		`morning only|afternoon only|vormittags?|nachmittags?|полдня)`)
)

// MailSignal is the preselection of HiBob's notices: every mail from hibob.com or hibob.io (a
// time-off signal naming only the sender; forwards naming HiBob come in through their text).
var MailSignal = port.Signal{Purpose: port.SignalWorkdayTimeOff, Key: ID + ".notices", Sender: `hibob\.com|hibob\.io`}

// MailRule is the reader of HiBob's notices: the mails MailSignal preselects (and forwards naming
// HiBob) are read here.
func MailRule() mail.WorkdayRule {
	return mail.WorkdayRule{Name: ID, Signals: []port.Signal{MailSignal},
		Match: func(m mail.WorkdayMail) bool { return m.FromProvider("hibob") }, Read: readNotice}
}

// ReadNotice reads an HR system's approved time-off notice: the first two dates are the range (one
// date = one day); a sick policy is sick, a work-from-home policy says nothing, a business-trip
// policy is a trip, anything else is vacation. A cancelled or withdrawn leave is a revoke of its
// range (it removes an earlier approval of those days). Requests and declines say nothing.
func ReadNotice(subject, body string, sent time.Time) (kind string, from, to time.Time, halfDay, ok bool) {
	r := readNotice(mail.WorkdayMail{Subject: subject, Body: body, Sent: sent})
	return r.Kind, r.From, r.To, r.HalfDay, r.Kind != ""
}

func readNotice(m mail.WorkdayMail) mail.WorkdayRead {
	body := m.BodyStart(3000)
	text := m.Subject + "\n" + body
	// A cancellation names itself in the subject, or in the text when the subject is neither an
	// approval nor a request or decline (their text may mention how to cancel).
	revoke := noticeRevoked.MatchString(m.Subject) || !noticeApproved.MatchString(m.Subject) &&
		!noticeNoise.MatchString(m.Subject) && noticeRevoked.MatchString(body)
	if !revoke && (!noticeApproved.MatchString(text) || noticeNoise.MatchString(m.Subject)) {
		return mail.WorkdayRead{}
	}
	if noticeHomeWork.MatchString(text) {
		return mail.WorkdayRead{}
	}
	ds := m.Dates(m.Subject)
	if len(ds) == 0 {
		ds = m.Dates(body)
	}
	if len(ds) == 0 {
		return mail.WorkdayRead{}
	}
	from, to := ds[0], ds[0]
	if len(ds) > 1 && ds[1].After(from) && ds[1].Sub(from) <= 92*24*time.Hour {
		to = ds[1]
	}
	if revoke {
		return mail.WorkdayRead{Kind: port.WorkdayRevoke, From: from, To: to}
	}
	kind := port.WorkdayVacation
	switch {
	case noticeSick.MatchString(text):
		kind = port.WorkdaySick
	case noticeTrip.MatchString(text):
		kind = port.WorkdayBusinessTrip
	}
	return mail.WorkdayRead{Kind: kind, From: from, To: to, HalfDay: from.Equal(to) && halfDayWords.MatchString(text)}
}
