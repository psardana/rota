package enforce

import "testing"

func TestParseStat(t *testing.T) {
	st, ticks, err := parseStat("42 (a b) c) S 1 42 42 0 -1 4194560 1 2 3 4 5 6 7 8 20 0 1 0 987654 1000 10")
	if err != nil || st != "S" || ticks != "987654" {
		t.Fatalf("got %q %q %v", st, ticks, err)
	}
}
