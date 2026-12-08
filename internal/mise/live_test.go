//go:build live

package mise

import (
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

// TestMiseLiveRoot downloads the real pinned mise and installs jq in a
// temporary HOME. It checks that a tool in the global config of the user
// does not install. Run it by hand: go test -tags live -run TestMiseLiveRoot ./internal/mise
func TestMiseLiveRoot(t *testing.T) {
	// TestMain sets a proxy that refuses all requests. This test needs the network.
	t.Setenv("HTTPS_PROXY", "")
	t.Setenv("HTTP_PROXY", "")
	home := t.TempDir()
	global := filepath.Join(home, ".config", "mise", "config.toml")
	if err := os.MkdirAll(filepath.Dir(global), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(global, []byte("[tools]\n\"aqua:BurntSushi/ripgrep\" = \"14.1.1\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	m, err := Ensure(t.Context(), t.TempDir(), runtime.GOOS+"-"+runtime.GOARCH, &http.Client{Transport: &http.Transport{}})
	if err != nil {
		t.Fatal(err)
	}
	m = m.WithEnv([]string{"HOME=" + home, "PATH=/usr/bin:/bin"}, nil)
	jq := Tool{Name: "jq", Backend: "aqua:jqlang/jq", Version: "1.7.1"}
	locked, err := m.Lock(t.Context(), []Tool{jq}, []string{"macos-arm64", "linux-x64"})
	if err != nil {
		t.Fatal(err)
	}
	if len(locked) != 1 || len(locked[0].Assets) != 2 {
		t.Fatalf("Lock = %+v", locked)
	}
	if err := m.Install(t.Context(), locked); err != nil {
		t.Fatal(err)
	}
	dir, err := m.Where(t.Context(), jq)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(dir); err != nil {
		t.Fatal(err)
	}
	if rg, err := m.Where(t.Context(), Tool{Backend: "aqua:BurntSushi/ripgrep", Version: "14.1.1"}); err == nil {
		t.Fatalf("the global tool installed: %s", rg)
	}
}
