package mcpauth

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"sync"
)

// MaxBody is the largest MCP message that the bridge accepts.
const MaxBody = 4 << 20

// ErrOtherOrigin is an address that is not on the origin of the server.
var ErrOtherOrigin = errors.New("mcpauth: the address is not on the server origin")

// ScopeError is a 403 insufficient_scope challenge of the server.
type ScopeError struct {
	Challenge []string
	Scopes    []string
}

func (e *ScopeError) Error() string {
	if len(e.Scopes) == 0 {
		return "mcpauth: the server needs more access"
	}
	return "mcpauth: the server needs more access: " + strings.Join(e.Scopes, " ")
}

// TransportOptions configures a Transport. Headers are fixed headers with
// no secret. Bearer is a static token, used only when the login key is
// empty.
type TransportOptions struct {
	URL     string
	Headers map[string]string
	Bearer  string
}

// Transport sends HTTP requests to one MCP server with its token. It is
// safe for concurrent use.
type Transport struct {
	c     *Client
	key   string
	o     TransportOptions
	mu    sync.Mutex
	token string
}

// Transport makes a transport for one login key. A non-empty key sends the
// OAuth token of that login. An empty key sends o.Bearer when set, else no
// Authorization header.
func (c *Client) Transport(key string, o TransportOptions) *Transport {
	return &Transport{c: c, key: key, o: o}
}

// Do sends one request to the server. A target that is not empty must be
// on the server origin. On the first 401 of an OAuth login it renews the
// token and retries once. A 403 insufficient_scope gives a *ScopeError.
func (t *Transport) Do(ctx context.Context, method, target string, hdr http.Header, body []byte) (*http.Response, error) {
	if target == "" {
		target = t.o.URL
	} else {
		resolved, err := SameOrigin(t.o.URL, target)
		if err != nil {
			return nil, err
		}
		target = resolved
	}
	oauth := t.key != ""
	tok, err := t.authToken(ctx)
	if err != nil {
		return nil, err
	}
	for try := 0; ; try++ {
		resp, err := t.send(ctx, method, target, hdr, body, tok)
		if err != nil {
			return nil, err
		}
		switch {
		case resp.StatusCode == http.StatusUnauthorized && oauth && try == 0:
			resp.Body.Close() //nolint:errcheck // retried
			next, rerr := t.c.Refresh(ctx, t.key, tok)
			if rerr != nil {
				return nil, rerr
			}
			tok = next
			t.setToken(tok)
			continue
		case resp.StatusCode == http.StatusUnauthorized:
			resp.Body.Close() //nolint:errcheck // answered
			return nil, ErrLoginRequired
		case resp.StatusCode == http.StatusForbidden:
			challenge := resp.Header.Values("WWW-Authenticate")
			if scopes, ok := insufficientScope(challenge); ok {
				resp.Body.Close() //nolint:errcheck // answered
				return nil, &ScopeError{Challenge: challenge, Scopes: scopes}
			}
		}
		return resp, nil
	}
}

func (t *Transport) authToken(ctx context.Context) (string, error) {
	if t.key == "" {
		return t.o.Bearer, nil
	}
	tok, err := t.c.Token(ctx, t.key)
	if err != nil {
		return "", err
	}
	t.setToken(tok)
	return tok, nil
}

func (t *Transport) send(ctx context.Context, method, target string, hdr http.Header, body []byte, tok string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, method, target, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	for _, k := range [...]string{"Content-Type", "Accept", "Mcp-Session-Id", "Mcp-Protocol-Version", "Last-Event-Id"} {
		if v := hdr.Get(k); v != "" {
			req.Header.Set(k, v)
		}
	}
	for k, v := range t.o.Headers {
		req.Header.Set(k, v)
	}
	if tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	return t.c.http.Do(req)
}

func (t *Transport) setToken(tok string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.token = tok
}

// Event is one server-sent event.
type Event struct {
	Name string
	Data string
	Raw  []byte
}

// WithData gives the event with new data and the other fields kept.
func (e Event) WithData(data []byte) []byte {
	var b bytes.Buffer
	for line := range strings.SplitSeq(strings.TrimRight(string(e.Raw), "\n"), "\n") {
		if !strings.HasPrefix(line, "data:") {
			b.WriteString(line + "\n")
		}
	}
	b.WriteString("data: ")
	b.Write(data)
	b.WriteString("\n\n")
	return b.Bytes()
}

// ReadEvent reads one event up to its blank line.
func ReadEvent(rd *bufio.Reader) (Event, error) {
	var ev Event
	var data []string
	for {
		line, err := rd.ReadString('\n')
		ev.Raw = append(ev.Raw, line...)
		trim := strings.TrimRight(line, "\r\n")
		switch {
		case trim == "" && line != "":
			ev.Data = strings.Join(data, "\n")
			return ev, nil
		case strings.HasPrefix(trim, "event:"):
			ev.Name = strings.TrimSpace(strings.TrimPrefix(trim, "event:"))
		case strings.HasPrefix(trim, "data:"):
			data = append(data, strings.TrimPrefix(strings.TrimPrefix(trim, "data:"), " "))
		}
		if err != nil {
			ev.Data = strings.Join(data, "\n")
			return ev, err
		}
	}
}

// SameOrigin resolves ref against base and refuses another origin, so the
// token never goes to another host.
func SameOrigin(base, ref string) (string, error) {
	b, err := url.Parse(base)
	if err != nil {
		return "", err
	}
	u, err := b.Parse(ref)
	if err != nil {
		return "", err
	}
	if u.Scheme != b.Scheme || u.Host != b.Host {
		return "", fmt.Errorf("%w: %s", ErrOtherOrigin, u.Host)
	}
	return u.String(), nil
}

// Return is what the browser brings back to a return page.
type Return struct {
	State            string
	Code             string
	Iss              string
	Error            string
	ErrorDescription string
}

// ParseReturn reads a pasted return: the full address of the last page, or
// the bare code. A full address must carry the state of the flow.
func ParseReturn(raw, state string) (Return, error) {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
		if strings.ContainsAny(raw, " /?&") {
			return Return{}, errors.New("this is not the address of the last page; copy the full address from the browser")
		}
		return Return{State: state, Code: raw}, nil
	}
	q := u.Query()
	ret := Return{
		State: q.Get("state"), Code: q.Get("code"), Iss: q.Get("iss"),
		Error: q.Get("error"), ErrorDescription: q.Get("error_description"),
	}
	switch {
	case ret.Code == "" && ret.Error == "":
		return Return{}, errors.New("this address has no login code; copy the address after the login")
	case ret.State != state:
		return Return{}, fmt.Errorf("%w: start the login again", ErrStateMismatch)
	}
	return ret, nil
}
