// Package cronexpr parses standard five-field cron expressions
// (minute hour day-of-month month day-of-week) and finds their fire times.
package cronexpr

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

// Expr is a parsed cron expression.
type Expr struct {
	src                        string
	min, hour, dom, month, dow uint64
	domAny, dowAny             bool
}

var aliases = map[string]string{
	"@yearly":   "0 0 1 1 *",
	"@annually": "0 0 1 1 *",
	"@monthly":  "0 0 1 * *",
	"@weekly":   "0 0 * * 0",
	"@daily":    "0 0 * * *",
	"@midnight": "0 0 * * *",
	"@hourly":   "0 * * * *",
}

var monthNames = map[string]int{"jan": 1, "feb": 2, "mar": 3, "apr": 4, "may": 5, "jun": 6, "jul": 7, "aug": 8, "sep": 9, "oct": 10, "nov": 11, "dec": 12}
var dayNames = map[string]int{"sun": 0, "mon": 1, "tue": 2, "wed": 3, "thu": 4, "fri": 5, "sat": 6}

// Parse reads an expression such as "0 2 * * *", "*/15 9-17 * * mon-fri" or "@daily".
func Parse(s string) (*Expr, error) {
	src := strings.TrimSpace(s)
	if a, ok := aliases[strings.ToLower(src)]; ok {
		s = a
	}
	f := strings.Fields(s)
	if len(f) != 5 {
		return nil, fmt.Errorf("cron %q: want 5 fields (minute hour day month weekday), got %d", src, len(f))
	}
	e := &Expr{src: src}
	var err error
	if e.min, err = field(f[0], 0, 59, nil); err != nil {
		return nil, fmt.Errorf("cron %q minute: %w", src, err)
	}
	if e.hour, err = field(f[1], 0, 23, nil); err != nil {
		return nil, fmt.Errorf("cron %q hour: %w", src, err)
	}
	if e.dom, err = field(f[2], 1, 31, nil); err != nil {
		return nil, fmt.Errorf("cron %q day of month: %w", src, err)
	}
	if e.month, err = field(f[3], 1, 12, monthNames); err != nil {
		return nil, fmt.Errorf("cron %q month: %w", src, err)
	}
	if e.dow, err = field(f[4], 0, 7, dayNames); err != nil {
		return nil, fmt.Errorf("cron %q weekday: %w", src, err)
	}
	if e.dow&(1<<7) != 0 { // 7 is Sunday too
		e.dow |= 1
	}
	e.domAny = f[2] == "*" || f[2] == "?"
	e.dowAny = f[4] == "*" || f[4] == "?"
	return e, nil
}

func (e *Expr) String() string { return e.src }

func field(s string, lo, hi int, names map[string]int) (uint64, error) {
	var bits uint64
	for _, part := range strings.Split(s, ",") {
		step := 1
		if i := strings.Index(part, "/"); i >= 0 {
			n, err := strconv.Atoi(part[i+1:])
			if err != nil || n <= 0 {
				return 0, fmt.Errorf("bad step %q", part)
			}
			step = n
			part = part[:i]
		}
		a, b := lo, hi
		switch {
		case part == "*" || part == "?":
		case strings.Contains(part, "-"):
			p := strings.SplitN(part, "-", 2)
			var err error
			if a, err = value(p[0], names); err != nil {
				return 0, err
			}
			if b, err = value(p[1], names); err != nil {
				return 0, err
			}
		default:
			v, err := value(part, names)
			if err != nil {
				return 0, err
			}
			a, b = v, v
			if step > 1 {
				b = hi
			}
		}
		if a < lo || b > hi || a > b {
			return 0, fmt.Errorf("%q is outside %d-%d", part, lo, hi)
		}
		for v := a; v <= b; v += step {
			bits |= 1 << uint(v)
		}
	}
	return bits, nil
}

func value(s string, names map[string]int) (int, error) {
	if v, ok := names[strings.ToLower(s)]; ok {
		return v, nil
	}
	v, err := strconv.Atoi(s)
	if err != nil {
		return 0, fmt.Errorf("bad value %q", s)
	}
	return v, nil
}

func (e *Expr) dayMatches(t time.Time) bool {
	d := e.dom&(1<<uint(t.Day())) != 0
	w := e.dow&(1<<uint(t.Weekday())) != 0
	switch {
	case e.domAny && e.dowAny:
		return true
	case e.domAny:
		return w
	case e.dowAny:
		return d
	default: // classic cron: either matches
		return d || w
	}
}

// Matches reports whether t (to the minute) is a fire time.
func (e *Expr) Matches(t time.Time) bool {
	return e.min&(1<<uint(t.Minute())) != 0 && e.hour&(1<<uint(t.Hour())) != 0 &&
		e.month&(1<<uint(t.Month())) != 0 && e.dayMatches(t)
}

// Next returns the first fire time strictly after t, or the zero time if none within 5 years.
func (e *Expr) Next(t time.Time) time.Time {
	t = t.Truncate(time.Minute).Add(time.Minute)
	end := t.AddDate(5, 0, 0)
	for t.Before(end) {
		if e.month&(1<<uint(t.Month())) == 0 {
			t = time.Date(t.Year(), t.Month()+1, 1, 0, 0, 0, 0, t.Location())
			continue
		}
		if !e.dayMatches(t) {
			t = time.Date(t.Year(), t.Month(), t.Day()+1, 0, 0, 0, 0, t.Location())
			continue
		}
		if e.hour&(1<<uint(t.Hour())) == 0 {
			t = time.Date(t.Year(), t.Month(), t.Day(), t.Hour()+1, 0, 0, 0, t.Location())
			continue
		}
		if e.min&(1<<uint(t.Minute())) == 0 {
			t = t.Add(time.Minute)
			continue
		}
		return t
	}
	return time.Time{}
}

// Prev returns the last fire time at or before t, searching back up to 400 days.
func (e *Expr) Prev(t time.Time) time.Time {
	t = t.Truncate(time.Minute)
	stop := t.AddDate(0, 0, -400)
	for !t.Before(stop) {
		if !e.dayMatches(t) || e.month&(1<<uint(t.Month())) == 0 {
			t = time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, t.Location()).Add(-time.Minute)
			continue
		}
		if e.hour&(1<<uint(t.Hour())) == 0 {
			t = time.Date(t.Year(), t.Month(), t.Day(), t.Hour(), 0, 0, 0, t.Location()).Add(-time.Minute)
			continue
		}
		if e.min&(1<<uint(t.Minute())) != 0 {
			return t
		}
		t = t.Add(-time.Minute)
	}
	return time.Time{}
}
