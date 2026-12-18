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
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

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

func oauthConfig(url string, tools ...string) string {
	var b strings.Builder
	b.WriteString("version: 1\ntools:\n")
	for _, tool := range tools {
		fmt.Fprintf(&b, "  %s:\n    mcp:\n      url: %q\n      auth: oauth\n", tool, url)
	}
	return b.String()
}

func playBrowser(fake *mcpauthtest.Server) func(context.Context, string) error {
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

func nonEmptyLines(s string) []string {
	var out []string
	for line := range strings.SplitSeq(s, "\n") {
		line = strings.TrimSpace(line)
		if line != "" {
			out = append(out, line)
		}
	}
	return out
}
