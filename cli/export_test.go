package cli

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCLIExportWritesFile(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	home := filepath.Join(m.root, "home")
	if err := os.MkdirAll(home, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, "toolbed.yaml"), []byte(`version: 1
tools:
  jq:
    from: github:jqlang/jq
    skills: {command: [jq, skills, --setup, "{dir}"]}
`), 0o600); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(m.root, "out", "team.toolbed.tgz")
	code, stdout, stderr := m.run("export", "-o", out, "--name", "team")
	if code != 0 {
		t.Fatalf("code %d\n%s\n%s", code, stdout, stderr)
	}
	for _, want := range []string{"tools", "jq", "from the binary: not copied", "check", "no file looks like a secret", "no logins, no tokens, no binaries"} {
		if !strings.Contains(stdout, want) {
			t.Fatalf("stdout = %s, want %q", stdout, want)
		}
	}
	if _, err := os.Stat(out + ".partial"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("partial file: %v", err)
	}
	st, err := os.Stat(out)
	if err != nil {
		t.Fatal(err)
	}
	if st.Mode().Perm() != 0o644 {
		t.Fatalf("mode = %o, want 644", st.Mode().Perm())
	}
	data, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	gz, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	defer gz.Close() //nolint:errcheck // read only
	tr := tar.NewReader(gz)
	first, err := tr.Next()
	if err != nil {
		t.Fatal(err)
	}
	if first.Name != "manifest.json" {
		t.Fatalf("first entry = %s", first.Name)
	}
	// A second run with --json prints the report.
	code, stdout, stderr = m.run("export", "-o", filepath.Join(m.root, "out", "team2.toolbed.tgz"),
		"--name", "team", "--json")
	if code != 0 {
		t.Fatalf("json: code %d\n%s\n%s", code, stdout, stderr)
	}
	var rep struct {
		Name   string   `json:"name"`
		Tools  []string `json:"tools"`
		Skills []struct {
			Travel string `json:"travel"`
		} `json:"skills"`
		SHA256 string `json:"sha256"`
		Bytes  int64  `json:"bytes"`
	}
	if err := json.Unmarshal([]byte(stdout), &rep); err != nil {
		t.Fatalf("json: %v\n%s", err, stdout)
	}
	if rep.Name != "team" || len(rep.Tools) != 1 || rep.Tools[0] != "jq" || len(rep.Skills) != 1 ||
		rep.Skills[0].Travel != "command" || rep.SHA256 == "" || rep.Bytes == 0 {
		t.Fatalf("report = %+v", rep)
	}
	f, err := os.Open(out)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close() //nolint:errcheck // read only
	if _, err := io.Copy(io.Discard, f); err != nil {
		t.Fatal(err)
	}
}
