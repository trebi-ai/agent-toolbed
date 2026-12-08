package toolbed

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestDefaultDir(t *testing.T) {
	t.Parallel()
	if got := DefaultDir("/home/a", "/custom"); got != "/custom" {
		t.Fatalf("env set: %q", got)
	}
	if got, want := DefaultDir("/home/a", ""), filepath.Join("/home/a", ".agent-toolbed"); got != want {
		t.Fatalf("env empty: %q, want %q", got, want)
	}
}

func TestHomeEnsureModes(t *testing.T) {
	t.Parallel()
	h := NewHome(filepath.Join(t.TempDir(), ".agent-toolbed"))
	if err := h.Ensure(); err != nil {
		t.Fatal(err)
	}
	for _, d := range []string{h.Dir(), h.Managers(), h.Layers(), h.Bin(), h.Backups(), h.Cache()} {
		st, err := os.Stat(d)
		if err != nil || !st.IsDir() {
			t.Fatalf("%s: %v", d, err)
		}
		if runtime.GOOS != "windows" && st.Mode().Perm() != 0o700 {
			t.Fatalf("%s: mode %v", d, st.Mode().Perm())
		}
	}
	if filepath.Base(h.Config()) != "toolbed.yaml" || filepath.Base(h.Lock()) != "toolbed.lock" {
		t.Fatal("file names")
	}
}
