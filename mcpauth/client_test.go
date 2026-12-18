package mcpauth

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/trebi-ai/agent-toolbed/mcpauth/mcpauthtest"
)

const testReturn = "http://127.0.0.1:7433/login/done"
const testCIMD = "https://mcp.example/oauth/client.json"

type mcpReply struct {
	StatusCode int
	Challenges []string
}

func TestRegistrationPaths(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name     string
		opts     mcpauthtest.Options
		login    func(key string) Login
		cimdURL  string
		wantKind string
		wantErr  error
		wantDCR  int
		wantReg  string
	}{
		{name: "cimd", opts: mcpauthtest.Options{CIMD: true, DCR: true}, cimdURL: testCIMD, wantKind: RegCIMD},
		{name: "dcr when no cimd document", opts: mcpauthtest.Options{CIMD: true, DCR: true}, wantKind: RegDCR, wantDCR: 1},
		{name: "dcr", opts: mcpauthtest.Options{DCR: true}, cimdURL: testCIMD, wantKind: RegDCR, wantDCR: 1},
		{name: "own app first", opts: mcpauthtest.Options{DCR: true, OwnApp: &mcpauthtest.App{ID: "mine", Secret: "s3"}},
			login: func(key string) Login {
				return Login{Key: key, OwnApp: &OwnApp{ClientID: "mine", ClientSecret: "s3"}}
			}, wantKind: RegOwnApp},
		{name: "forced dcr", opts: mcpauthtest.Options{CIMD: true, DCR: true}, cimdURL: testCIMD,
			login: func(key string) Login { return Login{Key: key, Registration: RegDCR} }, wantKind: RegDCR, wantDCR: 1},
		{name: "none", opts: mcpauthtest.Options{}, wantErr: ErrNoRegistration, wantReg: RegOwnApp},
		{name: "own app asked but missing", opts: mcpauthtest.Options{DCR: true},
			login: func(key string) Login { return Login{Key: key, Registration: RegOwnApp} }, wantErr: ErrNoRegistration, wantReg: RegDCR},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			fake := mcpauthtest.New(t, tc.opts)
			st, _ := newStore(t)
			c := NewClient(st, nil, Config{CIMDURL: tc.cimdURL})
			key := mustKey(t, fake.MCPURL())
			l := Login{Key: key, URL: fake.MCPURL()}
			if tc.login != nil {
				l = tc.login(key)
				l.URL = fake.MCPURL()
			}
			if tc.wantErr != nil {
				_, err := c.Begin(context.Background(), l, ReturnAddr{URL: testReturn})
				var se *Error
				if !errors.Is(err, tc.wantErr) || !errors.As(err, &se) || se.Step != stepRegister {
					t.Fatalf("Begin error = %v, want %v at step register", err, tc.wantErr)
				}
				if got, err := c.Status(key); err != nil || got.Registration != tc.wantReg {
					t.Fatalf("Status = %+v, %v; want registration %s", got, err, tc.wantReg)
				}
				return
			}
			login(t, c, fake, l)
			got, err := c.Status(key)
			if err != nil || !got.LoggedIn || got.ClientKind != tc.wantKind {
				t.Fatalf("Status = %+v, %v; want logged in with %s", got, err, tc.wantKind)
			}
			if fake.Registered() != tc.wantDCR {
				t.Fatalf("registrations = %d, want %d", fake.Registered(), tc.wantDCR)
			}
			tok, err := c.Token(context.Background(), key)
			if err != nil {
				t.Fatal(err)
			}
			if resp := callMCP(t, fake, tok); resp.StatusCode != http.StatusOK {
				t.Fatalf("MCP call status = %d", resp.StatusCode)
			}
		})
	}
}

func TestAuthorizeRequest(t *testing.T) {
	t.Parallel()
	fake := mcpauthtest.New(t, mcpauthtest.Options{DCR: true, Scopes: []string{"read"}})
	st, _ := newStore(t)
	c := NewClient(st, nil, Config{})
	f := login(t, c, fake, Login{URL: fake.MCPURL(), Scopes: []string{"extra"}})
	q := fake.Authorizes()[0]
	if q.Get("code_challenge_method") != "S256" || q.Get("code_challenge") == "" {
		t.Fatalf("no PKCE S256: %v", q)
	}
	if q.Get("resource") != fake.MCPURL() || q.Get("redirect_uri") != testReturn {
		t.Fatalf("resource or return: %v", q)
	}
	if q.Get("scope") != "read extra" {
		t.Fatalf("scope = %q", q.Get("scope"))
	}
	tr := fake.TokenRequests()[0]
	if tr.Get("code_verifier") != f.verifier || tr.Get("resource") != fake.MCPURL() {
		t.Fatalf("token request: %v", tr)
	}
	if len(f.State) < 40 {
		t.Fatalf("state %q is short", f.State)
	}
}

func TestStatePrefix(t *testing.T) {
	t.Parallel()
	fake := mcpauthtest.New(t, mcpauthtest.Options{DCR: true})
	st, _ := newStore(t)
	c := NewClient(st, nil, Config{})
	f, err := c.Begin(context.Background(), Login{URL: fake.MCPURL()}, ReturnAddr{URL: "https://app.example/login/done", StatePrefix: "dev_1"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(f.State, "dev_1.") {
		t.Fatalf("state = %q", f.State)
	}
}

func TestFinishChecks(t *testing.T) {
	t.Parallel()
	fake := mcpauthtest.New(t, mcpauthtest.Options{DCR: true})
	st, _ := newStore(t)
	now := time.Now()
	c := NewClient(st, nil, Config{Now: func() time.Time { return now }})
	ctx := context.Background()
	f, err := c.Begin(ctx, Login{URL: fake.MCPURL()}, ReturnAddr{URL: testReturn})
	if err != nil {
		t.Fatal(err)
	}
	back, err := fake.Authorize(f.AuthURL)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Finish(ctx, f, back.Query().Get("code"), "https://evil.example"); err == nil {
		t.Fatal("Finish took an answer of another issuer")
	}
	now = now.Add(11 * time.Minute)
	if err := c.Finish(ctx, f, back.Query().Get("code"), ""); !errors.Is(err, ErrFlowExpired) {
		t.Fatalf("expired flow: %v", err)
	}
}

func TestRefresh(t *testing.T) {
	t.Parallel()
	for _, rotate := range []bool{false, true} {
		t.Run(map[bool]string{false: "kept", true: "rotated"}[rotate], func(t *testing.T) {
			t.Parallel()
			fake := mcpauthtest.New(t, mcpauthtest.Options{DCR: true, Rotate: rotate, AccessTTL: 30 * time.Second})
			st, _ := newStore(t)
			c := NewClient(st, nil, Config{})
			key := mustKey(t, fake.MCPURL())
			login(t, c, fake, Login{Key: key, URL: fake.MCPURL()})
			first, err := st.Load(key)
			if err != nil {
				t.Fatal(err)
			}
			tok, err := c.Token(context.Background(), key)
			if err != nil {
				t.Fatal(err)
			}
			if tok == first.Token.AccessToken || fake.Refreshes() != 1 {
				t.Fatalf("no refresh: refreshes = %d", fake.Refreshes())
			}
			second, _ := st.Load(key)
			if rotate == (second.Token.RefreshToken == first.Token.RefreshToken) {
				t.Fatalf("rotate=%v: refresh token %q → %q", rotate, first.Token.RefreshToken, second.Token.RefreshToken)
			}
			if _, err := c.Token(context.Background(), key); err != nil || fake.Refreshes() != 2 {
				t.Fatalf("second refresh: %v, refreshes = %d", err, fake.Refreshes())
			}
		})
	}
}

func TestRefreshFailure(t *testing.T) {
	t.Parallel()
	fake := mcpauthtest.New(t, mcpauthtest.Options{DCR: true, AccessTTL: 30 * time.Second})
	st, _ := newStore(t)
	c := NewClient(st, nil, Config{})
	key := mustKey(t, fake.MCPURL())
	login(t, c, fake, Login{Key: key, URL: fake.MCPURL()})
	fake.FailRefresh(true)
	_, err := c.Token(context.Background(), key)
	if !errors.Is(err, ErrLoginEnded) {
		t.Fatalf("Token error = %v, want ErrLoginEnded", err)
	}
	got, _ := c.Status(key)
	if got.LoggedIn || got.ClientKind != RegDCR || got.Ended == nil {
		t.Fatalf("Status after refused refresh = %+v", got)
	}
	if _, err := c.Token(context.Background(), key); !errors.Is(err, ErrLoginRequired) || errors.Is(err, ErrLoginEnded) {
		t.Fatalf("second Token error = %v", err)
	}
}

func TestRefreshNetworkErrorKeepsToken(t *testing.T) {
	t.Parallel()
	fake := mcpauthtest.New(t, mcpauthtest.Options{DCR: true, AccessTTL: 30 * time.Second})
	st, _ := newStore(t)
	c := NewClient(st, nil, Config{})
	key := mustKey(t, fake.MCPURL())
	login(t, c, fake, Login{Key: key, URL: fake.MCPURL()})
	rec, err := st.Load(key)
	if err != nil {
		t.Fatal(err)
	}
	down := httptest.NewServer(http.NotFoundHandler())
	down.Close()
	rec.Server.TokenURL = down.URL + "/token"
	if err := st.Save(key, rec); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Token(context.Background(), key); err == nil || errors.Is(err, ErrLoginRequired) {
		t.Fatalf("Token error = %v, want a plain network error", err)
	}
	got, _ := st.Load(key)
	if got.Token == nil {
		t.Fatal("a network error dropped the token")
	}
}

func TestLogoutRevokes(t *testing.T) {
	t.Parallel()
	fake := mcpauthtest.New(t, mcpauthtest.Options{DCR: true})
	st, _ := newStore(t)
	c := NewClient(st, nil, Config{})
	key := mustKey(t, fake.MCPURL())
	login(t, c, fake, Login{Key: key, URL: fake.MCPURL()})
	rec, _ := st.Load(key)
	tok := *rec.Token
	if err := c.Logout(context.Background(), key); err != nil {
		t.Fatal(err)
	}
	rev := fake.Revoked()
	if !slices.Contains(rev, tok.RefreshToken) || !slices.Contains(rev, tok.AccessToken) {
		t.Fatalf("revoked = %v", rev)
	}
	rec, _ = st.Load(key)
	if rec.Token != nil || rec.Client == nil {
		t.Fatalf("after logout: %+v", rec)
	}
	if resp := callMCP(t, fake, tok.AccessToken); resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("revoked token still works: %d", resp.StatusCode)
	}
	login(t, c, fake, Login{Key: key, URL: fake.MCPURL()})
	if fake.Registered() != 1 {
		t.Fatalf("registrations = %d, want 1", fake.Registered())
	}
	if err := c.Forget(context.Background(), key); err != nil {
		t.Fatal(err)
	}
	if _, err := st.Load(key); !errors.Is(err, ErrNoRecord) {
		t.Fatalf("Forget kept the record: %v", err)
	}
}

func TestStepUp(t *testing.T) {
	t.Parallel()
	fake := mcpauthtest.New(t, mcpauthtest.Options{DCR: true, Scopes: []string{"read"}})
	st, _ := newStore(t)
	c := NewClient(st, nil, Config{})
	key := mustKey(t, fake.MCPURL())
	l := Login{Key: key, URL: fake.MCPURL()}
	login(t, c, fake, l)
	fake.NeedScope("write")
	tok, _ := c.Token(context.Background(), key)
	resp := callMCP(t, fake, tok)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	f, err := c.StepUp(context.Background(), l, ReturnAddr{URL: testReturn}, resp.Challenges)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(f.Scopes, "write") || !slices.Contains(f.Scopes, "read") {
		t.Fatalf("step-up scopes = %v", f.Scopes)
	}
	back, err := fake.Authorize(f.AuthURL)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Finish(context.Background(), f, back.Query().Get("code"), ""); err != nil {
		t.Fatal(err)
	}
	tok, _ = c.Token(context.Background(), key)
	if resp := callMCP(t, fake, tok); resp.StatusCode != http.StatusOK {
		t.Fatalf("after step-up: %d", resp.StatusCode)
	}
	if _, err := c.StepUp(context.Background(), l, ReturnAddr{URL: testReturn}, []string{`Bearer realm="x"`}); err == nil {
		t.Fatal("StepUp took a challenge without insufficient_scope")
	}
}

func TestDetect(t *testing.T) {
	t.Parallel()
	open := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":0,"result":{}}`))
	}))
	t.Cleanup(open.Close)
	st, _ := newStore(t)
	c := NewClient(st, nil, Config{CIMDURL: testCIMD})
	ctx := context.Background()
	if srv, err := c.Detect(ctx, open.URL); srv != nil || err != nil {
		t.Fatalf("open server: %+v, %v", srv, err)
	}
	fake := mcpauthtest.New(t, mcpauthtest.Options{CIMD: true, Scopes: []string{"read"}})
	srv, err := c.Detect(ctx, fake.MCPURL())
	if err != nil || srv == nil {
		t.Fatalf("Detect: %+v, %v", srv, err)
	}
	if srv.Issuer != fake.URL || srv.Resource != fake.MCPURL() || srv.Kind(true) != RegCIMD || srv.Kind(false) != "" {
		t.Fatalf("server = %+v", srv)
	}
	page := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte("<html></html>"))
	}))
	t.Cleanup(page.Close)
	if _, err := c.Detect(ctx, page.URL); !errors.Is(err, ErrNotMCP) {
		t.Fatalf("web page: %v", err)
	}
	bare := mcpauthtest.New(t, mcpauthtest.Options{NoMetadata: true})
	if _, err := c.Detect(ctx, bare.MCPURL()); !errors.Is(err, ErrNoMetadata) {
		t.Fatalf("no metadata: %v", err)
	}
}

func TestRefreshUnderLockRotates(t *testing.T) {
	t.Parallel()
	fake := mcpauthtest.New(t, mcpauthtest.Options{DCR: true, Rotate: true})
	dir := t.TempDir()
	var clockMu sync.Mutex
	now := time.Now()
	clock := func() time.Time {
		clockMu.Lock()
		defer clockMu.Unlock()
		return now
	}
	stA, err := OpenStore(dir, StoreOptions{Backend: BackendFile, Now: clock})
	if err != nil {
		t.Fatal(err)
	}
	cA := NewClient(stA, nil, Config{Now: clock})
	key := mustKey(t, fake.MCPURL())
	login(t, cA, fake, Login{Key: key, URL: fake.MCPURL()})
	clockMu.Lock()
	now = now.Add(2 * time.Hour)
	clockMu.Unlock()
	stB, err := OpenStore(dir, StoreOptions{Backend: BackendFile, Now: clock})
	if err != nil {
		t.Fatal(err)
	}
	cB := NewClient(stB, nil, Config{Now: clock})
	var wg sync.WaitGroup
	tokens := make(chan string, 10)
	errs := make(chan error, 10)
	for i := range 10 {
		c := cA
		if i%2 == 1 {
			c = cB
		}
		wg.Add(1)
		go func(c *Client) {
			defer wg.Done()
			tok, err := c.Token(context.Background(), key)
			if err != nil {
				errs <- err
				return
			}
			tokens <- tok
		}(c)
	}
	wg.Wait()
	close(tokens)
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}
	first := ""
	count := 0
	for tok := range tokens {
		if first == "" {
			first = tok
		}
		if tok != first {
			t.Fatalf("tokens differ: %q vs %q", first, tok)
		}
		count++
	}
	if count != 10 || fake.Refreshes() != 1 {
		t.Fatalf("tokens = %d, refreshes = %d, want 10 and 1", count, fake.Refreshes())
	}
}

func TestRefreshRejectedAlreadyRotated(t *testing.T) {
	t.Parallel()
	fake := mcpauthtest.New(t, mcpauthtest.Options{DCR: true, Rotate: true})
	dir := t.TempDir()
	var clockMu sync.Mutex
	now := time.Now()
	clock := func() time.Time {
		clockMu.Lock()
		defer clockMu.Unlock()
		return now
	}
	stA, err := OpenStore(dir, StoreOptions{Backend: BackendFile, Now: clock})
	if err != nil {
		t.Fatal(err)
	}
	cA := NewClient(stA, nil, Config{Now: clock})
	key := mustKey(t, fake.MCPURL())
	login(t, cA, fake, Login{Key: key, URL: fake.MCPURL()})
	old, err := stA.Load(key)
	if err != nil {
		t.Fatal(err)
	}
	oldAccess := old.Token.AccessToken
	clockMu.Lock()
	now = now.Add(2 * time.Hour)
	clockMu.Unlock()
	next, err := cA.Token(context.Background(), key)
	if err != nil {
		t.Fatal(err)
	}
	if fake.Refreshes() != 1 {
		t.Fatalf("refreshes = %d, want 1", fake.Refreshes())
	}
	stB, err := OpenStore(dir, StoreOptions{Backend: BackendFile, Now: clock})
	if err != nil {
		t.Fatal(err)
	}
	cB := NewClient(stB, nil, Config{Now: clock})
	got, err := cB.Refresh(context.Background(), key, oldAccess)
	if err != nil {
		t.Fatal(err)
	}
	if got != next || fake.Refreshes() != 1 {
		t.Fatalf("Refresh = %q, want %q; refreshes = %d", got, next, fake.Refreshes())
	}
}

func TestLoginLoopback(t *testing.T) {
	t.Parallel()
	fake := mcpauthtest.New(t, mcpauthtest.Options{DCR: true})
	st, _ := newStore(t)
	c := NewClient(st, nil, Config{})
	key := mustKey(t, fake.MCPURL())
	var body string
	stStatus, err := c.LoginLoopback(context.Background(), Login{Key: key, Tool: "linear", URL: fake.MCPURL()}, LoopbackOptions{
		OpenURL: func(ctx context.Context, authURL string) error {
			back, err := fake.Authorize(authURL)
			if err != nil {
				return err
			}
			req, err := http.NewRequestWithContext(ctx, http.MethodGet, back.String(), nil)
			if err != nil {
				return err
			}
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				return err
			}
			defer resp.Body.Close() //nolint:errcheck // test
			b, _ := io.ReadAll(resp.Body)
			body = string(b)
			return nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !stStatus.LoggedIn || stStatus.Key != key || stStatus.Tool != "linear" {
		t.Fatalf("status = %+v", stStatus)
	}
	if strings.Contains(strings.ToLower(body), "<script") {
		t.Fatalf("return page has script: %s", body)
	}
	if _, err := st.Load(key); err != nil {
		t.Fatal(err)
	}
}

func TestLoginLoopbackPaste(t *testing.T) {
	t.Parallel()
	fake := mcpauthtest.New(t, mcpauthtest.Options{DCR: true})
	st, _ := newStore(t)
	c := NewClient(st, nil, Config{})
	authCh := make(chan string, 1)
	stStatus, err := c.LoginLoopback(context.Background(), Login{URL: fake.MCPURL()}, LoopbackOptions{
		OpenURL: func(_ context.Context, authURL string) error {
			authCh <- authURL
			return nil
		},
		Paste: func(context.Context) (string, error) {
			authURL := <-authCh
			back, err := fake.Authorize(authURL)
			if err != nil {
				return "", err
			}
			return back.String(), nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !stStatus.LoggedIn {
		t.Fatalf("status = %+v", stStatus)
	}
}

func TestLoginLoopbackState(t *testing.T) {
	t.Parallel()
	fake := mcpauthtest.New(t, mcpauthtest.Options{DCR: true})
	st, _ := newStore(t)
	c := NewClient(st, nil, Config{})
	_, err := c.LoginLoopback(context.Background(), Login{URL: fake.MCPURL()}, LoopbackOptions{
		OpenURL: func(ctx context.Context, authURL string) error {
			back, err := fake.Authorize(authURL)
			if err != nil {
				return err
			}
			q := back.Query()
			q.Set("state", "other")
			back.RawQuery = q.Encode()
			req, err := http.NewRequestWithContext(ctx, http.MethodGet, back.String(), nil)
			if err != nil {
				return err
			}
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				return err
			}
			return resp.Body.Close()
		},
	})
	if !errors.Is(err, ErrStateMismatch) {
		t.Fatalf("err = %v, want ErrStateMismatch", err)
	}
}

type roundTripper func(*http.Request) (*http.Response, error)

func (f roundTripper) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestNoProductDefaults(t *testing.T) {
	t.Parallel()
	fake := mcpauthtest.New(t, mcpauthtest.Options{DCR: true})
	st, _ := newStore(t)
	var mu sync.Mutex
	var probe, register string
	hc := &http.Client{Transport: roundTripper(func(r *http.Request) (*http.Response, error) {
		if r.Body != nil && (r.URL.Path == "/mcp" || r.URL.Path == "/register") {
			b, _ := io.ReadAll(r.Body)
			r.Body = io.NopCloser(strings.NewReader(string(b)))
			mu.Lock()
			if r.URL.Path == "/mcp" {
				probe = string(b)
			} else {
				register = string(b)
			}
			mu.Unlock()
		}
		return http.DefaultTransport.RoundTrip(r)
	})}
	c := NewClient(st, hc, Config{})
	// The probe is sent with clientInfo.name from the config.
	_, _ = c.Detect(context.Background(), fake.MCPURL())
	mu.Lock()
	gotProbe := probe
	mu.Unlock()
	if !strings.Contains(gotProbe, `"name":"mcp client"`) {
		t.Fatalf("probe = %s", gotProbe)
	}
	if strings.Contains(strings.ToLower(gotProbe), "tr"+"ebi") {
		t.Fatalf("probe names a product: %s", gotProbe)
	}
	// The DCR request uses the same default name and no product URL.
	login(t, c, fake, Login{URL: fake.MCPURL()})
	mu.Lock()
	gotReg := register
	mu.Unlock()
	if !strings.Contains(gotReg, `"client_name":"mcp client"`) {
		t.Fatalf("registration = %s", gotReg)
	}
	if strings.Contains(strings.ToLower(gotReg), "tr"+"ebi") || strings.Contains(gotReg, `"client_uri"`) {
		t.Fatalf("registration names a product or a URI: %s", gotReg)
	}
}

func TestClientOrder(t *testing.T) {
	t.Parallel()
	t.Run("own app wins", func(t *testing.T) {
		t.Parallel()
		fake := mcpauthtest.New(t, mcpauthtest.Options{DCR: true, CIMD: true, OwnApp: &mcpauthtest.App{ID: "mine"}})
		st, _ := newStore(t)
		c := NewClient(st, nil, Config{CIMDURL: testCIMD})
		key := mustKey(t, fake.MCPURL())
		login(t, c, fake, Login{Key: key, URL: fake.MCPURL(), OwnApp: &OwnApp{ClientID: "mine"}})
		got, err := c.Status(key)
		if err != nil || got.ClientKind != RegOwnApp || got.ClientID != "mine" || fake.Registered() != 0 {
			t.Fatalf("status = %+v, %v; registrations %d", got, err, fake.Registered())
		}
	})
	t.Run("stored client wins over cimd", func(t *testing.T) {
		t.Parallel()
		fake := mcpauthtest.New(t, mcpauthtest.Options{DCR: true, CIMD: true})
		st, _ := newStore(t)
		key := mustKey(t, fake.MCPURL())
		cDCR := NewClient(st, nil, Config{})
		login(t, cDCR, fake, Login{Key: key, URL: fake.MCPURL()})
		cCIMD := NewClient(st, nil, Config{CIMDURL: testCIMD})
		login(t, cCIMD, fake, Login{Key: key, URL: fake.MCPURL()})
		got, err := cCIMD.Status(key)
		if err != nil || got.ClientKind != RegDCR || fake.Registered() != 1 {
			t.Fatalf("status = %+v, %v; registrations %d", got, err, fake.Registered())
		}
	})
	t.Run("cimd wins over dcr", func(t *testing.T) {
		t.Parallel()
		fake := mcpauthtest.New(t, mcpauthtest.Options{DCR: true, CIMD: true})
		st, _ := newStore(t)
		c := NewClient(st, nil, Config{CIMDURL: testCIMD})
		key := mustKey(t, fake.MCPURL())
		login(t, c, fake, Login{Key: key, URL: fake.MCPURL()})
		got, _ := c.Status(key)
		if got.ClientKind != RegCIMD || fake.Registered() != 0 {
			t.Fatalf("status = %+v; registrations %d", got, fake.Registered())
		}
	})
	t.Run("no cimd url gives dcr", func(t *testing.T) {
		t.Parallel()
		fake := mcpauthtest.New(t, mcpauthtest.Options{DCR: true, CIMD: true})
		st, _ := newStore(t)
		c := NewClient(st, nil, Config{})
		key := mustKey(t, fake.MCPURL())
		login(t, c, fake, Login{Key: key, URL: fake.MCPURL()})
		got, _ := c.Status(key)
		if got.ClientKind != RegDCR || fake.Registered() != 1 {
			t.Fatalf("status = %+v; registrations %d", got, fake.Registered())
		}
	})
}

func TestExtraRedirects(t *testing.T) {
	t.Parallel()
	fake := mcpauthtest.New(t, mcpauthtest.Options{DCR: true})
	st, _ := newStore(t)
	var mu sync.Mutex
	var register []byte
	hc := &http.Client{Transport: roundTripper(func(r *http.Request) (*http.Response, error) {
		if r.URL.Path == "/register" && r.Body != nil {
			b, _ := io.ReadAll(r.Body)
			r.Body = io.NopCloser(strings.NewReader(string(b)))
			mu.Lock()
			register = b
			mu.Unlock()
		}
		return http.DefaultTransport.RoundTrip(r)
	})}
	c := NewClient(st, hc, Config{ExtraRedirects: []string{"https://app.example/cb"}})
	login(t, c, fake, Login{URL: fake.MCPURL()})
	mu.Lock()
	body := string(register)
	mu.Unlock()
	for _, want := range []string{testReturn, "https://app.example/cb"} {
		if !strings.Contains(body, want) {
			t.Fatalf("registration %s misses %s", body, want)
		}
	}
}

func TestSplitFlowProductReturn(t *testing.T) {
	t.Parallel()
	fake := mcpauthtest.New(t, mcpauthtest.Options{DCR: true})
	st, _ := newStore(t)
	c := NewClient(st, nil, Config{})
	key := mustKey(t, fake.MCPURL())
	f, err := c.Begin(context.Background(), Login{Key: key, URL: fake.MCPURL()}, ReturnAddr{URL: "https://app.example/login/done"})
	if err != nil {
		t.Fatal(err)
	}
	back, err := fake.Authorize(f.AuthURL)
	if err != nil {
		t.Fatal(err)
	}
	ret, err := ParseReturn(back.String(), f.State)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Finish(context.Background(), f, ret.Code, ret.Iss); err != nil {
		t.Fatal(err)
	}
	got, err := c.Status(key)
	if err != nil || !got.LoggedIn {
		t.Fatalf("status = %+v, %v", got, err)
	}
}

func newStore(t *testing.T) (*Store, string) {
	t.Helper()
	dir := t.TempDir()
	st, err := OpenStore(dir, StoreOptions{Backend: BackendFile})
	if err != nil {
		t.Fatal(err)
	}
	return st, dir
}

func mustKey(t *testing.T, raw string) string {
	t.Helper()
	key, err := KeyFor(raw)
	if err != nil {
		t.Fatal(err)
	}
	return key
}

func login(t *testing.T, c *Client, fake *mcpauthtest.Server, l Login) *Flow {
	t.Helper()
	key, err := loginKey(l)
	if err != nil {
		t.Fatal(err)
	}
	f, err := c.Begin(context.Background(), l, ReturnAddr{URL: testReturn})
	if err != nil {
		t.Fatalf("Begin: %v", err)
	}
	back, err := fake.Authorize(f.AuthURL)
	if err != nil {
		t.Fatalf("Authorize: %v", err)
	}
	if got := back.Query().Get("state"); got != f.State {
		t.Fatalf("state = %q, want %q", got, f.State)
	}
	if err := c.Finish(context.Background(), f, back.Query().Get("code"), back.Query().Get("iss")); err != nil {
		t.Fatalf("Finish: %v", err)
	}
	if f.Key != key && key != "" {
		t.Fatalf("flow key = %q, want %q", f.Key, key)
	}
	return f
}

func callMCP(t *testing.T, fake *mcpauthtest.Server, token string) mcpReply {
	t.Helper()
	req, err := http.NewRequestWithContext(context.Background(), http.MethodPost, fake.MCPURL(), strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close() //nolint:errcheck // test
	return mcpReply{StatusCode: resp.StatusCode, Challenges: resp.Header.Values("WWW-Authenticate")}
}
