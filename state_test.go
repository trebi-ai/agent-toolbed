package toolbed

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/trebi-ai/agent-toolbed/mcpauth"
	"github.com/trebi-ai/agent-toolbed/statepack"
)

const rootStateConfig = `version: 1
tools:
  jq:
  sling:
    state: {path: ~/.sling, skip: [bin]}
`

const rootStateLock = `version: 1
tools:
  sling:
    version: 1.6.8
    source: github:slingdata-io/sling-cli
`

func TestStatePackFile(t *testing.T) {
	t.Parallel()
	m := newStateMachine(t)
	b := m.open(Options{Asker: yesAsker{}})
	out := filepath.Join(m.root, "state.tgz")
	if _, err := b.StatePackFile(t.Context(), StateOptions{Tools: []string{"sling"}}, out); err != nil {
		t.Fatal(err)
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

	big := filepath.Join(m.user, ".sling", "big")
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
	out2 := filepath.Join(m.root, "big.tgz")
	_, err = m.open(Options{Asker: &noAsker{}}).StatePackFile(t.Context(), StateOptions{Tools: []string{"sling"}}, out2)
	if err == nil || !strings.Contains(err.Error(), "stopped") {
		t.Fatalf("err = %v", err)
	}
	if _, serr := os.Stat(out2); serr == nil {
		t.Fatal("wrote the archive after no")
	}
	if err := os.Remove(big); err != nil {
		t.Fatal(err)
	}

	dir := filepath.Join(m.root, "outdir")
	if err := os.MkdirAll(filepath.Join(dir, "x"), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := b.StatePackFile(t.Context(), StateOptions{Tools: []string{"sling"}}, dir); err == nil {
		t.Fatal("pack to a folder succeeds")
	}
	if _, serr := os.Stat(dir + ".partial"); serr == nil {
		t.Fatal("the .partial file stays after an error")
	}
}

func TestStateUnpack(t *testing.T) {
	t.Parallel()
	src := newStateMachine(t)
	out := filepath.Join(src.root, "state.tgz")
	if _, err := src.open(Options{Asker: yesAsker{}}).StatePackFile(t.Context(), StateOptions{Tools: []string{"sling"}}, out); err != nil {
		t.Fatal(err)
	}
	dst := newFakeMachine(t)
	dst.write(filepath.Join(dst.home, "toolbed.lock"), "version: 1\ntools:\n  jq:\n    version: \"1.7\"\n    source: system\n")
	f, err := os.Open(out)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	b := dst.open(Options{})
	rep, err := b.StateUnpack(t.Context(), f, UnpackOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if rep.Result == nil || rep.Result.Written == 0 {
		t.Fatalf("report = %+v", rep)
	}
	got, err := os.ReadFile(filepath.Join(dst.user, ".sling", "env.yaml"))
	if err != nil || string(got) != "secret: 1\n" {
		t.Fatalf("env = %q %v", got, err)
	}
	lock, err := os.ReadFile(filepath.Join(dst.home, "toolbed.lock"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(lock), "sling:") || !strings.Contains(string(lock), `version: "1.7"`) {
		t.Fatalf("lock =\n%s", lock)
	}
	if len(rep.Lock.Added) != 1 || rep.Lock.Added[0].Tool != "sling" || len(rep.Next) == 0 {
		t.Fatalf("report = %+v", rep)
	}
}

func newStateMachine(t *testing.T) *fakeMachine { //nolint:funcorder // helper after the tests
	t.Helper()
	m := newFakeMachine(t)
	m.write(filepath.Join(m.home, "toolbed.yaml"), rootStateConfig)
	m.write(filepath.Join(m.home, "toolbed.lock"), rootStateLock)
	m.write(filepath.Join(m.user, ".sling", "env.yaml"), "secret: 1\n")
	m.write(filepath.Join(m.user, ".sling", "bin", "sling"), "binary")
	return m
}

func TestStatePlanListsStoreLogins(t *testing.T) {
	t.Parallel()
	m := newFakeMachine(t)
	m.write(filepath.Join(m.home, "toolbed.yaml"), `version: 1
tools:
  linear:
    mcp: {url: https://mcp.linear.app/mcp, auth: oauth}
`)
	b := m.open(Options{})
	st, err := b.store()
	if err != nil {
		t.Fatal(err)
	}
	key, _ := mcpauth.KeyFor("https://mcp.linear.app/mcp")
	if err := st.Save(key, mcpauth.Record{Tool: "linear", Token: &mcpauth.Token{
		AccessToken: "a", RefreshToken: "r", Expiry: time.Now().Add(time.Hour)}}); err != nil {
		t.Fatal(err)
	}
	sp, err := m.open(Options{}).StatePlan(t.Context(), StateOptions{Tools: []string{"linear"}})
	if err != nil {
		t.Fatal(err)
	}
	if sp.Plan == nil || len(sp.Plan.Logins) != 1 {
		t.Fatalf("plan = %+v", sp.Plan)
	}
	l := sp.Plan.Logins[0]
	if l.Tool != "linear" || l.Store != statepack.StoreToolbed || l.Detail != "file" || !l.Found || l.Command != "toolbed login linear" {
		t.Fatalf("login = %+v", l)
	}
}
