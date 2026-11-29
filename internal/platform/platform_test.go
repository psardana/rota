package platform

import (
	"path/filepath"
	"testing"
)

func TestDirs(t *testing.T) {
	for name, d := range map[string]string{"data": DataDir(), "log": LogDir()} {
		if !filepath.IsAbs(d) {
			t.Errorf("%s dir %q is not absolute", name, d)
		}
	}
	if Noun() == "" {
		t.Error("no noun")
	}
}
