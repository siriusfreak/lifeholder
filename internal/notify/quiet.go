package notify

import "time"

// contains reports whether minute-of-day m lies in [Start, End), wrapping midnight.
func (q Quiet) contains(m int) bool {
	if q.Start < q.End {
		return m >= q.Start && m < q.End
	}
	return m >= q.Start || m < q.End
}

// sendAfter is when a push planned at now may go out on a channel with quiet hours q (local
// times in loc): now, or the end of the quiet hours it falls into.
func sendAfter(now time.Time, q *Quiet, loc *time.Location) time.Time {
	if q == nil {
		return now
	}
	local := now.In(loc)
	m := local.Hour()*60 + local.Minute()
	if !q.contains(m) {
		return now
	}
	end := time.Date(local.Year(), local.Month(), local.Day(), q.End/60, q.End%60, 0, 0, loc)
	if !end.After(local) {
		end = time.Date(local.Year(), local.Month(), local.Day()+1, q.End/60, q.End%60, 0, 0, loc)
	}
	return end
}

// valid reports whether q is a usable pair of distinct minutes of the day.
func (q Quiet) valid() bool {
	return q.Start >= 0 && q.Start < 1440 && q.End >= 0 && q.End < 1440 && q.Start != q.End
}
