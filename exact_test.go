package toolbed

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestExact(t *testing.T) {
	t.Parallel()
	const sum = "09a92f9c78ae8f6215631156dd5585f038aa81f9e20d185d6f8a7dcfe925e17f"
	tool := func(p Platform, sha string) Exact {
		return Exact{Name: "deno", Source: "github:denoland/deno", Version: "2.9.9", Bin: "deno",
			Assets: map[Platform]Asset{p: {URL: "https://example.com/deno.zip", SHA256: sha}}}
	}
	for _, tc := range []struct {
		name    string
		exact   Exact
		install bool
		noMise  bool
		want    error
		text    string
	}{
		{name: "install", exact: tool(DarwinARM64, sum), install: true},
		{name: "look only", exact: tool(DarwinARM64, sum), noMise: true, want: ErrNotFound},
		{name: "no asset", exact: tool(LinuxAMD64, sum), install: true, want: ErrNoAsset},
		{name: "wrong sum", exact: tool(DarwinARM64, strings.Repeat("0", 64)), install: true, text: "Checksum mismatch"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			m := newFakeMachine(t)
			if !tc.noMise {
				m.fakeMise("")
				m.miseBin.File("sha256", sum)
			}
			c, err := m.open(Options{}).Exact(t.Context(), tc.exact, ExactOptions{Install: tc.install})
			if tc.want != nil || tc.text != "" {
				if (tc.want != nil && !errors.Is(err, tc.want)) || (tc.text != "" && (err == nil || !strings.Contains(err.Error(), tc.text))) {
					t.Fatalf("err = %v, want %v %q", err, tc.want, tc.text)
				}
				if got := m.out("installs"); got != "" {
					t.Fatalf("installs = %q", got)
				}
				if _, err := os.Stat(filepath.Join(m.home, "cache", "machine.json")); !os.IsNotExist(err) {
					t.Fatalf("machine state: %v", err)
				}
				return
			}
			if err != nil || c.Name != "deno" || c.Version != "2.9.9" || filepath.Base(c.Path) != "deno" {
				t.Fatalf("copy = %+v, %v", c, err)
			}
			if _, err := m.open(Options{}).Reconcile(t.Context()); err != nil {
				t.Fatal(err)
			}
			again, err := m.open(Options{}).Exact(t.Context(), tc.exact, ExactOptions{Install: true})
			if err != nil || again != c {
				t.Fatalf("second copy = %+v, %v", again, err)
			}
			if got := m.out("installs"); got != "github:denoland/deno@2.9.9\n" {
				t.Fatalf("installs = %q", got)
			}
			for _, f := range []string{"toolbed.lock", "toolbed.yaml", "layers", "bin/deno"} {
				if _, err := os.Lstat(filepath.Join(m.home, f)); !os.IsNotExist(err) {
					t.Errorf("%s: %v", f, err)
				}
			}
			st, err := loadMachine(filepath.Join(m.home, "cache", "machine.json"))
			if err != nil || st.Products["deno@2.9.9"] != c.Path {
				t.Fatalf("products = %+v, %v", st.Products, err)
			}
		})
	}
}
