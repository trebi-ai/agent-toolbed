package toolbed

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func TestRunStub(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name     string
		command  string
		platform Platform
		config   string
		exit     int
		line     string
	}{
		{"install", "sling", DarwinARM64, "", 0,
			"agent-toolbed: installing sling 1.6.8 from github (slingdata-io/sling-cli) · sha256 ✓ · 10 B"},
		{"auto install off", "sling", DarwinARM64, "auto_install: false\n", ExitNotFound,
			"agent-toolbed: sling 1.6.8 is in your toolbed but not on this machine. Run: agent-toolbed sync"},
		{"needs root", "gimp", LinuxAMD64, "", ExitNotFound,
			"agent-toolbed: gimp needs apt, and agent-toolbed does not run sudo. Run:\n  sudo apt-get install -y gimp"},
		{"no source", "yq", LinuxARM64, "", ExitNotFound,
			"agent-toolbed: yq is not on this machine: no source for linux-arm64: run `agent-toolbed add yq --from <source>`"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			m := newPlanMachine(t)
			if tt.config != "" {
				cfg := filepath.Join(m.home, "toolbed.yaml")
				m.write(cfg, strings.Replace(readFile(t, cfg), "version: 1\n", "version: 1\n"+tt.config, 1))
			}
			out, err := m.open(Options{Platform: tt.platform}).RunStub(t.Context(), tt.command)
			if err != nil {
				t.Fatal(err)
			}
			if out.Exit != tt.exit || out.Line != tt.line {
				t.Fatalf("outcome = %+v\nwant exit %d, line %q", out, tt.exit, tt.line)
			}
			link, err := os.Readlink(filepath.Join(m.home, "bin", tt.command))
			if tt.exit == 0 && (err != nil || link != out.Path) {
				t.Fatalf("link = %q, %v; path %q", link, err, out.Path)
			}
			if tt.exit != 0 && m.out("installs") != "" {
				t.Fatalf("installed %q", m.out("installs"))
			}
		})
	}
}

func TestRunStubConcurrent(t *testing.T) {
	t.Parallel()
	m := newPlanMachine(t)
	beds := []*Bed{m.open(Options{}), m.open(Options{})}
	outs := make([]StubOutcome, len(beds))
	errs := make([]error, len(beds))
	var wg sync.WaitGroup
	for i, b := range beds {
		wg.Go(func() { outs[i], errs[i] = b.RunStub(t.Context(), "sling") })
	}
	wg.Wait()
	for i := range beds {
		if errs[i] != nil || outs[i].Path == "" || outs[i].Path != outs[0].Path {
			t.Fatalf("outcomes %+v, errors %v", outs, errs)
		}
	}
	if got := m.out("installs"); got != "github:slingdata-io/sling-cli@1.6.8\n" {
		t.Fatalf("installs = %q, want one", got)
	}
}
