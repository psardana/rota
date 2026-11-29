package sysinfo

import (
	"math"
	"os"
	"testing"
)

func open(t *testing.T, name string) *os.File {
	t.Helper()
	f, err := os.Open("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.Close() })
	return f
}

func TestMeminfo(t *testing.T) {
	total, avail := parseMeminfo(open(t, "meminfo"))
	if total != 65748732*1024 || avail != 50331648*1024 {
		t.Fatalf("got %v %v", total, avail)
	}
}

func TestCPUStat(t *testing.T) {
	a, ok1 := parseCPUStat(open(t, "stat1"))
	b, ok2 := parseCPUStat(open(t, "stat2"))
	if !ok1 || !ok2 {
		t.Fatal("not parsed")
	}
	// busy grew by 600+200+20+20 = 840, total by 840+600 = 1440.
	got := busyCores(a, b, 16)
	if want := 840.0 / 1440 * 16; math.Abs(got-want) > 1e-9 {
		t.Fatalf("got %v cores, want %v", got, want)
	}
	if busyCores(b, a, 16) != 0 {
		t.Fatal("a counter going backwards must read as 0")
	}
}

func TestCPUModel(t *testing.T) {
	if got := parseCPUModel(open(t, "cpuinfo-x86")); got != "AMD Ryzen 9 7950X 16-Core Processor" {
		t.Fatalf("x86: %q", got)
	}
	if got := parseCPUModel(open(t, "cpuinfo-arm")); got != "Raspberry Pi 5 Model B Rev 1.0" {
		t.Fatalf("arm: %q", got)
	}
}

func TestNvidiaSMI(t *testing.T) {
	if v, ok := parseNvidiaSMI("40\n60\n"); !ok || v != 50 {
		t.Fatalf("got %v %v", v, ok)
	}
	if _, ok := parseNvidiaSMI("NVIDIA-SMI has failed"); ok {
		t.Fatal("an error message must not read as a value")
	}
}

func TestGdbus(t *testing.T) {
	if v, ok := parseGdbusUint("(uint64 12345,)\n"); !ok || v != 12345 {
		t.Fatalf("got %v %v", v, ok)
	}
	if _, ok := parseGdbusUint("Error: GDBus.Error:org.freedesktop.DBus.Error.ServiceUnknown"); ok {
		t.Fatal("an error must not read as a value")
	}
}
