package sysinfo

import (
	"runtime"
	"testing"
)

func TestSample(t *testing.T) {
	if runtime.GOOS != "darwin" && runtime.GOOS != "linux" {
		t.Skip("machine readings are not supported on " + runtime.GOOS)
	}
	m := Sample(Static())
	if m.Cores == 0 || m.RAMGB == 0 {
		t.Fatalf("no static reading: %+v", m)
	}
	t.Logf("%+v", m)
}
