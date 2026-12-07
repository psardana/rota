package sysinfo

import (
	"runtime"
	"testing"

	"github.com/psardana/rota/internal/model"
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

func TestCompleteFillsOnlyWhatIsMissing(t *testing.T) {
	if runtime.GOOS != "darwin" && runtime.GOOS != "linux" {
		t.Skip("machine readings are not supported on " + runtime.GOOS)
	}
	m := Complete(model.Machine{Cores: 3, Model: "test"})
	if m.RAMGB == 0 {
		t.Error("the missing memory was not read again")
	}
	if m.Cores != 3 || m.Model != "test" {
		t.Errorf("a reading that was there changed: %+v", m)
	}
	full := model.Machine{Cores: 3, RAMGB: 5, Model: "test"}
	if got := Complete(full); got.RAMGB != 5 {
		t.Errorf("a complete reading changed: %+v", got)
	}
}
