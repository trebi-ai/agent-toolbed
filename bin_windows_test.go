//go:build windows

package toolbed

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/trebi-ai/agent-toolbed/internal/shimfile"
)

func TestBinLinkWindows(t *testing.T) {
	t.Parallel()
	b := newWinBin(t, []byte("shim"))
	target := `C:\tools\jq\jq.exe`
	if err := b.Link("jq", target); err != nil {
		t.Fatal(err)
	}
	exe, err := os.Stat(b.path("jq", ".exe"))
	if err != nil {
		t.Fatal(err)
	}
	if shim, _ := os.Stat(b.shimPath()); !os.SameFile(exe, shim) {
		t.Fatal("jq.exe is not a hard link to the shim")
	}
	entries, err := b.Entries()
	if err != nil || len(entries) != 1 || entries[0] != (BinEntry{Command: "jq", Target: target}) {
		t.Fatalf("entries = %+v, %v", entries, err)
	}
	if got, ok := b.target("jq"); !ok || got != target {
		t.Fatalf("target = %q", got)
	}
	if err := b.Link("jq", `C:\tools\jq.exe`); err != nil {
		t.Fatal(err)
	}
	if got, _ := b.target("jq"); got != `C:\tools\jq.exe` {
		t.Fatalf("target after a new link = %q", got)
	}
	if err := b.Remove("jq"); err != nil {
		t.Fatal(err)
	}
	if entries, _ := b.Entries(); len(entries) != 0 {
		t.Fatalf("entries after Remove = %+v", entries)
	}
}

func TestBinStubWindows(t *testing.T) {
	t.Parallel()
	b := newWinBin(t, []byte("shim"))
	if err := b.Stub("convert", "imagemagick"); err != nil {
		t.Fatal(err)
	}
	entries, err := b.Entries()
	if err != nil || len(entries) != 1 || entries[0] != (BinEntry{Command: "convert", Tool: "imagemagick", Stub: true}) {
		t.Fatalf("entries = %+v, %v", entries, err)
	}
	s, err := shimfile.Read(b.path("convert", shimfile.Ext))
	if err != nil || s.Toolbed != b.self[0] || s.Stub != "stub" {
		t.Fatalf("sidecar = %+v, %v", s, err)
	}
}

func TestBinCmdTarget(t *testing.T) {
	t.Parallel()
	b := newWinBin(t, []byte("shim"))
	target := `C:\Users\u\AppData\Roaming\npm\tsc.cmd`
	if err := b.Link("tsc", target); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(b.path("tsc", ".cmd"))
	if err != nil || string(data) != forwarderMarker+"\r\n@\""+target+"\" %*\r\n" {
		t.Fatalf("tsc.cmd = %q, %v", data, err)
	}
	if fileExists(b.path("tsc", ".exe")) || fileExists(b.path("tsc", shimfile.Ext)) {
		t.Fatal("a .cmd target has a shim")
	}
	if entries, _ := b.Entries(); len(entries) != 1 || entries[0].Target != target {
		t.Fatalf("entries = %+v", entries)
	}
}

func TestBinForeignFiles(t *testing.T) {
	t.Parallel()
	b := newWinBin(t, []byte("shim"))
	if err := os.MkdirAll(b.dir, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"mine.exe", "tool.cmd", "notes.txt"} {
		if err := os.WriteFile(filepath.Join(b.dir, f), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	entries, err := b.Entries()
	if err != nil || len(entries) != 3 {
		t.Fatalf("entries = %+v, %v", entries, err)
	}
	for _, e := range entries {
		if e.Target != "" || e.Stub {
			t.Errorf("a foreign file reads as ours: %+v", e)
		}
	}
}

func TestBinRemoveLocked(t *testing.T) {
	t.Parallel()
	ping, err := os.ReadFile(filepath.Join(os.Getenv("SystemRoot"), "System32", "PING.EXE"))
	if err != nil {
		t.Skip(err)
	}
	b := newWinBin(t, ping)
	if err := b.Link("p", `C:\nope.exe`); err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), b.path("p", ".exe"), "-n", "20", "127.0.0.1")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cmd.Process.Kill(); _ = cmd.Wait() }()
	time.Sleep(300 * time.Millisecond)
	if err := b.Remove("p"); err != nil {
		t.Fatal(err)
	}
	if fileExists(b.path("p", ".exe")) {
		t.Fatal("p.exe stays")
	}
	// Windows 11 can delete the name of a running hard link. Then the
	// trash stays empty.
	des, _ := os.ReadDir(b.trashDir())
	if len(des) > 1 {
		t.Fatalf("trash = %v", des)
	}
	t.Logf("trash has %d files", len(des))
	// A new link while the old shim runs works too.
	if err := b.Link("p", `C:\nope.exe`); err != nil {
		t.Fatal(err)
	}
}

func TestBinRefreshShim(t *testing.T) {
	t.Parallel()
	b := newWinBin(t, []byte("shim 1"))
	if err := b.Link("jq", `C:\jq.exe`); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(filepath.Dir(b.self[0]), ShimProgram), []byte("shim 2"), 0o700); err != nil {
		t.Fatal(err)
	}
	if ok, err := b.shimCurrent(); err != nil || ok {
		t.Fatalf("shimCurrent = %v, %v", ok, err)
	}
	b.prepare()
	if data, _ := os.ReadFile(b.path("jq", ".exe")); string(data) != "shim 2" {
		t.Fatalf("jq.exe = %q", data)
	}
	if ok, _ := b.shimCurrent(); !ok {
		t.Fatal("the shim is old after prepare")
	}
}

// newWinBin gives a bin folder and a self program with a shim program
// next to it. The shim is a copy of src.
func newWinBin(t *testing.T, src []byte) Bin {
	t.Helper()
	root := t.TempDir()
	self := filepath.Join(root, "prog", "agent-toolbed.exe")
	if err := os.MkdirAll(filepath.Dir(self), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{self, filepath.Join(root, "prog", ShimProgram)} {
		if err := os.WriteFile(p, src, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	return NewBin(filepath.Join(root, "bin"), []string{self})
}
