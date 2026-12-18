package toolbed

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/trebi-ai/agent-toolbed/internal/fakebin"
	"github.com/trebi-ai/agent-toolbed/mcpauth"
	"github.com/trebi-ai/agent-toolbed/mcpauth/mcpauthtest"
)

type loginAsker struct {
	mu       sync.Mutex
	confirm  bool
	confirms int
	opens    int
	open     func(ctx context.Context, url string) error
}

func (a *loginAsker) Confirm(context.Context, Question) (bool, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.confirms++
	return a.confirm, nil
}

func (a *loginAsker) Choose(context.Context, Question, []Option) ([]string, error) {
	return nil, nil
}

func (a *loginAsker) Secret(context.Context, Question) (string, error) { return "", nil }

func (a *loginAsker) OpenURL(ctx context.Context, url string) error {
	a.mu.Lock()
	a.opens++
	fn := a.open
	a.mu.Unlock()
	if fn != nil {
		return fn(ctx, url)
	}
	return nil
}

func (a *loginAsker) counts() (confirms, opens int) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.confirms, a.opens
}

func (a *loginAsker) reset() {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.confirms, a.opens = 0, 0
}

func TestMCPLoginAsks(t *testing.T) {
	t.Parallel()
	fake := mcpauthtest.New(t, mcpauthtest.Options{DCR: true})
	m := newFakeMachine(t)
	m.write(filepath.Join(m.home, "toolbed.yaml"), oauthConfig(fake.MCPURL(), "linear"))
	ask := &loginAsker{confirm: true, open: playBrowser(fake)}
	b := m.open(Options{HTTPClient: fake.Client(), Asker: ask})
	st, err := b.Logins().MCPLogin(t.Context(), "linear", MCPLoginOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if !st.LoggedIn || st.ClientKind != mcpauth.RegDCR {
		t.Fatalf("status = %+v", st)
	}
	confirms, opens := ask.counts()
	if confirms != 1 || opens != 1 {
		t.Fatalf("confirms = %d, opens = %d", confirms, opens)
	}
	key, err := mcpauth.KeyFor(fake.MCPURL())
	if err != nil {
		t.Fatal(err)
	}
	stStore, err := b.store()
	if err != nil {
		t.Fatal(err)
	}
	if rec, err := stStore.Load(key); err != nil || rec.Token == nil {
		t.Fatalf("store record = %+v, %v", rec, err)
	}

	fake2 := mcpauthtest.New(t, mcpauthtest.Options{DCR: true})
	m2 := newFakeMachine(t)
	m2.write(filepath.Join(m2.home, "toolbed.yaml"), oauthConfig(fake2.MCPURL(), "linear"))
	ask2 := &loginAsker{confirm: false}
	b2 := m2.open(Options{HTTPClient: fake2.Client(), Asker: ask2})
	if _, err := b2.Logins().MCPLogin(t.Context(), "linear", MCPLoginOptions{}); err != nil {
		t.Fatal(err)
	}
	stStore2, err := b2.store()
	if err != nil {
		t.Fatal(err)
	}
	key2, _ := mcpauth.KeyFor(fake2.MCPURL())
	if _, err := stStore2.Load(key2); !errors.Is(err, mcpauth.ErrNoRecord) {
		t.Fatalf("confirm no stored a record: %v", err)
	}
}

func TestMCPLoginReadOnly(t *testing.T) {
	t.Parallel()
	fake := mcpauthtest.New(t, mcpauthtest.Options{DCR: true})
	m := newFakeMachine(t)
	m.write(filepath.Join(m.home, "toolbed.yaml"), oauthConfig(fake.MCPURL(), "linear"))
	b := m.open(Options{HTTPClient: fake.Client(), Asker: &loginAsker{confirm: true}, ReadOnly: true})
	if _, err := b.Logins().MCPLogin(t.Context(), "linear", MCPLoginOptions{}); !errors.Is(err, ErrReadOnly) {
		t.Fatalf("err = %v, want ErrReadOnly", err)
	}
}

func TestTokenOAuth(t *testing.T) {
	t.Parallel()
	fake := mcpauthtest.New(t, mcpauthtest.Options{DCR: true, AccessTTL: 30 * time.Second})
	m := newFakeMachine(t)
	m.write(filepath.Join(m.home, "toolbed.yaml"), oauthConfig(fake.MCPURL(), "linear"))
	ask := &loginAsker{confirm: true, open: playBrowser(fake)}
	b := m.open(Options{HTTPClient: fake.Client(), Asker: ask})
	if _, err := b.Logins().MCPLogin(t.Context(), "linear", MCPLoginOptions{}); err != nil {
		t.Fatal(err)
	}
	tok, err := b.Logins().Token(t.Context(), "linear", TokenOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if tok.Value == "" || tok.Expires.IsZero() || fake.Refreshes() != 1 {
		t.Fatalf("token = %+v, refreshes = %d", tok, fake.Refreshes())
	}
}

func TestTokenEnvOrder(t *testing.T) {
	t.Parallel()
	m := newFakeMachine(t)
	m.write(filepath.Join(m.home, "toolbed.yaml"), `version: 1
tools:
  gh:
    mcp:
      command: [github-mcp-server, stdio]
      env: [GITHUB_TOKEN]
`)
	b := m.open(Options{})
	st, err := b.store()
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetEnv("gh", "GITHUB_TOKEN", "stored"); err != nil {
		t.Fatal(err)
	}
	tok, err := b.Logins().Token(t.Context(), "gh", TokenOptions{Getenv: func(name string) string {
		if name == "GITHUB_TOKEN" {
			return "process"
		}
		return ""
	}})
	if err != nil || tok.Value != "process" || tok.Type != "Bearer" {
		t.Fatalf("process token = %+v, %v", tok, err)
	}
	tok, err = b.Logins().Token(t.Context(), "gh", TokenOptions{})
	if err != nil || tok.Value != "stored" {
		t.Fatalf("stored token = %+v, %v", tok, err)
	}
}

func TestTokenNoLogin(t *testing.T) {
	t.Parallel()
	fake := mcpauthtest.New(t, mcpauthtest.Options{DCR: true})
	m := newFakeMachine(t)
	m.write(filepath.Join(m.home, "toolbed.yaml"), oauthConfig(fake.MCPURL(), "linear"))
	b := m.open(Options{HTTPClient: fake.Client()})
	if _, err := b.Logins().Token(t.Context(), "linear", TokenOptions{}); !errors.Is(err, mcpauth.ErrLoginRequired) {
		t.Fatalf("err = %v, want ErrLoginRequired", err)
	}
}

func TestMCPConnectServes(t *testing.T) {
	t.Parallel()
	fake := mcpauthtest.New(t, mcpauthtest.Options{DCR: true})
	m := newFakeMachine(t)
	m.write(filepath.Join(m.home, "toolbed.yaml"), oauthConfig(fake.MCPURL(), "linear"))
	ask := &loginAsker{confirm: true, open: playBrowser(fake)}
	b := m.open(Options{HTTPClient: fake.Client(), Asker: ask})
	if _, err := b.Logins().MCPLogin(t.Context(), "linear", MCPLoginOptions{}); err != nil {
		t.Fatal(err)
	}
	input := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}` + "\n" +
		`{"jsonrpc":"2.0","id":2,"method":"tools/list"}` + "\n"
	var out bytes.Buffer
	if err := b.MCPConnect(t.Context(), "linear", strings.NewReader(input), &out); err != nil {
		t.Fatal(err)
	}
	lines := nonEmptyLines(out.String())
	if len(lines) != 2 {
		t.Fatalf("stdout lines = %q", lines)
	}
	for _, line := range lines {
		var msg struct {
			JSONRPC string          `json:"jsonrpc"`
			ID      json.RawMessage `json:"id"`
			Result  json.RawMessage `json:"result"`
		}
		if err := json.Unmarshal([]byte(line), &msg); err != nil || msg.JSONRPC != "2.0" || len(msg.ID) == 0 || len(msg.Result) == 0 {
			t.Fatalf("line = %q, %v", line, err)
		}
	}
}

func TestMCPConnectBearer(t *testing.T) {
	t.Parallel()
	fake := mcpauthtest.New(t, mcpauthtest.Options{DCR: true})
	token := fake.Issue("read")
	var mu sync.Mutex
	var auth string
	fake.SetMCP(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		mu.Lock()
		auth = r.Header.Get("Authorization")
		mu.Unlock()
		b, _ := io.ReadAll(r.Body)
		var m struct {
			ID json.RawMessage `json:"id"`
		}
		_ = json.Unmarshal(b, &m)
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"result":{}}`, m.ID)
	}))
	m := newFakeMachine(t)
	m.write(filepath.Join(m.home, "toolbed.yaml"), fmt.Sprintf(`version: 1
tools:
  notion:
    mcp:
      url: %q
      auth: bearer
      env: [NOTION_TOKEN]
`, fake.MCPURL()))
	b := m.open(Options{HTTPClient: fake.Client()})
	st, err := b.store()
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetEnv("notion", "NOTION_TOKEN", token); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := b.MCPConnect(t.Context(), "notion", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"initialize"}`+"\n"), &out); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	got := auth
	mu.Unlock()
	if got != "Bearer "+token {
		t.Fatalf("Authorization = %q, want Bearer static", got)
	}
	if lines := nonEmptyLines(out.String()); len(lines) != 1 {
		t.Fatalf("lines = %q", lines)
	}
}

func TestMCPConnectNoAuth(t *testing.T) {
	t.Parallel()
	var mu sync.Mutex
	var auth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		mu.Lock()
		auth = r.Header.Get("Authorization")
		mu.Unlock()
		b, _ := io.ReadAll(r.Body)
		var m struct {
			ID json.RawMessage `json:"id"`
		}
		_ = json.Unmarshal(b, &m)
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"result":{}}`, m.ID)
	}))
	t.Cleanup(srv.Close)
	m := newFakeMachine(t)
	m.write(filepath.Join(m.home, "toolbed.yaml"), fmt.Sprintf("version: 1\ntools:\n  local:\n    mcp:\n      url: %q\n", srv.URL))
	b := m.open(Options{HTTPClient: srv.Client()})
	var out bytes.Buffer
	if err := b.MCPConnect(t.Context(), "local", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"initialize"}`+"\n"), &out); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	got := auth
	mu.Unlock()
	if got != "" {
		t.Fatalf("Authorization = %q, want empty", got)
	}
	if lines := nonEmptyLines(out.String()); len(lines) != 1 {
		t.Fatalf("lines = %q", lines)
	}
}

func TestSharedLogin(t *testing.T) {
	t.Parallel()
	fake := mcpauthtest.New(t, mcpauthtest.Options{DCR: true})
	m := newFakeMachine(t)
	m.write(filepath.Join(m.home, "toolbed.yaml"), oauthConfig(fake.MCPURL(), "one", "two"))
	ask := &loginAsker{confirm: true, open: playBrowser(fake)}
	b := m.open(Options{HTTPClient: fake.Client(), Asker: ask})
	if _, err := b.Logins().MCPLogin(t.Context(), "one", MCPLoginOptions{}); err != nil {
		t.Fatal(err)
	}
	ask.reset()
	tok, err := b.Logins().Token(t.Context(), "two", TokenOptions{})
	if err != nil || tok.Value == "" {
		t.Fatalf("token = %+v, %v", tok, err)
	}
	if confirms, opens := ask.counts(); confirms != 0 || opens != 0 {
		t.Fatalf("second entry asked: confirms = %d, opens = %d", confirms, opens)
	}
}

func oauthConfig(url string, tools ...string) string { //nolint:funcorder // helper after the tests
	var b strings.Builder
	b.WriteString("version: 1\ntools:\n")
	for _, tool := range tools {
		fmt.Fprintf(&b, "  %s:\n    mcp:\n      url: %q\n      auth: oauth\n", tool, url)
	}
	return b.String()
}

func playBrowser(fake *mcpauthtest.Server) func(context.Context, string) error { //nolint:funcorder // helper after the tests
	return func(ctx context.Context, authURL string) error {
		back, err := fake.Authorize(authURL)
		if err != nil {
			return err
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, back.String(), nil)
		if err != nil {
			return err
		}
		resp, err := fake.Client().Do(req)
		if err != nil {
			return err
		}
		return resp.Body.Close()
	}
}

func nonEmptyLines(s string) []string { //nolint:funcorder // helper after the tests
	var out []string
	for line := range strings.SplitSeq(s, "\n") {
		line = strings.TrimSpace(line)
		if line != "" {
			out = append(out, line)
		}
	}
	return out
}

type probeAsker struct {
	mu       sync.Mutex
	confirm  bool
	secret   string
	confirms int
	secrets  int
	kind     QuestionKind
}

func (a *probeAsker) Confirm(_ context.Context, q Question) (bool, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.confirms++
	a.kind = q.Kind
	return a.confirm, nil
}

func (a *probeAsker) Choose(context.Context, Question, []Option) ([]string, error) {
	return nil, nil
}

func (a *probeAsker) Secret(_ context.Context, q Question) (string, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.secrets++
	a.kind = q.Kind
	return a.secret, nil
}

func (a *probeAsker) OpenURL(context.Context, string) error { return nil }

func (a *probeAsker) counts() (confirms, secrets int) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.confirms, a.secrets
}

func loginConfig(cmd string, body string) string { //nolint:funcorder // helper after the tests
	return "version: 1\ntools:\n  " + cmd + ":\n    login: [" + cmd + ", auth, login]\n    check: [" + cmd + ", auth, status]\n"
}

func TestLoginCheckOK(t *testing.T) {
	t.Parallel()
	m := newFakeMachine(t)
	d := fakebin.New(t)
	m.path = append(m.path, d.Path())
	d.Program("sling", "echo '6 connections'; exit 0\n")
	m.write(filepath.Join(m.home, "toolbed.yaml"), "version: 1\ntools:\n  sling:\n    check: [sling, conns, list]\n")
	res, err := m.open(Options{}).Logins().Login(t.Context(), LoginOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(res) != 1 || res[0].State != LoginOK || res[0].Kind != LoginCommand || res[0].Detail != "6 connections" || res[0].Ran {
		t.Fatalf("results = %+v", res)
	}
}

func TestLoginRunsCommand(t *testing.T) {
	t.Parallel()
	m := newFakeMachine(t)
	d := fakebin.New(t)
	m.path = append(m.path, d.Path())
	d.Program("mycli", `case "$1 $2" in
"auth status") if [ -f "$FAKE_DIR/ran" ]; then echo "logged in"; exit 0; fi; echo "not logged in"; exit 1;;
"auth login") echo yes >"$FAKE_DIR/ran"; exit 0;;
*) exit 2;;
esac
`)
	m.write(filepath.Join(m.home, "toolbed.yaml"), loginConfig("mycli", ""))
	ask := &probeAsker{confirm: true}
	res, err := m.open(Options{Asker: ask}).Logins().Login(t.Context(), LoginOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(res) != 1 || res[0].State != LoginOK || !res[0].Ran {
		t.Fatalf("results = %+v", res)
	}
	if _, err := os.Stat(filepath.Join(d.Path(), "ran")); err != nil {
		t.Fatalf("the login command did not run: %v", err)
	}
	if confirms, _ := ask.counts(); confirms != 1 {
		t.Fatalf("confirms = %d", confirms)
	}
}

func TestLoginNoTerminal(t *testing.T) {
	t.Parallel()
	m := newFakeMachine(t)
	d := fakebin.New(t)
	m.path = append(m.path, d.Path())
	d.Program("mycli", `case "$1 $2" in
"auth status") exit 1;;
"auth login") echo yes >"$FAKE_DIR/ran"; exit 0;;
*) exit 2;;
esac
`)
	m.write(filepath.Join(m.home, "toolbed.yaml"), loginConfig("mycli", ""))
	res, err := m.open(Options{}).Logins().Login(t.Context(), LoginOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(res) != 1 || res[0].State != LoginNeeded || res[0].Fix != "mycli auth login" {
		t.Fatalf("results = %+v", res)
	}
	if _, err := os.Stat(filepath.Join(d.Path(), "ran")); err == nil {
		t.Fatal("the login command ran with no terminal")
	}
}

func TestLoginEnvAsks(t *testing.T) {
	t.Parallel()
	m := newFakeMachine(t)
	m.write(filepath.Join(m.home, "toolbed.yaml"), `version: 1
tools:
  gh:
    mcp:
      command: [github-mcp-server, stdio]
      env: [GH_TOKEN]
`)
	ask := &probeAsker{secret: "s3cret"}
	b := m.open(Options{Asker: ask})
	res, err := b.Logins().Login(t.Context(), LoginOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(res) != 1 || res[0].Kind != LoginEnv || res[0].State != LoginOK {
		t.Fatalf("results = %+v", res)
	}
	if strings.Contains(res[0].Detail, "s3cret") {
		t.Fatalf("detail holds a secret: %q", res[0].Detail)
	}
	st, err := b.store()
	if err != nil {
		t.Fatal(err)
	}
	if v, err := st.Env("gh", "GH_TOKEN"); err != nil || v != "s3cret" {
		t.Fatalf("store env = %q, %v", v, err)
	}
	if _, secrets := ask.counts(); secrets != 1 || ask.kind != AskEnvValue {
		t.Fatalf("secrets = %d, kind = %q", secrets, ask.kind)
	}

	m2 := newFakeMachine(t)
	m2.write(filepath.Join(m2.home, "toolbed.yaml"), `version: 1
tools:
  gh:
    mcp:
      command: [github-mcp-server, stdio]
      env: [GH_TOKEN]
`)
	ask2 := &probeAsker{secret: "other"}
	res, err = m2.open(Options{Asker: ask2, Getenv: func(k string) string {
		if k == "GH_TOKEN" {
			return "from-process"
		}
		return ""
	}}).Logins().Login(t.Context(), LoginOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(res) != 1 || res[0].State != LoginOK || res[0].Detail != "from the env" {
		t.Fatalf("results = %+v", res)
	}
	if _, secrets := ask2.counts(); secrets != 0 {
		t.Fatalf("asked for a secret that the env has: %d", secrets)
	}
}

func TestLoginOAuthEnded(t *testing.T) {
	t.Parallel()
	m := newFakeMachine(t)
	m.write(filepath.Join(m.home, "toolbed.yaml"), oauthConfig("https://mcp.ended.example/mcp", "linear"))
	b := m.open(Options{})
	st, err := b.store()
	if err != nil {
		t.Fatal(err)
	}
	key, err := mcpauth.KeyFor("https://mcp.ended.example/mcp")
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Save(key, mcpauth.Record{Tool: "linear", Ended: &mcpauth.Ended{
		At: time.Now(), Reason: "the server refused the refresh"}}); err != nil {
		t.Fatal(err)
	}
	res, err := b.Logins().Login(t.Context(), LoginOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(res) != 1 || res[0].State != LoginEnded || res[0].Fix != "toolbed mcp login linear" ||
		res[0].Detail != "the server refused the refresh" {
		t.Fatalf("results = %+v", res)
	}
}

func TestLoginCheckOnly(t *testing.T) {
	t.Parallel()
	m := newFakeMachine(t)
	d := fakebin.New(t)
	m.path = append(m.path, d.Path())
	d.Program("mycli", `case "$1 $2" in
"auth status") echo fail; exit 1;;
"auth login") echo yes >"$FAKE_DIR/ran"; exit 0;;
*) exit 2;;
esac
`)
	m.write(filepath.Join(m.home, "toolbed.yaml"), loginConfig("mycli", ""))
	ask := &probeAsker{confirm: true, secret: "s"}
	res, err := m.open(Options{Asker: ask, ReadOnly: true}).Logins().Login(t.Context(), LoginOptions{CheckOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(res) != 1 || res[0].State != LoginNeeded {
		t.Fatalf("results = %+v", res)
	}
	if confirms, secrets := ask.counts(); confirms != 0 || secrets != 0 {
		t.Fatalf("CheckOnly asked: confirms %d, secrets %d", confirms, secrets)
	}
	if _, err := os.Stat(filepath.Join(d.Path(), "ran")); err == nil {
		t.Fatal("CheckOnly ran the login command")
	}
}

func TestLoginCache(t *testing.T) {
	t.Parallel()
	m := newFakeMachine(t)
	m.write(filepath.Join(m.home, "toolbed.yaml"), `version: 1
tools:
  gh:
    mcp:
      command: [github-mcp-server, stdio]
      env: [GH_TOKEN]
`)
	ask := &probeAsker{secret: "topsecretvalue"}
	b := m.open(Options{Asker: ask})
	if _, err := b.Logins().Login(t.Context(), LoginOptions{}); err != nil {
		t.Fatal(err)
	}
	text := readFile(t, filepath.Join(m.home, "cache", "logins.json"))
	if strings.Contains(text, "topsecretvalue") {
		t.Fatalf("cache holds the secret:\n%s", text)
	}
	var entries map[string]struct {
		State     LoginState `json:"state"`
		Detail    string     `json:"detail"`
		CheckedAt time.Time  `json:"checked_at"`
	}
	if err := json.Unmarshal([]byte(text), &entries); err != nil {
		t.Fatal(err)
	}
	if e, ok := entries["gh"]; !ok || e.State != LoginOK || e.CheckedAt.IsZero() {
		t.Fatalf("cache entries = %+v", entries)
	}
}

func TestLoginSharedURL(t *testing.T) {
	t.Parallel()
	url := "https://mcp.shared.example/mcp"
	m := newFakeMachine(t)
	m.write(filepath.Join(m.home, "toolbed.yaml"), oauthConfig(url, "one", "two"))
	b := m.open(Options{})
	st, err := b.store()
	if err != nil {
		t.Fatal(err)
	}
	key, _ := mcpauth.KeyFor(url)
	if err := st.Save(key, mcpauth.Record{Tool: "one", Token: &mcpauth.Token{
		AccessToken: "a", RefreshToken: "r", Expiry: time.Now().Add(time.Hour)}}); err != nil {
		t.Fatal(err)
	}
	ask := &probeAsker{confirm: true}
	b2 := m.open(Options{Asker: ask})
	res, err := b2.Logins().Login(t.Context(), LoginOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(res) != 2 || res[0].State != LoginOK || res[1].State != LoginOK {
		t.Fatalf("results = %+v", res)
	}
	if confirms, _ := ask.counts(); confirms != 0 {
		t.Fatalf("confirms = %d", confirms)
	}
}

func TestLoginsSetEnv(t *testing.T) {
	t.Parallel()
	m := newFakeMachine(t)
	m.write(filepath.Join(m.home, "toolbed.yaml"), `version: 1
tools:
  gh:
    mcp:
      command: [github-mcp-server, stdio]
      env: [GH_TOKEN]
`)
	b := m.open(Options{})
	l := b.Logins()
	if err := l.SetEnv(t.Context(), "gh", "GH_TOKEN", "v1"); err != nil {
		t.Fatal(err)
	}
	st, err := b.store()
	if err != nil {
		t.Fatal(err)
	}
	if v, err := st.Env("gh", "GH_TOKEN"); err != nil || v != "v1" {
		t.Fatalf("env = %q, %v", v, err)
	}
	if err := l.SetEnv(t.Context(), "gh", "OTHER", "x"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("unlisted name err = %v, want ErrInvalid", err)
	}
	if err := l.SetEnv(t.Context(), "nope", "GH_TOKEN", "x"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown tool err = %v, want ErrNotFound", err)
	}
	if err := l.DeleteEnv(t.Context(), "gh", "GH_TOKEN"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.Env("gh", "GH_TOKEN"); !errors.Is(err, mcpauth.ErrNoValue) {
		t.Fatalf("env after delete err = %v, want ErrNoValue", err)
	}
	ro := m.open(Options{ReadOnly: true}).Logins()
	if err := ro.SetEnv(t.Context(), "gh", "GH_TOKEN", "x"); !errors.Is(err, ErrReadOnly) {
		t.Fatalf("read-only err = %v", err)
	}
	if err := ro.DeleteEnv(t.Context(), "gh", "GH_TOKEN"); !errors.Is(err, ErrReadOnly) {
		t.Fatalf("read-only delete err = %v", err)
	}
}
