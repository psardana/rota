package sysinfo

import "testing"

func TestSample(t *testing.T) {
	m := Sample(Static())
	if m.Cores == 0 || m.RAMGB == 0 {
		t.Fatalf("no static reading: %+v", m)
	}
	t.Logf("%+v", m)
}
