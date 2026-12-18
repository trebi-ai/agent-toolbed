package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/trebi-ai/agent-toolbed/mcpauth"
)

func TestCLIMCPExec(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	m.bin.Program("fake-mcp", `echo "TOKEN=$GITHUB_TOKEN"`)
	writeCLIConfig(t, m, `version: 1
tools:
  gh:
    mcp:
      command: [fake-mcp, stdio]
      env: [GITHUB_TOKEN]
`)
	st, err := mcpauth.OpenStore(filepath.Join(m.root, "home", "mcpauth"), mcpauth.StoreOptions{Backend: mcpauth.BackendFile})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetEnv("gh", "GITHUB_TOKEN", "stored-value"); err != nil {
		t.Fatal(err)
	}
	m.realExec = true
	code, out, errOut := m.run("mcp", "exec", "gh")
	if code != 0 || out != "TOKEN=stored-value\n" || errOut != "" {
		t.Fatalf("mcp exec: code %d, stdout %q, stderr %q", code, out, errOut)
	}
}

func TestCLIMCPExecMissing(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	m.bin.Program("fake-mcp", "exit 0")
	writeCLIConfig(t, m, `version: 1
tools:
  gh:
    mcp:
      command: [fake-mcp, stdio]
      env: [GITHUB_TOKEN]
`)
	code, out, errOut := m.run("mcp", "exec", "gh")
	if code != ExitError || out != "" || !strings.Contains(errOut, "GITHUB_TOKEN") || !strings.Contains(errOut, "toolbed login gh") {
		t.Fatalf("mcp exec missing: code %d, stdout %q, stderr %q", code, out, errOut)
	}
}

func TestCLIMCPLsJSON(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	writeCLIConfig(t, m, `version: 1
tools:
  slack-cli:
    mcp:
      command: [slack-cli, mcp]
  github-mcp:
    mcp:
      command: [github-mcp-server, stdio]
      env: [GITHUB_TOKEN]
  linear:
    mcp:
      url: https://mcp.linear.app/mcp
      auth: oauth
  example:
    mcp:
      url: https://api.example.com/mcp
      auth: bearer
      env: [EXAMPLE_KEY]
  plain:
    mcp:
      url: https://example.com/mcp
`)
	code, out, errOut := m.run("mcp", "ls", "--json")
	if code != 0 || errOut != "" {
		t.Fatalf("mcp ls: code %d, stdout %q, stderr %q", code, out, errOut)
	}
	file := filepath.Join("testdata", "mcp-ls.golden.json")
	if *updateContract {
		if err := os.WriteFile(file, []byte(out), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	if out != string(want) {
		t.Fatalf("mcp ls JSON =\n%s\nwant\n%s", out, want)
	}
}

func TestCLIToken(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	writeCLIConfig(t, m, `version: 1
tools:
  gh:
    mcp:
      command: [github-mcp-server, stdio]
      env: [GITHUB_TOKEN]
  linear:
    mcp:
      url: https://mcp.linear.app/mcp
      auth: oauth
`)
	m.env["GITHUB_TOKEN"] = "token-value"
	code, out, errOut := m.run("token", "gh")
	if code != 0 || out != "token-value\n" || errOut != "" {
		t.Fatalf("token: code %d, stdout %q, stderr %q", code, out, errOut)
	}
	code, out, errOut = m.run("token", "linear")
	if code != ExitError || out != "" || !strings.Contains(errOut, "toolbed mcp login linear") {
		t.Fatalf("token no login: code %d, stdout %q, stderr %q", code, out, errOut)
	}
}

func TestCLIMCPStatusJSON(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	writeCLIConfig(t, m, `version: 1
tools:
  linear:
    mcp:
      url: https://mcp.linear.app/mcp
      auth: oauth
  notion:
    mcp:
      url: https://mcp.notion.com/mcp
      auth: oauth
  ended:
    mcp:
      url: https://mcp.ended.example/mcp
      auth: oauth
`)
	st, err := mcpauth.OpenStore(filepath.Join(m.root, "home", "mcpauth"), mcpauth.StoreOptions{Backend: mcpauth.BackendFile})
	if err != nil {
		t.Fatal(err)
	}
	expiry := time.Date(2099, 1, 2, 11, 42, 0, 0, time.UTC)
	endedAt := time.Date(2026, 12, 18, 9, 30, 0, 0, time.UTC)
	linearKey, _ := mcpauth.KeyFor("https://mcp.linear.app/mcp")
	if err := st.Save(linearKey, mcpauth.Record{
		Tool: "linear",
		Server: &mcpauth.Server{
			Resource: "https://mcp.linear.app/mcp", Issuer: "https://auth.linear.app",
			AuthURL: "https://auth.linear.app/authorize", TokenURL: "https://auth.linear.app/token",
			RegisterURL: "https://auth.linear.app/register",
		},
		Client: &mcpauth.Registration{Kind: mcpauth.RegDCR, ID: "client-linear", Issuer: "https://auth.linear.app"},
		Token: &mcpauth.Token{
			AccessToken: "access", RefreshToken: "refresh", TokenType: "Bearer",
			Expiry: expiry, Scopes: []string{"read"},
		},
	}); err != nil {
		t.Fatal(err)
	}
	endedKey, _ := mcpauth.KeyFor("https://mcp.ended.example/mcp")
	if err := st.Save(endedKey, mcpauth.Record{
		Tool: "ended",
		Server: &mcpauth.Server{
			Resource: "https://mcp.ended.example/mcp", Issuer: "https://auth.ended.example",
			AuthURL: "https://auth.ended.example/authorize", TokenURL: "https://auth.ended.example/token",
			RegisterURL: "https://auth.ended.example/register",
		},
		Client: &mcpauth.Registration{Kind: mcpauth.RegDCR, ID: "client-ended", Issuer: "https://auth.ended.example"},
		Ended:  &mcpauth.Ended{At: endedAt, Reason: "the server refused the refresh"},
	}); err != nil {
		t.Fatal(err)
	}
	code, out, errOut := m.run("mcp", "status", "--json")
	if code != 0 {
		t.Fatalf("status: code %d, %s %s", code, out, errOut)
	}
	got := []byte(out)
	file := filepath.Join("..", "contract", "mcp-status.v1.json")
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
		t.Fatalf("status JSON =\n%s\nwant\n%s", got, want)
	}
}

func TestCLIMCPConnectStdout(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		b, _ := io.ReadAll(r.Body)
		var m struct {
			ID json.RawMessage `json:"id"`
		}
		_ = json.Unmarshal(b, &m)
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"result":{"ok":true}}`, m.ID)
	}))
	t.Cleanup(srv.Close)
	m := newMachine(t)
	writeCLIConfig(t, m, fmt.Sprintf(`version: 1
tools:
  probe:
    mcp:
      url: %q
      auth: bearer
      env: [PROBE_TOKEN]
`, srv.URL))
	m.env["PROBE_TOKEN"] = "probe-secret"
	m.stdin = `{"jsonrpc":"2.0","id":1,"method":"initialize"}` + "\n"
	code, out, errOut := m.run("mcp", "connect", "probe")
	if code != 0 || errOut != "" {
		t.Fatalf("connect: code %d, stdout %q, stderr %q", code, out, errOut)
	}
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if len(lines) != 1 || lines[0] == "" {
		t.Fatalf("stdout = %q", out)
	}
	for _, line := range lines {
		var msg struct {
			JSONRPC string          `json:"jsonrpc"`
			ID      json.RawMessage `json:"id"`
			Result  json.RawMessage `json:"result"`
		}
		if err := json.Unmarshal([]byte(line), &msg); err != nil || msg.JSONRPC != "2.0" || len(msg.ID) == 0 || len(msg.Result) == 0 {
			t.Fatalf("stdout line = %q, %v", line, err)
		}
	}
}

func writeCLIConfig(t *testing.T, m *machine, text string) {
	t.Helper()
	p := filepath.Join(m.root, "home", "toolbed.yaml")
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}
