package cli

import (
	"bytes"
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/trebi-ai/agent-toolbed/statepack"
)

var updateContract = flag.Bool("update", false, "write the contract files again")

// stateConfig declares sling with state, jq and gh with none.
const stateConfig = `version: 1
tools:
  gh:
  jq:
  sling:
    state: {path: ~/.sling, skip: [bin]}
`

// stateLock is the lock of the machine that packs.
const stateLock = `version: 1
tools:
  jq:
    version: "1.6"
    source: system
  sling:
    version: 1.6.8
    source: github:slingdata-io/sling-cli
`

func TestStatePackNeedsFile(t *testing.T) {
	t.Parallel()
	m, needs := stateMachine(t)
	out := filepath.Join(m.root, "ocral.tgz")
	code, stdout, errOut := m.run("state", "pack", "--needs", needs, "-o", out)
	if code != 0 {
		t.Fatalf("code %d, %s %s", code, stdout, errOut)
	}
	want := "sling  ~/.sling  10 B  skipped bin 6 B\njq     no state\n" +
		"$TMP/ocral.tgz holds logins and secrets of these tools. Send it only over a private channel.\n"
	if stdout != want {
		t.Fatalf("stdout =\n%s\nwant\n%s", stdout, want)
	}
	man := readArchive(t, out).Manifest()
	if len(man.Items) != 1 || man.Items[0].Tool != "sling" || man.NeedsFile != "~/repo/.agent-toolbed.yaml" ||
		strings.Join(man.Needs, ",") != "sling,jq" {
		t.Fatalf("manifest = %+v", man)
	}
}

func TestStatePackMode0600(t *testing.T) {
	t.Parallel()
	m, _ := stateMachine(t)
	out := filepath.Join(m.root, "state.tgz")
	if code, _, errOut := m.run("state", "pack", "sling", "-o", out); code != 0 {
		t.Fatalf("code %d, %s", code, errOut)
	}
	fi, err := os.Stat(out)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o600 {
		t.Fatalf("mode = %v", fi.Mode())
	}
	if _, err := os.Stat(out + ".partial"); err == nil {
		t.Fatal("the .partial file stays")
	}
	if code, _, _ := m.run("state", "pack", "sling"); code != ExitUsage {
		t.Fatalf("no -o: code %d", code)
	}
}

func TestStateUnpackAddsLockEntries(t *testing.T) {
	t.Parallel()
	src, needs := stateMachine(t)
	dst := newMachine(t)
	dstLock := filepath.Join(dst.root, "home", "toolbed.lock")
	if err := os.MkdirAll(filepath.Dir(dstLock), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dstLock, []byte("version: 1\ntools:\n  jq:\n    version: \"1.7\"\n    source: system\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	code, out, errOut := moveTo(t, src, dst, needs)
	if code != 0 {
		t.Fatalf("unpack: code %d, %s %s", code, out, errOut)
	}
	lock, err := os.ReadFile(dstLock)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(lock), "sling:") || !strings.Contains(string(lock), `version: "1.7"`) {
		t.Fatalf("lock =\n%s", lock)
	}
	for _, w := range []string{"✓ lock: added sling 1.6.8\n", "! lock differs: jq 1.7 vs 1.6; run agent-toolbed pin or sync\n",
		"! sling is not declared here: agent-toolbed add sling\n"} {
		if !strings.Contains(out, w) {
			t.Errorf("output has no %q:\n%s", w, out)
		}
	}
	got, err := os.ReadFile(filepath.Join(dst.env["HOME"], ".sling", "env.yaml"))
	if err != nil || string(got) != "secret: 1\n" {
		t.Fatalf("env.yaml = %q %v", got, err)
	}
	if _, err := os.Stat(filepath.Join(dst.env["HOME"], ".sling", "bin")); err == nil {
		t.Fatal("the skipped bin is on the new machine")
	}
}

func TestStateUnpackNextStep(t *testing.T) {
	t.Parallel()
	src, needs := stateMachine(t)
	if err := os.WriteFile(needs, []byte("needs: [sling, jq, gh]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	dst := newMachine(t)
	code, out, errOut := moveTo(t, src, dst, needs)
	if code != 0 {
		t.Fatalf("unpack: code %d, %s %s", code, out, errOut)
	}
	want := "Next: agent-toolbed sync --locked --needs ~/repo/.agent-toolbed.yaml\nThen: gh auth login\n"
	if !strings.HasSuffix(out, want) || !strings.Contains(out, "gh     keychain → log in again on this machine (gh auth login)") {
		t.Fatalf("output =\n%s", out)
	}
	code, out, _ = moveTo(t, src, dst, needs, "--dry-run")
	if code != 0 || !strings.Contains(out, "dry run: would write 0 files") {
		t.Fatalf("second dry run: code %d,\n%s", code, out)
	}
}

func TestStatePackAsksWhenLarge(t *testing.T) {
	t.Parallel()
	m, _ := stateMachine(t)
	big := filepath.Join(m.env["HOME"], ".sling", "big")
	f, err := os.Create(big)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Truncate(statepack.LargeBytes + 1); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(m.root, "big.tgz")
	code, stdout, errOut := m.run("state", "pack", "sling", "-o", out)
	if code != ExitUsage || !strings.Contains(errOut, "--yes") || !strings.Contains(stdout, "! the pack holds") {
		t.Fatalf("code %d, %s %s", code, stdout, errOut)
	}
	if _, err := os.Stat(out); err == nil {
		t.Fatal("wrote the archive with no answer")
	}
}

func TestStateLsAndReadOnly(t *testing.T) {
	t.Parallel()
	m, _ := stateMachine(t)
	code, out, errOut := m.run("state", "ls")
	want := "sling  ~/.sling  10 B  skipped bin 6 B\ngh     keychain → log in again on the new machine (gh auth login)\n"
	if code != 0 || out != want {
		t.Fatalf("ls: code %d,\n%s\nwant\n%s%s", code, out, want, errOut)
	}
	m.env["AGENT_TOOLBED_READ_ONLY"] = "1"
	if code, _, errOut := m.run("state", "pack", "-o", filepath.Join(m.root, "x.tgz")); code != ExitError || !strings.Contains(errOut, "read-only") {
		t.Fatalf("read-only pack: code %d, %s", code, errOut)
	}
	if code, _, _ := m.run("state", "ls"); code != 0 {
		t.Fatal("read-only ls fails")
	}
}

func TestStatePlanContract(t *testing.T) {
	t.Parallel()
	m, needs := stateMachine(t)
	if err := os.WriteFile(needs, []byte("needs: [sling, jq, gh]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	code, out, errOut := m.run("state", "pack", "--needs", needs, "--dry-run", "--json")
	if code != 0 {
		t.Fatalf("code %d, %s", code, errOut)
	}
	got := []byte(strings.ReplaceAll(out, "$TMP/user", "/home/user"))
	file := filepath.Join("..", "contract", "state-plan.v1.json")
	if *updateContract {
		if err := os.WriteFile(file, got, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("plan =\n%s\nwant\n%s", got, want)
	}
}

// stateMachine is a machine with stateConfig, stateLock, a ~/.sling folder
// and a needs file with sling and jq. It gives the path of the needs file.
func stateMachine(t *testing.T) (*machine, string) {
	t.Helper()
	m := newMachine(t)
	m.loginGOOS = "darwin"
	m.bin.Program("security", "exit 0")
	user := m.env["HOME"]
	files := map[string]string{
		filepath.Join(m.root, "home", "toolbed.yaml"):      stateConfig,
		filepath.Join(m.root, "home", "toolbed.lock"):      stateLock,
		filepath.Join(user, ".sling", "env.yaml"):          "secret: 1\n",
		filepath.Join(user, ".sling", "bin", "sling"):      "binary",
		filepath.Join(user, "repo", ".agent-toolbed.yaml"): "needs: [sling, jq]\n",
	}
	for p, text := range files {
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return m, filepath.Join(user, "repo", ".agent-toolbed.yaml")
}

func readArchive(t *testing.T, p string) *statepack.Archive {
	t.Helper()
	f, err := os.Open(p)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	a, err := statepack.OpenArchive(f)
	if err != nil {
		t.Fatal(err)
	}
	return a
}

// moveTo packs on src with -o - and unpacks the output on dst from stdin.
// unpack are the flags of unpack.
func moveTo(t *testing.T, src, dst *machine, needs string, unpack ...string) (int, string, string) {
	t.Helper()
	code, archive, errOut := src.run("state", "pack", "--needs", needs, "-o", "-")
	if code != 0 || !strings.Contains(errOut, "The archive holds logins") {
		t.Fatalf("pack: code %d, %s", code, errOut)
	}
	dst.stdin = archive
	return dst.run(append(append([]string{"state", "unpack"}, unpack...), "-")...)
}
