package toolbed

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/trebi-ai/agent-toolbed/mcpauth"
	"github.com/trebi-ai/agent-toolbed/statepack"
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

func (l *Logins) ownApp(ctx context.Context, tool string, s *MCPSpec, key string) (*mcpauth.OwnApp, error) { //nolint:funcorder // helpers after the exported methods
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

func (l *Logins) browserLogin(ctx context.Context, tool, key string, s *MCPSpec, own *mcpauth.OwnApp, o MCPLoginOptions) (mcpauth.Status, error) { //nolint:funcorder // helpers after the exported methods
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

// LoginKind names how a tool gives its login.
type LoginKind string

// The kinds of login of a tool.
const (
	LoginCommand LoginKind = "command"
	LoginOAuth   LoginKind = "oauth"
	LoginEnv     LoginKind = "env"
)

// LoginState names the state of a login.
type LoginState string

// The states of a login.
const (
	LoginOK      LoginState = "ok"
	LoginNeeded  LoginState = "needed"
	LoginEnded   LoginState = "ended"
	LoginFailed  LoginState = "failed"
	LoginSkipped LoginState = "skipped"
)

// LoginResult is one result of Login. Detail is the first line of the check
// output, the OAuth expiry, or "from the env". It never holds a secret.
type LoginResult struct {
	Tool   string     `json:"tool"`
	Kind   LoginKind  `json:"kind"`
	State  LoginState `json:"state"`
	Detail string     `json:"detail,omitempty"`
	Ran    bool       `json:"ran"`
	Fix    string     `json:"fix,omitempty"`
}

// LoginOptions configures Login. In, Out, and Err are the terminal of an
// interactive login command; nil means that there is no terminal.
type LoginOptions struct {
	Tools     []string
	In        io.Reader
	Out       io.Writer
	Err       io.Writer
	CheckOnly bool
	// checkTimeout bounds one check command. Zero is 20 seconds.
	checkTimeout time.Duration
}

const loginCheckTimeout = 20 * time.Second

type loginCacheEntry struct {
	State     LoginState `json:"state"`
	Detail    string     `json:"detail"`
	CheckedAt time.Time  `json:"checked_at"`
}

type loginTool struct {
	d    Declared
	kind LoginKind
}

// loginKindFor gives the kind of login of a tool entry, and false when the
// entry needs no login.
func loginKindFor(spec ToolSpec) (LoginKind, bool) {
	if len(spec.Check) > 0 || len(spec.Login) > 0 {
		return LoginCommand, true
	}
	if spec.MCP != nil {
		if spec.MCP.Auth == MCPAuthOAuth && spec.MCP.URL != "" {
			return LoginOAuth, true
		}
		if len(spec.MCP.Env) > 0 {
			return LoginEnv, true
		}
	}
	return "", false
}

func (l *Logins) loginFix(tool string, kind LoginKind, spec ToolSpec) string { //nolint:funcorder // helpers after the exported methods
	switch kind {
	case LoginOAuth:
		return fmt.Sprintf("%s mcp login %s", l.b.name, tool)
	case LoginEnv:
		return fmt.Sprintf("%s login %s", l.b.name, tool)
	case LoginCommand:
		if len(spec.Login) > 0 {
			return strings.Join(spec.Login, " ")
		}
		return fmt.Sprintf("%s login %s", l.b.name, tool)
	}
	return fmt.Sprintf("%s login %s", l.b.name, tool)
}

func (l *Logins) loginTools(names []string) ([]loginTool, error) { //nolint:funcorder // helpers after the exported methods
	set := l.b.Set()
	declared := map[string]Declared{}
	for _, d := range set.Tools() {
		declared[d.Name] = d
	}
	for _, n := range names {
		if _, ok := declared[n]; !ok {
			return nil, fmt.Errorf("%w: %s is not declared", ErrNotFound, n)
		}
	}
	var out []loginTool
	for _, d := range set.Tools() {
		if len(names) > 0 && !slices.Contains(names, d.Name) {
			continue
		}
		kind, ok := loginKindFor(d.Spec)
		if !ok {
			continue
		}
		out = append(out, loginTool{d: d, kind: kind})
	}
	return out, nil
}

// Login runs the check of each selected tool that needs a login, and logs
// in to each tool that needs it. With CheckOnly it asks nothing and runs no
// login command. It writes the results to cache/logins.json and emits
// EventLoginStart and EventLoginDone.
func (l *Logins) Login(ctx context.Context, o LoginOptions) ([]LoginResult, error) {
	if !o.CheckOnly {
		if err := l.b.writable(); err != nil {
			return nil, err
		}
	}
	sel, err := l.loginTools(o.Tools)
	if err != nil {
		return nil, err
	}
	timeout := o.checkTimeout
	if timeout <= 0 {
		timeout = loginCheckTimeout
	}
	results := make([]LoginResult, len(sel))
	if o.CheckOnly {
		var wg sync.WaitGroup
		sem := make(chan struct{}, 4)
		for i := range sel {
			wg.Add(1)
			go func(i int) {
				defer wg.Done()
				sem <- struct{}{}
				defer func() { <-sem }()
				results[i] = l.loginOne(ctx, sel[i], o, timeout)
			}(i)
		}
		wg.Wait()
		for _, r := range results {
			l.emitLogin(r)
		}
	} else {
		for i := range sel {
			l.b.emit(Event{Kind: EventLoginStart, Command: "login", Tool: sel[i].d.Name, Part: PartLogin})
			results[i] = l.loginOne(ctx, sel[i], o, timeout)
			l.b.emit(loginDoneEvent(results[i]))
		}
	}
	if err := l.saveLoginCache(results); err != nil {
		return results, err
	}
	return results, nil
}

func (l *Logins) emitLogin(r LoginResult) { //nolint:funcorder // helpers after the exported methods
	l.b.emit(Event{Kind: EventLoginStart, Command: "login", Tool: r.Tool, Part: PartLogin})
	l.b.emit(loginDoneEvent(r))
}

func loginDoneEvent(r LoginResult) Event {
	e := Event{Kind: EventLoginDone, Command: "login", Tool: r.Tool, Part: PartLogin,
		Text: string(r.State), Err: ""}
	if r.Detail != "" {
		e.Text = r.Detail
	}
	if r.State == LoginFailed {
		e.Err = r.Detail
	}
	return e
}

func (l *Logins) loginOne(ctx context.Context, t loginTool, o LoginOptions, timeout time.Duration) LoginResult { //nolint:funcorder // helpers after the exported methods
	res := LoginResult{Tool: t.d.Name, Kind: t.kind}
	switch t.kind {
	case LoginCommand:
		return l.loginCommand(ctx, t, o, timeout, res)
	case LoginOAuth:
		return l.loginOAuth(ctx, t, o, res)
	case LoginEnv:
		return l.loginEnv(ctx, t, o, res)
	}
	res.State = LoginSkipped
	return res
}

func (l *Logins) loginCommand(ctx context.Context, t loginTool, o LoginOptions, timeout time.Duration, res LoginResult) LoginResult { //nolint:gocyclo,funcorder // one branch per check and login step
	spec := t.d.Spec
	if len(spec.Check) > 0 {
		ok, detail := l.runCheck(ctx, spec.Check, timeout)
		if ok {
			res.State, res.Detail = LoginOK, detail
			return res
		}
		loginLine := strings.Join(spec.Login, " ")
		if len(spec.Login) == 0 {
			res.State, res.Detail, res.Fix = LoginNeeded, detail, l.loginFix(t.d.Name, t.kind, spec)
			return res
		}
		if o.CheckOnly {
			res.State, res.Detail, res.Fix = LoginNeeded, detail, loginLine
			return res
		}
		okAsk, err := l.b.confirm(ctx, Question{Kind: AskRunLogin, Subject: t.d.Name,
			Text: "run " + loginLine + "?", Default: true})
		if err != nil {
			if errors.Is(err, ErrNeedsAnswer) {
				res.State, res.Detail, res.Fix = LoginNeeded, detail, loginLine
			} else {
				res.State, res.Detail, res.Fix = LoginFailed, firstLine(err.Error()), loginLine
			}
			return res
		}
		if !okAsk {
			res.State, res.Detail, res.Fix = LoginSkipped, detail, loginLine
			return res
		}
		res.Ran = true
		runErr := l.runLogin(ctx, spec.Login, o)
		ok, detail2 := l.runCheck(ctx, spec.Check, timeout)
		if ok {
			res.State, res.Detail = LoginOK, detail2
			return res
		}
		res.State, res.Fix = LoginFailed, loginLine
		switch {
		case detail2 != "":
			res.Detail = detail2
		case runErr != nil:
			res.Detail = firstLine(runErr.Error())
		default:
			res.Detail = detail
		}
		return res
	}
	if len(spec.Login) > 0 {
		loginLine := strings.Join(spec.Login, " ")
		if o.CheckOnly {
			res.State, res.Fix = LoginNeeded, loginLine
			return res
		}
		okAsk, err := l.b.confirm(ctx, Question{Kind: AskRunLogin, Subject: t.d.Name,
			Text: "run " + loginLine + "?", Default: true})
		if err != nil {
			if errors.Is(err, ErrNeedsAnswer) {
				res.State, res.Fix = LoginNeeded, loginLine
			} else {
				res.State, res.Detail, res.Fix = LoginFailed, firstLine(err.Error()), loginLine
			}
			return res
		}
		if !okAsk {
			res.State, res.Fix = LoginSkipped, loginLine
			return res
		}
		res.Ran = true
		if err := l.runLogin(ctx, spec.Login, o); err != nil {
			res.State, res.Detail, res.Fix = LoginFailed, firstLine(err.Error()), loginLine
			return res
		}
		res.State = LoginOK
		return res
	}
	res.State = LoginSkipped
	return res
}

func (l *Logins) loginOAuth(ctx context.Context, t loginTool, o LoginOptions, res LoginResult) LoginResult { //nolint:funcorder // helpers after the exported methods
	fix := l.loginFix(t.d.Name, LoginOAuth, ToolSpec{})
	if l.err != nil {
		res.State, res.Detail, res.Fix = LoginFailed, firstLine(l.err.Error()), fix
		return res
	}
	s := t.d.Spec.MCP
	key, err := mcpauth.KeyFor(s.URL)
	if err != nil {
		res.State, res.Detail, res.Fix = LoginFailed, firstLine(err.Error()), fix
		return res
	}
	st, err := l.client.Status(key)
	if err != nil {
		res.State, res.Detail, res.Fix = LoginFailed, firstLine(err.Error()), fix
		return res
	}
	if st.Ended != nil {
		res.State, res.Detail, res.Fix = LoginEnded, st.Ended.Reason, fix
		return res
	}
	if st.LoggedIn {
		res.State, res.Detail = LoginOK, expiryDetail(st.Expiry)
		return res
	}
	if o.CheckOnly {
		res.State, res.Fix = LoginNeeded, fix
		return res
	}
	st, err = l.MCPLogin(ctx, t.d.Name, MCPLoginOptions{})
	if err != nil {
		if errors.Is(err, ErrNeedsAnswer) {
			res.State, res.Fix = LoginNeeded, fix
		} else {
			res.State, res.Detail, res.Fix = LoginFailed, firstLine(err.Error()), fix
		}
		return res
	}
	res.Ran = true
	if !st.LoggedIn {
		res.State, res.Fix = LoginSkipped, fix
		return res
	}
	res.State, res.Detail = LoginOK, expiryDetail(st.Expiry)
	return res
}

func (l *Logins) loginEnv(ctx context.Context, t loginTool, o LoginOptions, res LoginResult) LoginResult { //nolint:gocyclo,funcorder // one branch per env name
	fix := l.loginFix(t.d.Name, LoginEnv, ToolSpec{})
	if l.err != nil {
		res.State, res.Detail, res.Fix = LoginFailed, firstLine(l.err.Error()), fix
		return res
	}
	names := t.d.Spec.MCP.Env
	var missing []string
	allEnv := true
	for _, name := range names {
		if l.b.getenvValue(name) != "" {
			continue
		}
		allEnv = false
		v, err := l.store.Env(t.d.Name, name)
		if err == nil && v != "" {
			continue
		}
		if err != nil && !errors.Is(err, mcpauth.ErrNoValue) {
			res.State, res.Detail, res.Fix = LoginFailed, firstLine(err.Error()), fix
			return res
		}
		missing = append(missing, name)
	}
	if len(missing) == 0 {
		res.State = LoginOK
		if allEnv {
			res.Detail = "from the env"
		}
		return res
	}
	if o.CheckOnly {
		res.State, res.Fix = LoginNeeded, fix
		return res
	}
	for _, name := range missing {
		val, err := l.b.secret(ctx, Question{Kind: AskEnvValue, Subject: t.d.Name, Text: name + ":"})
		if err != nil {
			if errors.Is(err, ErrNeedsAnswer) {
				res.State, res.Fix = LoginNeeded, fix
			} else {
				res.State, res.Detail, res.Fix = LoginFailed, firstLine(err.Error()), fix
			}
			return res
		}
		if val == "" {
			res.State, res.Fix = LoginSkipped, fix
			return res
		}
		if err := l.store.SetEnv(t.d.Name, name, val); err != nil {
			res.State, res.Detail, res.Fix = LoginFailed, firstLine(err.Error()), fix
			return res
		}
		res.Ran = true
	}
	res.State = LoginOK
	return res
}

func expiryDetail(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339)
}

func firstLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexAny(s, "\r\n"); i >= 0 {
		s = strings.TrimSpace(s[:i])
	}
	if utf8.RuneCountInString(s) > 120 {
		s = string([]rune(s)[:120])
	}
	return s
}

func (l *Logins) runCheck(ctx context.Context, argv []string, timeout time.Duration) (bool, string) { //nolint:funcorder // helpers after the exported methods
	prog, ok := lookPath(argv[0], l.b.home.Bin()+string(os.PathListSeparator)+l.b.pathText())
	if !ok {
		return false, argv[0] + ": not found"
	}
	cctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(cctx, prog, argv[1:]...)
	cmd.Env = l.b.probeEnv()
	cmd.Stdin = nil
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	err := cmd.Run()
	detail := firstLine(out.String())
	if err == nil {
		return true, detail
	}
	if detail == "" {
		if errors.Is(cctx.Err(), context.DeadlineExceeded) {
			return false, "timed out"
		}
		return false, firstLine(err.Error())
	}
	return false, detail
}

func (l *Logins) runLogin(ctx context.Context, argv []string, o LoginOptions) error { //nolint:funcorder // helpers after the exported methods
	prog, ok := lookPath(argv[0], l.b.home.Bin()+string(os.PathListSeparator)+l.b.pathText())
	if !ok {
		return fmt.Errorf("%s: command not found", argv[0])
	}
	cmd := exec.CommandContext(ctx, prog, argv[1:]...)
	cmd.Env = l.b.probeEnv()
	cmd.Stdin, cmd.Stdout, cmd.Stderr = o.In, o.Out, o.Err
	return cmd.Run()
}

func loginCachePath(home Home) string { return filepath.Join(home.Cache(), "logins.json") }

func readLoginCache(home Home) (map[string]loginCacheEntry, error) {
	path := loginCachePath(home)
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return map[string]loginCacheEntry{}, nil
	}
	if err != nil {
		return nil, err
	}
	out := map[string]loginCacheEntry{}
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, fmt.Errorf("read %s: %w", path, err)
	}
	return out, nil
}

func (l *Logins) saveLoginCache(results []LoginResult) error { //nolint:funcorder // helpers after the exported methods
	if len(results) == 0 {
		return nil
	}
	entries, err := readLoginCache(l.b.home)
	if err != nil {
		entries = map[string]loginCacheEntry{}
	}
	now := time.Now().UTC().Truncate(time.Second)
	for _, r := range results {
		entries[r.Tool] = loginCacheEntry{State: r.State, Detail: r.Detail, CheckedAt: now}
	}
	data, err := json.MarshalIndent(entries, "", "  ")
	if err != nil {
		return err
	}
	return writeFile(loginCachePath(l.b.home), append(data, '\n'))
}

// Cached reads cache/logins.json. It runs no command and reaches no network.
// List uses it, so ls runs no command.
func (l *Logins) Cached() (map[string]LoginResult, error) {
	entries, err := readLoginCache(l.b.home)
	if err != nil {
		return nil, err
	}
	set := l.b.Set()
	out := make(map[string]LoginResult, len(entries))
	for tool, e := range entries {
		r := LoginResult{Tool: tool, State: e.State, Detail: e.Detail}
		if d, ok := set.Lookup(tool); ok {
			if kind, ok := loginKindFor(d.Spec); ok {
				r.Kind = kind
				if r.State == LoginNeeded || r.State == LoginEnded || r.State == LoginFailed {
					r.Fix = l.loginFix(tool, kind, d.Spec)
				}
			}
		}
		out[tool] = r
	}
	return out, nil
}

// Pending gives the count of declared tools whose login is not done, from
// the cached results and the store. It runs no command.
func (l *Logins) Pending() (int, error) {
	cached, err := l.Cached()
	if err != nil {
		return 0, err
	}
	n := 0
	for _, d := range l.b.Set().Tools() {
		kind, ok := loginKindFor(d.Spec)
		if !ok {
			continue
		}
		if r, ok := cached[d.Name]; ok {
			if r.State != LoginOK && r.State != LoginSkipped {
				n++
			}
			continue
		}
		if !l.storedLoginOK(d, kind) {
			n++
		}
	}
	return n, nil
}

func (l *Logins) storedLoginOK(d Declared, kind LoginKind) bool { //nolint:funcorder // helpers after the exported methods
	switch kind {
	case LoginCommand:
		return false
	case LoginOAuth:
		if l.err != nil {
			return false
		}
		key, err := mcpauth.KeyFor(d.Spec.MCP.URL)
		if err != nil {
			return false
		}
		st, err := l.client.Status(key)
		return err == nil && st.LoggedIn
	case LoginEnv:
		if l.err != nil {
			return false
		}
		for _, name := range d.Spec.MCP.Env {
			if l.b.getenvValue(name) != "" {
				continue
			}
			v, err := l.store.Env(d.Name, name)
			if err != nil || v == "" {
				return false
			}
		}
		return true
	}
	return false
}

func (l *Logins) checkEnvName(tool, name string) error { //nolint:funcorder // helpers after the exported methods
	d, ok := l.b.Set().Lookup(tool)
	if !ok {
		return fmt.Errorf("%w: %s is not declared", ErrNotFound, tool)
	}
	if d.Spec.MCP == nil || !slices.Contains(d.Spec.MCP.Env, name) {
		return fmt.Errorf("%w: %s does not list env %s", ErrInvalid, tool, name)
	}
	return nil
}

// stateStoreLogins gives one statepack.Login for each OAuth login and each
// env name of the selected tools. A state pack moves the login folders of
// the tools, not the toolbed store.
func (b *Bed) stateStoreLogins(names []string, set Set) []statepack.Login { //nolint:gocyclo,funcorder // one branch per login kind
	l := b.Logins()
	backend := string(l.Backend())
	var out []statepack.Login
	for _, n := range names {
		d, ok := set.Lookup(n)
		if !ok || d.Spec.MCP == nil {
			continue
		}
		s := d.Spec.MCP
		command := fmt.Sprintf("%s login %s", b.name, n)
		if s.Auth == MCPAuthOAuth && s.URL != "" {
			found := false
			if l.err == nil && l.store != nil {
				if key, err := mcpauth.KeyFor(s.URL); err == nil {
					if _, err := l.store.Load(key); err == nil {
						found = true
					}
				}
			}
			out = append(out, statepack.Login{Tool: n, Store: statepack.StoreToolbed,
				Detail: backend, Found: found, Command: command})
		}
		for _, name := range s.Env {
			found := b.getenvValue(name) != ""
			if !found && l.err == nil && l.store != nil {
				if v, err := l.store.Env(n, name); err == nil && v != "" {
					found = true
				}
			}
			out = append(out, statepack.Login{Tool: n, Store: statepack.StoreToolbed,
				Detail: backend, Found: found, Command: command})
		}
	}
	return out
}

// SetEnv keeps one env value of the tool in the store. Name must be in the
// mcp.env list of the merged entry.
func (l *Logins) SetEnv(ctx context.Context, tool, name, value string) error {
	if err := l.b.writable(); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := l.checkEnvName(tool, name); err != nil {
		return err
	}
	if l.err != nil {
		return l.err
	}
	return l.store.SetEnv(tool, name, value)
}

// DeleteEnv removes one env value of the tool from the store. Name must be
// in the mcp.env list of the merged entry.
func (l *Logins) DeleteEnv(ctx context.Context, tool, name string) error {
	if err := l.b.writable(); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := l.checkEnvName(tool, name); err != nil {
		return err
	}
	if l.err != nil {
		return l.err
	}
	return l.store.DeleteEnv(tool, name)
}
