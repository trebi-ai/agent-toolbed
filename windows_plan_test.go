package toolbed

import (
	"path/filepath"
	"strings"
	"testing"
)

// emulatedLock has an x64 build of sling only.
const emulatedLock = `version: 1
tools:
  sling:
    version: 1.6.8
    source: github:slingdata-io/sling-cli
    bins: [sling]
    assets:
      windows-amd64: {url: "https://example.com/sling_windows_amd64.zip", sha256: ` + sum2 + `}
  wezterm:
    version: "2024.2"
    source: system
    system: {chocolatey: wezterm}
`

func TestPlatformFallback(t *testing.T) {
	t.Parallel()
	tests := []struct {
		p    Platform
		want Platform
		ok   bool
	}{
		{WindowsARM64, WindowsAMD64, true},
		{WindowsAMD64, "", false},
		{DarwinARM64, "", false},
		{LinuxARM64, "", false},
	}
	for _, tt := range tests {
		if got, ok := tt.p.Fallback(); got != tt.want || ok != tt.ok {
			t.Errorf("%s.Fallback() = %q, %v; want %q, %v", tt.p, got, ok, tt.want, tt.ok)
		}
	}
}

func TestSyncArm64Emulated(t *testing.T) {
	t.Parallel()
	m := newWindowsMachine(t)
	plan, err := m.open(Options{Platform: WindowsARM64}).Plan(t.Context(), SyncOptions{Tools: []string{"sling"}, Locked: true})
	if err != nil {
		t.Fatal(err)
	}
	want := Step{Tool: "sling", Action: ActionInstall, Version: "1.6.8", Source: "github:slingdata-io/sling-cli", Manager: "mise",
		Note: "sling runs under windows-amd64 emulation"}
	if len(plan.Steps) != 1 || !equalStep(plan.Steps[0], want) {
		t.Fatalf("steps = %+v", plan.Steps)
	}
	if _, err := m.open(Options{Platform: WindowsARM64}).Sync(t.Context(), SyncOptions{Tools: []string{"sling"}, Locked: true}); err != nil {
		t.Fatal(err)
	}
	if got := m.out("installs"); got != "github:slingdata-io/sling-cli@1.6.8\n" {
		t.Fatalf("installs = %q", got)
	}
	lock := readFile(t, filepath.Join(m.home, "cache", "mise", "root", "mise.lock"))
	if !strings.Contains(lock, `'platforms.windows-arm64'`) || !strings.Contains(lock, "sling_windows_amd64.zip") {
		t.Fatalf("mise.lock has no emulated asset:\n%s", lock)
	}
}

func TestChocoNeedsRoot(t *testing.T) {
	t.Parallel()
	m := newWindowsMachine(t)
	m.bin.Program("choco", `echo "$*" >>"$FAKE_DIR/.out/choco"; exit 0`)
	plan, err := m.open(Options{Platform: WindowsAMD64}).Plan(t.Context(), SyncOptions{Tools: []string{"wezterm"}, Locked: true})
	if err != nil {
		t.Fatal(err)
	}
	want := Step{Tool: "wezterm", Action: ActionNeedsRoot, Version: "2024.2", Source: "system", Manager: "chocolatey",
		Argv: []string{"choco", "install", "wezterm", "--version", "2024.2", "-y"}}
	if len(plan.Steps) != 1 || !equalStep(plan.Steps[0], want) {
		t.Fatalf("steps = %+v", plan.Steps)
	}
	out, err := m.open(Options{Platform: WindowsAMD64}).RunStub(t.Context(), "wezterm")
	if err != nil {
		t.Fatal(err)
	}
	line := "agent-toolbed: wezterm needs Chocolatey, and agent-toolbed never starts an admin process. Run in an admin terminal:\n  choco install wezterm --version 2024.2 -y"
	if out.Exit != ExitNotFound || out.Line != line {
		t.Fatalf("outcome = %+v", out)
	}
	if strings.Contains(m.out("choco"), "install") {
		t.Fatalf("stub ran choco: %q", m.out("choco"))
	}
}

// newWindowsMachine has the tools of emulatedLock and a fake mise.
func newWindowsMachine(t *testing.T) *fakeMachine {
	t.Helper()
	m := newFakeMachine(t)
	m.fakeMise(fakeMiseLock)
	m.miseBin.File("cmd.github-slingdata-io-sling-cli", "sling")
	m.write(filepath.Join(m.home, "toolbed.yaml"), "version: 1\ntools:\n  sling:\n  wezterm:\n")
	m.write(filepath.Join(m.home, "toolbed.lock"), emulatedLock)
	return m
}
