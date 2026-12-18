package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/trebi-ai/agent-toolbed/mcpauth"
)

func TestCLILoginJSON(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	writeCLIConfig(t, m, `version: 1
tools:
  github-mcp:
    mcp:
      command: [github-mcp-server, stdio]
      env: [GH_TOKEN]
  linear:
    mcp: {url: https://mcp.linear.app/mcp, auth: oauth}
  slack-cli:
    login: [slack-cli, auth, import]
    check: [slack-cli, auth, status]
  sling:
    check: [sling, conns, list]
`)
	m.env["GH_TOKEN"] = "secret-value"
	m.bin.Program("sling", "echo '6 connections'; exit 0\n")
	m.bin.Program("slack-cli", `case "$1 $2" in
"auth status") if [ -f "$FAKE_DIR/slack-ran" ]; then echo "2 workspaces"; exit 0; fi; echo "no login"; exit 1;;
"auth import") echo x >"$FAKE_DIR/slack-ran"; exit 0;;
*) exit 2;;
esac
`)
	st, err := mcpauth.OpenStore(filepath.Join(m.root, "home", "mcpauth"), mcpauth.StoreOptions{Backend: mcpauth.BackendFile})
	if err != nil {
		t.Fatal(err)
	}
	key, err := mcpauth.KeyFor("https://mcp.linear.app/mcp")
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Save(key, mcpauth.Record{Tool: "linear", Ended: &mcpauth.Ended{
		At: time.Date(2026, 12, 18, 9, 30, 0, 0, time.UTC), Reason: "the server refused the refresh"}}); err != nil {
		t.Fatal(err)
	}
	code, out, errOut := m.run("login", "--json", "--yes")
	if code != 0 {
		t.Fatalf("login: code %d, %s %s", code, out, errOut)
	}
	got := []byte(out)
	file := filepath.Join("..", "contract", "login-result.v1.json")
	if *updateContract {
		if err := os.WriteFile(file, got, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(want) {
		t.Fatalf("login JSON =\n%s\nwant\n%s", got, want)
	}
}

func TestCLISyncLoginsToDo(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	writeCLIConfig(t, m, `version: 1
tools:
  jq:
  slack-cli:
    login: [slack-cli, auth, login]
    check: [slack-cli, auth, status]
`)
	code, out, errOut := m.run("sync", "--dry-run")
	if code != 0 {
		t.Fatalf("sync: code %d, %s %s", code, out, errOut)
	}
	if !strings.HasSuffix(out, "! logins to do: 1 → toolbed login\n") {
		t.Fatalf("output =\n%s", out)
	}
}
