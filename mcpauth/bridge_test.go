package mcpauth

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/trebi-ai/agent-toolbed/mcpauth/mcpauthtest"
)

type seenRequest struct {
	method  string
	session string
}

func TestBridgeJSON(t *testing.T) {
	t.Parallel()
	fake := mcpauthtest.New(t, mcpauthtest.Options{DCR: true})
	var mu sync.Mutex
	var seen []seenRequest
	fake.SetMCP(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			if r.Method == http.MethodDelete {
				w.WriteHeader(http.StatusOK)
			} else {
				w.WriteHeader(http.StatusMethodNotAllowed)
			}
			return
		}
		b, _ := io.ReadAll(r.Body)
		var m struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
		}
		_ = json.Unmarshal(b, &m)
		mu.Lock()
		seen = append(seen, seenRequest{method: m.Method, session: r.Header.Get("Mcp-Session-Id")})
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		if m.Method == "initialize" {
			w.Header().Set("Mcp-Session-Id", "sess-1")
		}
		_, _ = fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"result":{}}`, m.ID)
	}))
	_, br, _ := bridgeClient(t, fake, true, "toolbed mcp login linear")
	input := `{"jsonrpc":"2.0","id":1,"method":"initialize"}` + "\n" +
		`{"jsonrpc":"2.0","id":2,"method":"tools/list"}` + "\n"
	var out bytes.Buffer
	if err := br.Serve(context.Background(), strings.NewReader(input), &out); err != nil {
		t.Fatal(err)
	}
	lines := nonEmptyLines(out.String())
	if len(lines) != 2 {
		t.Fatalf("lines = %q", lines)
	}
	for i, wantID := range []string{"1", "2"} {
		var m struct {
			JSONRPC string          `json:"jsonrpc"`
			ID      json.RawMessage `json:"id"`
			Result  json.RawMessage `json:"result"`
		}
		if err := json.Unmarshal([]byte(lines[i]), &m); err != nil || m.JSONRPC != "2.0" || string(m.ID) != wantID || len(m.Result) == 0 {
			t.Fatalf("line %d = %q, %v", i, lines[i], err)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	found := false
	for _, s := range seen {
		if s.method == "tools/list" && s.session == "sess-1" {
			found = true
		}
	}
	if !found {
		t.Fatalf("second post did not carry session id: %+v", seen)
	}
}

func TestBridgeStream(t *testing.T) {
	t.Parallel()
	fake := mcpauthtest.New(t, mcpauthtest.Options{DCR: true})
	fake.SetMCP(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: {\"jsonrpc\":\"2.0\",\"id\":1,\"result\":{\"a\":1}}\n\n")
		_, _ = io.WriteString(w, "data: {\"jsonrpc\":\"2.0\",\"id\":2,\"result\":{\"b\":2}}\n\n")
	}))
	_, br, _ := bridgeClient(t, fake, true, "hint")
	var out bytes.Buffer
	if err := br.Serve(context.Background(), strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`+"\n"), &out); err != nil {
		t.Fatal(err)
	}
	lines := nonEmptyLines(out.String())
	if len(lines) != 2 || !strings.Contains(lines[0], `"a":1`) || !strings.Contains(lines[1], `"b":2`) {
		t.Fatalf("lines = %q", lines)
	}
}

func TestBridgeNotification(t *testing.T) {
	t.Parallel()
	fake := mcpauthtest.New(t, mcpauthtest.Options{DCR: true})
	fake.SetMCP(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		w.WriteHeader(http.StatusAccepted)
	}))
	_, br, _ := bridgeClient(t, fake, true, "hint")
	var out bytes.Buffer
	if err := br.Serve(context.Background(), strings.NewReader(`{"jsonrpc":"2.0","method":"notifications/initialized"}`+"\n"), &out); err != nil {
		t.Fatal(err)
	}
	if out.Len() != 0 {
		t.Fatalf("output = %q, want empty", out.String())
	}
}

func TestBridgeLoginError(t *testing.T) {
	t.Parallel()
	fake := mcpauthtest.New(t, mcpauthtest.Options{DCR: true})
	_, br, _ := bridgeClient(t, fake, false, "toolbed mcp login linear")
	var out bytes.Buffer
	if err := br.Serve(context.Background(), strings.NewReader(`{"jsonrpc":"2.0","id":7,"method":"tools/list"}`+"\n"), &out); err != nil {
		t.Fatal(err)
	}
	lines := nonEmptyLines(out.String())
	if len(lines) != 1 {
		t.Fatalf("lines = %q", lines)
	}
	var resp struct {
		JSONRPC string `json:"jsonrpc"`
		ID      int    `json:"id"`
		Error   struct {
			Code    int    `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal([]byte(lines[0]), &resp); err != nil {
		t.Fatal(err)
	}
	if resp.ID != 7 || resp.Error.Code != -32002 || !strings.Contains(resp.Error.Message, "needs a login") ||
		!strings.Contains(resp.Error.Message, "toolbed mcp login linear") {
		t.Fatalf("error = %+v", resp)
	}
}

func TestBridgeParallel(t *testing.T) {
	t.Parallel()
	fake := mcpauthtest.New(t, mcpauthtest.Options{DCR: true})
	release := make(chan struct{})
	var relOnce sync.Once
	releaseAll := func() { relOnce.Do(func() { close(release) }) }
	defer releaseAll()
	fake.SetMCP(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			if r.Method == http.MethodDelete {
				w.WriteHeader(http.StatusOK)
			} else {
				w.WriteHeader(http.StatusMethodNotAllowed)
			}
			return
		}
		b, _ := io.ReadAll(r.Body)
		var m struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
		}
		_ = json.Unmarshal(b, &m)
		w.Header().Set("Content-Type", "application/json")
		switch m.Method {
		case "initialize":
			w.Header().Set("Mcp-Session-Id", "sess-p")
			_, _ = fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"result":{}}`, m.ID)
		case "tools/call":
			<-release
			_, _ = fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"result":{"slow":true}}`, m.ID)
		case "ping":
			_, _ = fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"result":{}}`, m.ID)
		default:
			_, _ = fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"result":{}}`, m.ID)
		}
	}))
	_, br, _ := bridgeClient(t, fake, true, "hint")
	outR, outW := io.Pipe()
	serveErr := make(chan error, 1)
	input := `{"jsonrpc":"2.0","id":1,"method":"initialize"}` + "\n" +
		`{"jsonrpc":"2.0","id":2,"method":"tools/call"}` + "\n" +
		`{"jsonrpc":"2.0","id":3,"method":"ping"}` + "\n"
	go func() {
		err := br.Serve(context.Background(), strings.NewReader(input), outW)
		_ = outW.CloseWithError(err)
		serveErr <- err
	}()
	lines := make(chan string, 8)
	go func() {
		rd := bufio.NewReader(outR)
		for {
			line, err := rd.ReadString('\n')
			if err != nil {
				close(lines)
				return
			}
			lines <- strings.TrimSpace(line)
		}
	}()
	readLine := func() string {
		t.Helper()
		select {
		case line, ok := <-lines:
			if !ok {
				t.Fatal("output closed")
			}
			return line
		case <-time.After(3 * time.Second):
			t.Fatal("timed out waiting for a line")
			return ""
		}
	}
	first := readLine()
	second := readLine()
	if !strings.Contains(first, `"id":1`) {
		t.Fatalf("first line = %q", first)
	}
	if !strings.Contains(second, `"id":3`) {
		t.Fatalf("second line = %q, want the ping before the slow call", second)
	}
	releaseAll()
	third := readLine()
	if !strings.Contains(third, `"id":2`) {
		t.Fatalf("third line = %q", third)
	}
	if err := <-serveErr; err != nil {
		t.Fatal(err)
	}
	_ = outR.Close()
}

func TestBridgeEOFDeletes(t *testing.T) {
	t.Parallel()
	fake := mcpauthtest.New(t, mcpauthtest.Options{DCR: true})
	var mu sync.Mutex
	var deleted string
	fake.SetMCP(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodPost:
			b, _ := io.ReadAll(r.Body)
			var m struct {
				ID     json.RawMessage `json:"id"`
				Method string          `json:"method"`
			}
			_ = json.Unmarshal(b, &m)
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Mcp-Session-Id", "sess-eof")
			_, _ = fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"result":{}}`, m.ID)
		case http.MethodDelete:
			mu.Lock()
			deleted = r.Header.Get("Mcp-Session-Id")
			mu.Unlock()
			w.WriteHeader(http.StatusOK)
		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	}))
	_, br, _ := bridgeClient(t, fake, true, "hint")
	var out bytes.Buffer
	if err := br.Serve(context.Background(), strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"initialize"}`+"\n"), &out); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if deleted != "sess-eof" {
		t.Fatalf("DELETE session = %q, want sess-eof", deleted)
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

func bridgeClient(t *testing.T, fake *mcpauthtest.Server, loggedIn bool, hint string) (*Client, *Bridge, string) {
	t.Helper()
	st, _ := newStore(t)
	c := NewClient(st, nil, Config{})
	key := mustKey(t, fake.MCPURL())
	if loggedIn {
		login(t, c, fake, Login{Key: key, URL: fake.MCPURL()})
	}
	return c, c.Bridge(key, BridgeOptions{URL: fake.MCPURL(), LoginHint: hint}), key
}
