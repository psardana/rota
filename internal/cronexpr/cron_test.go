package cronexpr

import (
	"testing"
	"time"
)

func TestNext(t *testing.T) {
	base := time.Date(2026, 11, 29, 21, 40, 0, 0, time.UTC) // a Sunday
	cases := []struct{ expr, want string }{
		{"0 2 * * *", "2026-11-30 02:00"},
		{"*/15 * * * *", "2026-11-29 21:45"},
		{"0 3 * * sun", "2026-12-06 03:00"},
		{"30 9 * * mon-fri", "2026-11-30 09:30"},
		{"0 0 1 * *", "2026-12-01 00:00"},
		{"@hourly", "2026-11-29 22:00"},
		{"0 12 29 2 *", "2028-02-29 12:00"},
	}
	for _, c := range cases {
		e, err := Parse(c.expr)
		if err != nil {
			t.Fatalf("%s: %v", c.expr, err)
		}
		if got := e.Next(base).Format("2006-01-02 15:04"); got != c.want {
			t.Errorf("%s: got %s want %s", c.expr, got, c.want)
		}
	}
}

func TestPrev(t *testing.T) {
	e, _ := Parse("0 2 * * *")
	base := time.Date(2026, 11, 29, 21, 40, 0, 0, time.UTC)
	if got := e.Prev(base).Format("2006-01-02 15:04"); got != "2026-11-29 02:00" {
		t.Fatalf("got %s", got)
	}
}

func TestBad(t *testing.T) {
	for _, s := range []string{"", "* * *", "61 * * * *", "* * * * mon-xyz", "*/0 * * * *"} {
		if _, err := Parse(s); err == nil {
			t.Errorf("%q should fail", s)
		}
	}
}
