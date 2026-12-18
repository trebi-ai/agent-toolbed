package toolbed

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"time"

	"github.com/trebi-ai/agent-toolbed/mcpauth"
)

// Logins is the login view of a bed: the login store, the OAuth client,
// and the questions of a terminal login.
type Logins struct {
	b      *Bed
	client *mcpauth.Client
	store  *mcpauth.Store
	err    error
}

// Logins opens the login store of the bed and the OAuth client once.
func (b *Bed) Logins() *Logins {
	b.loginsOnce.Do(func() {
		l := &Logins{b: b}
		l.store, l.err = b.store()
		if l.err == nil {
			l.client = mcpauth.NewClient(l.store, b.http, mcpauth.Config{ClientName: b.name})
		}
		b.loginsVal = l
	})
	return b.loginsVal
}

// Backend gives the backend of the login store.
func (l *Logins) Backend() mcpauth.Backend {
	if l.err != nil || l.store == nil {
		return ""
	}
	return l.store.Backend()
}

func (b *Bed) mcpEntry(tool string) (Declared, error) {
	d, ok := b.mcpSet().Lookup(tool)
	if !ok || d.Spec.MCP == nil {
		return Declared{}, fmt.Errorf("%w: %s has no mcp part", ErrNotFound, tool)
	}
	return d, nil
}

// MCPLoginOptions configures MCPLogin.
type MCPLoginOptions struct {
	Scopes []string
	Port   int
}

// MCPLogin logs in to an OAuth remote MCP server. It asks for an own app
// secret when needed and for permission to open the browser.
func (l *Logins) MCPLogin(ctx context.Context, tool string, o MCPLoginOptions) (mcpauth.Status, error) {
	if err := l.b.writable(); err != nil {
		return mcpauth.Status{}, err
	}
	if l.err != nil {
		return mcpauth.Status{}, l.err
	}
	d, err := l.b.mcpEntry(tool)
	if err != nil {
		return mcpauth.Status{}, err
	}
	s := d.Spec.MCP
	if s.Auth != MCPAuthOAuth || s.URL == "" {
		return mcpauth.Status{}, fmt.Errorf("%w: %s has no OAuth login", ErrNotFound, tool)
	}
	key, err := mcpauth.KeyFor(s.URL)
	if err != nil {
		return mcpauth.Status{}, err
	}
	st, err := l.client.Status(key)
	if err != nil {
		return mcpauth.Status{}, err
	}
	if st.LoggedIn {
		return st, nil
	}
	own, err := l.ownApp(ctx, tool, s, key)
	if err != nil {
		return mcpauth.Status{}, err
	}
	return l.browserLogin(ctx, tool, key, s, own, o)
}

// Logout ends the login of a tool and removes the stored secrets of it.
func (l *Logins) Logout(ctx context.Context, tool string) error {
	if err := l.b.writable(); err != nil {
		return err
	}
	if l.err != nil {
		return l.err
	}
	d, err := l.b.mcpEntry(tool)
	if err != nil {
		return err
	}
	s := d.Spec.MCP
	if s.Auth == MCPAuthOAuth {
		key, err := mcpauth.KeyFor(s.URL)
		if err != nil {
			return err
		}
		return l.client.Logout(ctx, key)
	}
	for _, name := range s.Env {
		if err := l.store.DeleteEnv(tool, name); err != nil {
			return err
		}
	}
	return nil
}

// MCPStatus is the login state of one MCP server of a tool.
type MCPStatus struct {
	Tool   string         `json:"tool"`
	Kind   MCPKind        `json:"kind"`
	Status mcpauth.Status `json:"status"`
	Fix    string         `json:"fix,omitempty"`
}

// MCPStatus gives the login state of each MCP server of the named tools,
// or of each declared MCP server with no names. It reaches no network.
func (l *Logins) MCPStatus(ctx context.Context, tools []string) ([]MCPStatus, error) {
	if l.err != nil {
		return nil, l.err
	}
	servers, err := l.b.MCPServers(ctx, MCPServersOptions{Tools: tools})
	if err != nil {
		return nil, err
	}
	out := make([]MCPStatus, 0, len(servers))
	for _, srv := range servers {
		ms := MCPStatus{Tool: srv.Tool, Kind: srv.Kind}
		switch srv.Kind {
		case MCPOAuth:
			key, kerr := mcpauth.KeyFor(srv.URL)
			if kerr != nil {
				return nil, kerr
			}
			st, serr := l.client.Status(key)
			if serr != nil {
				return nil, serr
			}
			ms.Status = st
		case MCPBearer, MCPStdio:
			if len(srv.Env) > 0 {
				all := true
				for _, name := range srv.Env {
					v, e := l.store.Env(srv.Tool, name)
					if e != nil {
						if !errors.Is(e, mcpauth.ErrNoValue) {
							return nil, e
						}
						all = false
						continue
					}
					if v == "" {
						all = false
					}
				}
				ms.Status.LoggedIn = all
			}
		case MCPHTTP:
			ms.Status.LoggedIn = true
		}
		if !ms.Status.LoggedIn {
			ms.Fix = fmt.Sprintf("%s mcp login %s", l.b.name, srv.Tool)
		}
		out = append(out, ms)
	}
	return out, nil
}

// TokenOptions configures Token. Env names the env variable when the tool
// has more than one.
type TokenOptions struct {
	Env    string
	Getenv func(string) string
}

// Token is one token that a local server uses.
type Token struct {
	Value   string    `json:"token"`
	Type    string    `json:"type"`
	Expires time.Time `json:"expires_at,omitzero"`
}

// Token returns a fresh token of a tool. An OAuth login renews under the
// login lock when the token ends soon. It never asks and never opens a
// browser.
func (l *Logins) Token(ctx context.Context, tool string, o TokenOptions) (Token, error) {
	if l.err != nil {
		return Token{}, l.err
	}
	d, err := l.b.mcpEntry(tool)
	if err != nil {
		return Token{}, err
	}
	s := d.Spec.MCP
	if s.Auth == MCPAuthOAuth {
		key, err := mcpauth.KeyFor(s.URL)
		if err != nil {
			return Token{}, err
		}
		value, err := l.client.Token(ctx, key)
		if err != nil {
			if errors.Is(err, mcpauth.ErrLoginRequired) {
				return Token{}, fmt.Errorf("%w: run `%s mcp login %s`", err, l.b.name, tool)
			}
			return Token{}, err
		}
		tok := Token{Value: value, Type: "Bearer"}
		if st, serr := l.client.Status(key); serr == nil {
			tok.Expires = st.Expiry
		}
		return tok, nil
	}
	name := o.Env
	if name == "" {
		switch len(s.Env) {
		case 1:
			name = s.Env[0]
		case 0:
			return Token{}, fmt.Errorf("%w: %s has no env name", ErrNotFound, tool)
		default:
			return Token{}, fmt.Errorf("%w: %s has %d env names; pass --env NAME", ErrInvalid, tool, len(s.Env))
		}
	}
	if o.Getenv != nil {
		if v := o.Getenv(name); v != "" {
			return Token{Value: v, Type: "Bearer"}, nil
		}
	}
	v, err := l.store.Env(tool, name)
	if err != nil {
		if errors.Is(err, mcpauth.ErrNoValue) {
			return Token{}, fmt.Errorf("%w: env %s has no value; run `%s mcp login %s`", err, name, l.b.name, tool)
		}
		return Token{}, err
	}
	return Token{Value: v, Type: "Bearer"}, nil
}

// MCPConnect runs the stdio bridge of one remote MCP server.
func (b *Bed) MCPConnect(ctx context.Context, tool string, in io.Reader, out io.Writer) error {
	l := b.Logins()
	if l.err != nil {
		return l.err
	}
	d, err := b.mcpEntry(tool)
	if err != nil {
		return err
	}
	s := d.Spec.MCP
	if s.URL == "" {
		return fmt.Errorf("%w: %s has no mcp url", ErrNotFound, tool)
	}
	switch s.Auth {
	case MCPAuthOAuth:
		key, err := mcpauth.KeyFor(s.URL)
		if err != nil {
			return err
		}
		br := l.client.Bridge(key, mcpauth.BridgeOptions{
			URL: s.URL, LoginHint: fmt.Sprintf("%s mcp login %s", b.name, tool), Logger: b.log,
		})
		return br.Serve(ctx, in, out)
	case MCPAuthBearer:
		name := ""
		if len(s.Env) == 1 {
			name = s.Env[0]
		}
		value := ""
		if name != "" {
			if b.env.Getenv != nil {
				value = b.env.Getenv(name)
			}
			if value == "" {
				v, err := l.store.Env(tool, name)
				if err != nil {
					if errors.Is(err, mcpauth.ErrNoValue) {
						return fmt.Errorf("%w: %s has no value", mcpauth.ErrNoValue, name)
					}
					return err
				}
				value = v
			}
		}
		if value == "" {
			return mcpauth.ErrNoValue
		}
		br := l.client.Bridge("", mcpauth.BridgeOptions{
			URL: s.URL, Bearer: value, LoginHint: fmt.Sprintf("%s login %s", b.name, tool), Logger: b.log,
		})
		return br.Serve(ctx, in, out)
	default:
		br := l.client.Bridge("", mcpauth.BridgeOptions{URL: s.URL, Logger: b.log})
		return br.Serve(ctx, in, out)
	}
}

func (l *Logins) ownApp(ctx context.Context, tool string, s *MCPSpec, key string) (*mcpauth.OwnApp, error) {
	if s.ClientID == "" {
		return nil, nil
	}
	secret, err := l.store.AppSecret(key)
	if errors.Is(err, mcpauth.ErrNoValue) {
		needSecret := true
		if srv, derr := l.client.Detect(ctx, s.URL); derr == nil && srv != nil && slices.Contains(srv.AuthMethods, "none") {
			needSecret = false
		}
		if needSecret {
			if l.b.asker == nil {
				return nil, ErrNeedsAnswer
			}
			sec, err := l.b.asker.Secret(ctx, Question{
				Kind: AskAppSecret, Subject: tool, Text: fmt.Sprintf("client secret of %s?", tool),
			})
			if err != nil {
				return nil, err
			}
			if sec != "" {
				if serr := l.store.SetAppSecret(key, sec); serr != nil {
					return nil, serr
				}
			}
			secret = sec
		}
	} else if err != nil {
		return nil, err
	}
	return &mcpauth.OwnApp{ClientID: s.ClientID, ClientSecret: secret}, nil
}

func (l *Logins) browserLogin(ctx context.Context, tool, key string, s *MCPSpec, own *mcpauth.OwnApp, o MCPLoginOptions) (mcpauth.Status, error) {
	if l.b.asker == nil {
		return mcpauth.Status{}, ErrNeedsAnswer
	}
	ok, err := l.b.asker.Confirm(ctx, Question{
		Kind: AskOpenBrowser, Subject: tool, Text: "open the browser to log in?", Default: true,
	})
	if err != nil {
		return mcpauth.Status{}, err
	}
	if !ok {
		return mcpauth.Status{}, nil
	}
	l.b.emit(Event{Kind: EventLoginStart, Command: "mcp login", Tool: tool, Part: PartLogin, Text: "opening the browser"})
	scopes := append(slices.Clone(s.Scopes), o.Scopes...)
	opts := mcpauth.LoopbackOptions{OpenURL: l.b.asker.OpenURL, Port: o.Port}
	if p, ok := l.b.asker.(interface {
		Paste(context.Context) (string, error)
	}); ok {
		opts.Paste = p.Paste
	}
	st, err := l.client.LoginLoopback(ctx, mcpauth.Login{
		Key: key, Tool: tool, URL: s.URL, Scopes: scopes, OwnApp: own,
	}, opts)
	if err != nil {
		l.b.emit(Event{Kind: EventLoginDone, Command: "mcp login", Tool: tool, Part: PartLogin, Text: err.Error(), Err: err.Error()})
		return st, err
	}
	l.b.emit(Event{Kind: EventLoginDone, Command: "mcp login", Tool: tool, Part: PartLogin, Text: "logged in"})
	return st, nil
}
