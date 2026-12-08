package shimfile

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/trebi-ai/agent-toolbed/internal/fakebin"
)

func TestMain(m *testing.M) { fakebin.Main(m) }

func TestSidecarRoundTrip(t *testing.T) {
	t.Parallel()
	p := filepath.Join(t.TempDir(), "jq.shim")
	for _, s := range []Sidecar{
		{Target: `C:\Program Files\a=b\jq.exe`, Tool: "jq"},
		{Tool: "convert", Toolbed: `C:\Users\u\go\bin\agent-toolbed.exe`, Stub: "stub"},
		{Target: `D:/x/y.exe`, Args: `--flag "a b"`},
	} {
		if err := s.Write(p); err != nil {
			t.Fatal(err)
		}
		got, err := Read(p)
		if err != nil || got != s {
			t.Errorf("Read = %+v, %v; want %+v", got, err, s)
		}
	}
	if _, err := os.Stat(p + ".tmp"); !errors.Is(err, os.ErrNotExist) {
		t.Error("the temporary file stays")
	}
}

func TestSidecarScoop(t *testing.T) {
	t.Parallel()
	p := filepath.Join(t.TempDir(), "rg.shim")
	if err := os.WriteFile(p, []byte("path = \"C:\\Users\\u\\scoop\\apps\\ripgrep\\current\\rg.exe\"\nargs = -x\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	s, err := Read(p)
	if err != nil || s.Target != `C:\Users\u\scoop\apps\ripgrep\current\rg.exe` || s.Args != "-x" {
		t.Fatalf("Read = %+v, %v", s, err)
	}
}

func TestSidecarBad(t *testing.T) {
	t.Parallel()
	tests := map[string]string{
		"no =":          "path C:\\x.exe\r\n",
		"relative path": "path = x\\jq.exe\r\n",
	}
	for name, text := range tests {
		p := filepath.Join(t.TempDir(), "x.shim")
		if err := os.WriteFile(p, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := Read(p); !errors.Is(err, ErrBadSidecar) {
			t.Errorf("%s: err = %v", name, err)
		}
	}
	if _, err := Read(filepath.Join(t.TempDir(), "none.shim")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("missing: err = %v", err)
	}
}

func TestSidecarContract(t *testing.T) {
	t.Parallel()
	want, err := os.ReadFile(filepath.Join("..", "..", "contract", "shim-sidecar.txt"))
	if err != nil {
		t.Fatal(err)
	}
	s := Sidecar{Target: `C:\Users\u\AppData\Local\mise\installs\jq\1.7.1\jq.exe`, Tool: "jq"}
	if string(s.Bytes()) != string(want) {
		t.Fatalf("Bytes = %q, want %q", s.Bytes(), want)
	}
	p := filepath.Join("..", "..", "contract", "shim-sidecar.txt")
	if got, err := Read(p); err != nil || got != s {
		t.Fatalf("Read = %+v, %v", got, err)
	}
}
