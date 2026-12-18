package mcpauth

import (
	"bufio"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/trebi-ai/agent-toolbed/mcpauth/mcpauthtest"
)

func TestDoRenewsOnce(t *testing.T) {
	t.Parallel()
	fake := mcpauthtest.New(t, mcpauthtest.Options{DCR: true})
	st, _ := newStore(t)
	c := NewClient(st, nil, Config{})
	key := mustKey(t, fake.MCPURL())
	login(t, c, fake, Login{Key: key, URL: fake.MCPURL()})
	fake.ExpireAccess()
	tr := c.Transport(key, TransportOptions{URL: fake.MCPURL()})
	hdr := http.Header{}
	hdr.Set("Content-Type", "application/json")
	resp, err := tr.Do(context.Background(), http.MethodPost, "", hdr, []byte(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close() //nolint:errcheck // test
	if resp.StatusCode != http.StatusOK || fake.Refreshes() != 1 {
		t.Fatalf("status = %d, refreshes = %d", resp.StatusCode, fake.Refreshes())
	}
}

func TestDoLoginRequired(t *testing.T) {
	t.Parallel()
	fake := mcpauthtest.New(t, mcpauthtest.Options{DCR: true})
	st, _ := newStore(t)
	c := NewClient(st, nil, Config{})
	key := mustKey(t, fake.MCPURL())
	login(t, c, fake, Login{Key: key, URL: fake.MCPURL()})
	fake.FailRefresh(true)
	fake.ExpireAccess()
	tr := c.Transport(key, TransportOptions{URL: fake.MCPURL()})
	resp, err := tr.Do(context.Background(), http.MethodPost, "", nil, []byte(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`))
	if resp != nil {
		_ = resp.Body.Close() //nolint:errcheck // test
	}
	if !errors.Is(err, ErrLoginRequired) {
		t.Fatalf("err = %v, want ErrLoginRequired", err)
	}
}

func TestDoScope(t *testing.T) {
	t.Parallel()
	fake := mcpauthtest.New(t, mcpauthtest.Options{DCR: true})
	st, _ := newStore(t)
	c := NewClient(st, nil, Config{})
	key := mustKey(t, fake.MCPURL())
	login(t, c, fake, Login{Key: key, URL: fake.MCPURL(), Scopes: []string{"read"}})
	fake.NeedScope("write")
	tr := c.Transport(key, TransportOptions{URL: fake.MCPURL()})
	resp, err := tr.Do(context.Background(), http.MethodPost, "", nil, []byte(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`))
	if resp != nil {
		_ = resp.Body.Close() //nolint:errcheck // test
	}
	var se *ScopeError
	if !errors.As(err, &se) {
		t.Fatalf("err = %v, want *ScopeError", err)
	}
	if len(se.Scopes) != 1 || se.Scopes[0] != "write" {
		t.Fatalf("scopes = %v", se.Scopes)
	}
}

func TestDoOtherOrigin(t *testing.T) {
	t.Parallel()
	c := NewClient(nil, nil, Config{})
	tr := c.Transport("", TransportOptions{URL: "https://mcp.example/mcp"})
	resp, err := tr.Do(context.Background(), http.MethodPost, "https://evil.example/mcp", nil, nil)
	if resp != nil {
		_ = resp.Body.Close() //nolint:errcheck // test
	}
	if !errors.Is(err, ErrOtherOrigin) {
		t.Fatalf("err = %v, want ErrOtherOrigin", err)
	}
}

func TestDoBearer(t *testing.T) {
	t.Parallel()
	fake := mcpauthtest.New(t, mcpauthtest.Options{DCR: true})
	tok := fake.Issue("read")
	var seen string
	fake.SetMCP(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = r.Header.Get("Authorization")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":{}}`))
	}))
	c := NewClient(nil, nil, Config{})
	tr := c.Transport("", TransportOptions{URL: fake.MCPURL(), Bearer: tok})
	resp, err := tr.Do(context.Background(), http.MethodPost, "", nil, []byte(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`))
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close() //nolint:errcheck // test
	if seen != "Bearer "+tok {
		t.Fatalf("Authorization = %q, want Bearer static", seen)
	}
	bad := c.Transport("", TransportOptions{URL: fake.MCPURL(), Bearer: "wrong"})
	resp, err = bad.Do(context.Background(), http.MethodPost, "", nil, []byte(`{}`))
	if resp != nil {
		_ = resp.Body.Close() //nolint:errcheck // test
	}
	if !errors.Is(err, ErrLoginRequired) {
		t.Fatalf("bad bearer err = %v, want ErrLoginRequired", err)
	}
}

func TestDoNoAuth(t *testing.T) {
	t.Parallel()
	var auth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth = r.Header.Get("Authorization")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	t.Cleanup(srv.Close)
	c := NewClient(nil, nil, Config{})
	tr := c.Transport("", TransportOptions{URL: srv.URL})
	resp, err := tr.Do(context.Background(), http.MethodPost, "", nil, []byte(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close() //nolint:errcheck // test
	if auth != "" {
		t.Fatalf("Authorization = %q, want empty", auth)
	}
}

func TestReadEvent(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name      string
		in        string
		eventName string
		data      string
		eof       bool
	}{
		{"multi-line data", "data: a\ndata: b\n\n", "", "a\nb", false},
		{"event name", "event: message\ndata: x\n\n", "message", "x", false},
		{"last without blank", "data: last", "", "last", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ev, err := ReadEvent(bufio.NewReader(strings.NewReader(tc.in)))
			if ev.Name != tc.eventName || ev.Data != tc.data {
				t.Fatalf("event = %+v", ev)
			}
			if tc.eof && !errors.Is(err, io.EOF) {
				t.Fatalf("err = %v, want EOF", err)
			}
			if !tc.eof && err != nil {
				t.Fatalf("err = %v", err)
			}
		})
	}
	ev := Event{Raw: []byte("event: message\ndata: old\n\n")}
	if got := string(ev.WithData([]byte("new"))); got != "event: message\ndata: new\n\n" {
		t.Fatalf("WithData = %q", got)
	}
}

func TestParseReturn(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name  string
		raw   string
		want  Return
		check func(error) bool
	}{
		{name: "full", raw: "http://127.0.0.1:9000/callback?state=s&code=c&iss=https://iss.example",
			want: Return{State: "s", Code: "c", Iss: "https://iss.example"}},
		{name: "bare code", raw: "abc123", want: Return{State: "s", Code: "abc123"}},
		{name: "error return", raw: "https://app.example/cb?state=s&error=access_denied&error_description=no",
			want: Return{State: "s", Error: "access_denied", ErrorDescription: "no"}},
		{name: "wrong state", raw: "https://app.example/cb?state=other&code=c", check: func(err error) bool { return errors.Is(err, ErrStateMismatch) }},
		{name: "no code", raw: "https://app.example/cb?state=s", check: func(err error) bool { return err != nil }},
		{name: "bad address", raw: "not a code?", check: func(err error) bool { return err != nil }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, err := ParseReturn(tc.raw, "s")
			if tc.check != nil {
				if !tc.check(err) {
					t.Fatalf("err = %v", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got != tc.want {
				t.Fatalf("return = %+v, want %+v", got, tc.want)
			}
		})
	}
}
