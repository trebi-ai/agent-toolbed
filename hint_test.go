package toolbed

import (
	"path/filepath"
	"slices"
	"testing"
)

func TestHintNeverInstalls(t *testing.T) {
	t.Parallel()
	m := newPlanMachine(t)
	m.write(filepath.Join(m.home, "toolbed.yaml"), "version: 1\ntools:\n  jq:\n")
	m.miseBin.File("registry.ffmpeg", "aqua:FFmpeg/FFmpeg asdf:x/ffmpeg\n")
	m.bin.File("policy", "ffmpeg:\n  Installed: (none)\n  Candidate: 7:6.1.1-3ubuntu5\n  Version table:\n")
	m.bin.Program("apt-cache", `[ "$1 $2" = "policy ffmpeg" ] && /bin/cat "$FAKE_DIR/.out/policy"; exit 0`)
	m.bin.Program("apt-get", `echo "$*" >"$FAKE_DIR/.out/apt-get"; exit 1`)
	h, err := m.open(Options{Platform: LinuxAMD64}).Hint(t.Context(), "ffmpeg")
	if err != nil {
		t.Fatal(err)
	}
	if m.out("brew-install") != "" || m.out("apt-get") != "" || m.out("installs") != "" {
		t.Fatal("a hint installed a package")
	}
	want := []string{
		"ffmpeg is not in your toolbed. Found: aqua (FFmpeg/FFmpeg), apt ffmpeg 7:6.1.1-3ubuntu5, brew ffmpeg 7.1",
		"  agent-toolbed add ffmpeg && agent-toolbed sync",
	}
	if got := h.Text("agent-toolbed"); !slices.Equal(got, want) {
		t.Fatalf("text =\n%q\nwant\n%q", got, want)
	}
}

func TestHintNoDownload(t *testing.T) {
	t.Parallel()
	m := newPlanMachine(t)
	m.mise = ""
	h, err := m.open(Options{}).Hint(t.Context(), "nope")
	if err != nil {
		t.Fatal(err)
	}
	if h.Registry || len(h.Found) != 0 {
		t.Fatalf("hint = %+v", h)
	}
	if got := h.Text("agent-toolbed"); got[0] != "nope is not in your toolbed." {
		t.Fatalf("text = %q", got)
	}
	d, err := m.open(Options{}).Hint(t.Context(), "jq")
	if err != nil || !d.Declared {
		t.Fatalf("declared hint = %+v, %v", d, err)
	}
}
