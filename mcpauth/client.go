package mcpauth

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"
)

var (
	// ErrLoginRequired is a login with no usable token: never logged in,
	// logged out, or a refresh that the server refused.
	ErrLoginRequired = errors.New("log in again")
	// ErrLoginEnded is a token that was dropped now, because the server
	// refused to renew it. Only the call that drops the token gets it.
	ErrLoginEnded = fmt.Errorf("%w: the server ended the login", ErrLoginRequired)
	// ErrNoRegistration is a server that offers no way to get a client.
	// The user adds their own app.
	ErrNoRegistration = errors.New("the login server needs your own app")
	// ErrFlowExpired is a code that came after the flow ended.
	ErrFlowExpired = errors.New("the login took too long; start it again")
	// ErrNoLogin is a server that answers without a login.
	ErrNoLogin = errors.New("the server does not need a login")
	// ErrStateMismatch is a return from another login.
	ErrStateMismatch = errors.New("mcpauth: the return is from another login")
)

// Steps that errors name.
const (
	stepDiscover  = "discover"
	stepRegister  = "register"
	stepAuthorize = "authorize"
	stepExchange  = "exchange"
	stepRefresh   = "refresh"
	stepRevoke    = "revoke"
)

const (
	flowTTL     = 10 * time.Minute
	refreshSkew = 60 * time.Second
)

// Error is a failed step. Err is a *ResponseError when the server answered
// with an OAuth error.
type Error struct {
	Step string
	Err  error
}

// ResponseError is an OAuth error answer (RFC 6749 §5.2).
type ResponseError struct {
	Status      int
	Code        string
	Description string
}

// Config is the identity of the client at an auth server.
type Config struct {
	ClientName     string // shown on the consent page and the probe
	ClientURI      string // the client home page, left out when empty
	CIMDURL        string // client ID metadata document URL; empty turns CIMD off
	ExtraRedirects []string
	Now            func() time.Time
}

// OwnApp is the app that the user registered with the service.
type OwnApp struct {
	ClientID     string
	ClientSecret string
}

// Login is one login of an online MCP server. Key is the login key from
// KeyFor or AccountKey; an empty Key is KeyFor(URL).
type Login struct {
	Key          string
	Tool         string
	URL          string
	Scopes       []string
	Registration string // RegAuto when empty
	OwnApp       *OwnApp
}

// ReturnAddr is where the browser comes back. StatePrefix starts the state
// value.
type ReturnAddr struct {
	URL         string
	StatePrefix string
}

// Flow is one started login. It holds the PKCE verifier, so it stays in
// the memory only.
type Flow struct {
	Key      string
	State    string
	AuthURL  string
	Return   string
	Expires  time.Time
	Scopes   []string
	verifier string
	server   Server
	client   Registration
}

// Status is what a user may see of a login. It has no secret.
type Status struct {
	LoggedIn     bool      `json:"logged_in"`
	Server       string    `json:"server,omitempty"`
	Issuer       string    `json:"issuer,omitempty"`
	ClientKind   string    `json:"client_kind,omitempty"`
	ClientID     string    `json:"client_id,omitempty"`
	Scopes       []string  `json:"scopes,omitempty"`
	Expiry       time.Time `json:"expires_at,omitzero"`
	Renewable    bool      `json:"renewable"`
	Registration string    `json:"registration,omitempty"`
	Ended        *Ended    `json:"ended,omitempty"`
	Key          string    `json:"key"`
	Tool         string    `json:"tool,omitempty"`
}

// Client is the OAuth client. It is safe for concurrent use.
type Client struct {
	store *Store
	http  *http.Client
	cfg   Config
}

// NewClient returns a client. A nil http client uses http.DefaultClient.
func NewClient(store *Store, hc *http.Client, cfg Config) *Client {
	if hc == nil {
		hc = http.DefaultClient
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.ClientName == "" {
		cfg.ClientName = "mcp client"
	}
	return &Client{store: store, http: hc, cfg: cfg}
}

func (e *Error) Error() string { return e.Step + ": " + e.Err.Error() }

func (e *Error) Unwrap() error { return e.Err }

func (e *ResponseError) Error() string {
	if e.Description != "" {
		return e.Code + ": " + e.Description
	}
	if e.Code != "" {
		return e.Code
	}
	return fmt.Sprintf("status %d", e.Status)
}

// Expired reports whether the flow ended at t.
func (f *Flow) Expired(t time.Time) bool { return !t.Before(f.Expires) }

// Begin discovers the server, gets a client, and makes the authorize
// address with PKCE S256, state, and resource.
func (c *Client) Begin(ctx context.Context, l Login, ret ReturnAddr) (*Flow, error) {
	return c.begin(ctx, l, ret, nil)
}

// StepUp starts a new login that adds the scopes of a 403
// insufficient_scope challenge to the current ones.
func (c *Client) StepUp(ctx context.Context, l Login, ret ReturnAddr, challenge []string) (*Flow, error) {
	more, ok := insufficientScope(challenge)
	if !ok {
		return nil, stepErr(stepAuthorize, errors.New("the answer is not an insufficient_scope challenge"))
	}
	return c.begin(ctx, l, ret, more)
}

// Finish swaps the code for tokens and keeps them. iss is the issuer of
// the answer (RFC 9207); an empty one is not checked, because a pasted
// bare code has none.
func (c *Client) Finish(ctx context.Context, f *Flow, code, iss string) error {
	if f.Expired(c.cfg.Now()) {
		return stepErr(stepExchange, ErrFlowExpired)
	}
	if iss != "" && strings.TrimSuffix(iss, "/") != strings.TrimSuffix(f.server.Issuer, "/") {
		return stepErr(stepExchange, fmt.Errorf("the answer comes from %s, not from %s", iss, f.server.Issuer))
	}
	if strings.TrimSpace(code) == "" {
		return stepErr(stepExchange, errors.New("no code"))
	}
	tok, err := c.tokenRequest(ctx, f.server, f.client, url.Values{
		"grant_type":    {"authorization_code"},
		"code":          {code},
		"redirect_uri":  {f.Return},
		"code_verifier": {f.verifier},
		"resource":      {f.server.Resource},
	}, f.Scopes)
	if err != nil {
		return stepErr(stepExchange, err)
	}
	unlock, err := c.store.Lock(ctx, f.Key)
	if err != nil {
		return stepErr(stepExchange, err)
	}
	defer unlock()
	rec, err := c.load(f.Key)
	if err != nil {
		return err
	}
	srv, client := f.server, f.client
	rec.Server, rec.Client, rec.Token, rec.Ended = &srv, &client, tok, nil
	return c.store.Save(f.Key, rec)
}

// Token returns a valid access token. It renews one that ends within a
// minute. A refused refresh drops the token and returns ErrLoginRequired;
// a network error keeps it.
func (c *Client) Token(ctx context.Context, key string) (string, error) {
	return c.token(ctx, key, false)
}

// Refresh renews the token now, for a server that refused it before its
// expiry. It returns the new access token.
func (c *Client) Refresh(ctx context.Context, key, rejected string) (string, error) {
	unlock, err := c.store.Lock(ctx, key)
	if err != nil {
		return "", err
	}
	defer unlock()
	rec, err := c.load(key)
	if err != nil {
		return "", err
	}
	t := rec.Token
	if t == nil || rec.Server == nil || rec.Client == nil {
		return "", ErrLoginRequired
	}
	if t.AccessToken != rejected && (t.Expiry.IsZero() || c.cfg.Now().Before(t.Expiry)) {
		return t.AccessToken, nil
	}
	return c.renewLocked(ctx, key, rec)
}

// Logout revokes the tokens at the server when it can (RFC 7009) and drops
// them. The server and client stay for the next login. A failed revoke
// still logs out; its error comes back for the log.
func (c *Client) Logout(ctx context.Context, key string) error {
	return c.drop(ctx, key, false)
}

// Forget revokes the tokens and drops the whole record.
func (c *Client) Forget(ctx context.Context, key string) error {
	return c.drop(ctx, key, true)
}

// Status returns the login without a secret.
func (c *Client) Status(key string) (Status, error) {
	rec, err := c.load(key)
	if err != nil {
		return Status{}, err
	}
	st := Status{Key: key, Tool: rec.Tool, Ended: rec.Ended}
	if rec.Server != nil {
		st.Server, st.Issuer = rec.Server.Resource, rec.Server.Issuer
		st.Registration = c.Registration(*rec.Server)
	}
	if rec.Client != nil {
		st.ClientKind, st.ClientID = rec.Client.Kind, rec.Client.ID
	}
	if t := rec.Token; t != nil {
		st.LoggedIn = t.RefreshToken != "" || t.Expiry.IsZero() || c.cfg.Now().Before(t.Expiry)
		st.Scopes, st.Expiry, st.Renewable = t.Scopes, t.Expiry, t.RefreshToken != ""
	}
	return st, nil
}

// LoopbackOptions configures LoginLoopback.
type LoopbackOptions struct {
	OpenURL func(ctx context.Context, url string) error
	Port    int
	Wait    time.Duration
	Paste   func(ctx context.Context) (string, error)
}

type loopbackReturn struct {
	ret Return
	err error
}

// LoginLoopback listens on 127.0.0.1, starts a login that returns to the
// listener, opens the browser, and waits for the code. A callback, a
// pasted address, or the wait ends it.
func (c *Client) LoginLoopback(ctx context.Context, l Login, o LoopbackOptions) (Status, error) {
	key, err := loginKey(l)
	if err != nil {
		return Status{}, err
	}
	rec, err := c.load(key)
	if err != nil {
		return Status{}, err
	}
	ln, err := listenLoopback(ctx, rec.Client, o.Port)
	if err != nil {
		return Status{}, err
	}
	port := ln.Addr().(*net.TCPAddr).Port //nolint:forcetypeassert // TCPListener on 127.0.0.1 gives a TCP address
	redirect := fmt.Sprintf("http://127.0.0.1:%d/callback", port)
	flow, err := c.Begin(ctx, l, ReturnAddr{URL: redirect})
	if err != nil {
		_ = ln.Close() // the begin error wins
		return Status{}, err
	}
	results := make(chan loopbackReturn, 1)
	srv := newLoopbackServer(flow.State, results)
	go func() { _ = srv.Serve(ln) }()  //nolint:errcheck // the server closes when the login ends
	defer func() { _ = srv.Close() }() // the login is done
	if o.OpenURL != nil {
		if err := o.OpenURL(ctx, flow.AuthURL); err != nil {
			return Status{}, err
		}
	}
	ret, err := waitReturn(ctx, flow, o, results)
	if err != nil {
		return Status{}, err
	}
	if ret.Error != "" {
		return Status{}, &ResponseError{Code: ret.Error, Description: ret.ErrorDescription}
	}
	if err := c.Finish(ctx, flow, ret.Code, ret.Iss); err != nil {
		return Status{}, err
	}
	return c.Status(key)
}

func newLoopbackServer(state string, results chan<- loopbackReturn) *http.Server {
	mux := http.NewServeMux()
	mux.HandleFunc("/callback", func(w http.ResponseWriter, r *http.Request) {
		raw := "http://" + r.Host + r.URL.RequestURI()
		ret, err := ParseReturn(raw, state)
		select {
		case results <- loopbackReturn{ret: ret, err: err}:
		default:
		}
		writeCallbackPage(w, err)
	})
	return &http.Server{Handler: mux, ReadHeaderTimeout: 10 * time.Second}
}

func writeCallbackPage(w http.ResponseWriter, err error) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	if err != nil {
		_, _ = io.WriteString(w, "<!doctype html><html><body><p>The login did not finish. You can close this window.</p></body></html>")
		return
	}
	_, _ = io.WriteString(w, "<!doctype html><html><body><p>The login is complete. You can close this window.</p></body></html>")
}

func waitReturn(ctx context.Context, flow *Flow, o LoopbackOptions, results <-chan loopbackReturn) (Return, error) {
	wait := o.Wait
	if wait <= 0 {
		wait = flowTTL
	}
	waitCtx, cancel := context.WithTimeout(ctx, wait)
	defer cancel()
	type pasted struct {
		raw string
		err error
	}
	pasteCh := make(chan pasted, 1)
	if o.Paste != nil {
		go func() {
			raw, err := o.Paste(waitCtx)
			pasteCh <- pasted{raw: raw, err: err}
		}()
	}
	select {
	case r := <-results:
		return r.ret, r.err
	case p := <-pasteCh:
		if p.err != nil {
			return Return{}, p.err
		}
		return ParseReturn(strings.TrimSpace(p.raw), flow.State)
	case <-waitCtx.Done():
		if ctx.Err() != nil {
			return Return{}, ctx.Err()
		}
		return Return{}, stepErr(stepExchange, ErrFlowExpired)
	}
}

// listenLoopback listens on 127.0.0.1: the port of the stored DCR redirect
// when it is free, else port, else a free port.
func listenLoopback(ctx context.Context, client *Registration, port int) (net.Listener, error) {
	var lc net.ListenConfig
	listen := func(addr string) (net.Listener, error) { return lc.Listen(ctx, "tcp", addr) }
	if client != nil {
		for _, raw := range client.RedirectURIs {
			u, err := url.Parse(raw)
			if err != nil || u.Hostname() != "127.0.0.1" || u.Port() == "" {
				continue
			}
			ln, err := listen("127.0.0.1:" + u.Port())
			if err == nil {
				return ln, nil
			}
		}
	}
	if port != 0 {
		return listen(fmt.Sprintf("127.0.0.1:%d", port))
	}
	return listen("127.0.0.1:0")
}

func (c *Client) begin(ctx context.Context, l Login, ret ReturnAddr, more []string) (*Flow, error) {
	if ret.URL == "" {
		return nil, stepErr(stepAuthorize, errors.New("no return address"))
	}
	key, err := loginKey(l)
	if err != nil {
		return nil, err
	}
	rec, err := c.load(key)
	if err != nil {
		return nil, err
	}
	srv, err := c.Detect(ctx, l.URL)
	if err != nil {
		return nil, err
	}
	if srv == nil {
		return nil, stepErr(stepDiscover, ErrNoLogin)
	}
	client, err := c.client(ctx, l, *srv, rec.Client, ret.URL)
	if err != nil {
		return nil, c.keepServer(key, l, rec, srv, err)
	}
	scopes := loginScopes(srv, rec, l, more)
	state, verifier, authURL, err := newAuthRequest(srv, client, ret, scopes)
	if err != nil {
		return nil, stepErr(stepAuthorize, err)
	}
	rec.Server, rec.Client = srv, client
	if l.Tool != "" {
		rec.Tool = l.Tool
	}
	if err := c.store.Save(key, rec); err != nil {
		return nil, stepErr(stepRegister, err)
	}
	return &Flow{
		Key: key, State: state, AuthURL: authURL, Return: ret.URL,
		Expires: c.cfg.Now().Add(flowTTL), Scopes: scopes,
		verifier: verifier, server: *srv, client: *client,
	}, nil
}

// keepServer stores the server of a login that needs the own app, so the
// status tells the user to bring one. It returns err.
func (c *Client) keepServer(key string, l Login, rec Record, srv *Server, err error) error {
	if !errors.Is(err, ErrNoRegistration) {
		return err
	}
	rec.Server = srv
	if l.Tool != "" {
		rec.Tool = l.Tool
	}
	if serr := c.store.Save(key, rec); serr != nil {
		return stepErr(stepRegister, serr)
	}
	return err
}

func (c *Client) token(ctx context.Context, key string, force bool) (string, error) {
	unlock, err := c.store.Lock(ctx, key)
	if err != nil {
		return "", err
	}
	defer unlock()
	rec, err := c.load(key)
	if err != nil {
		return "", err
	}
	t := rec.Token
	if t == nil || rec.Server == nil || rec.Client == nil {
		return "", ErrLoginRequired
	}
	if !force && (t.Expiry.IsZero() || c.cfg.Now().Add(refreshSkew).Before(t.Expiry)) {
		return t.AccessToken, nil
	}
	return c.renewLocked(ctx, key, rec)
}

// renewLocked sends the refresh grant of a record. The caller holds the
// lock of the login.
func (c *Client) renewLocked(ctx context.Context, key string, rec Record) (string, error) {
	t := rec.Token
	if t.RefreshToken == "" {
		rec.Token = nil
		rec.Ended = &Ended{At: c.cfg.Now(), Reason: "no refresh token"}
		if err := c.store.Save(key, rec); err != nil {
			return "", err
		}
		return "", ErrLoginEnded
	}
	next, err := c.tokenRequest(ctx, *rec.Server, *rec.Client, url.Values{
		"grant_type":    {"refresh_token"},
		"refresh_token": {t.RefreshToken},
		"resource":      {rec.Server.Resource},
	}, t.Scopes)
	var re *ResponseError
	switch {
	case errors.As(err, &re) && (re.Code == "invalid_grant" || re.Code == "invalid_client" || re.Code == "unauthorized_client"):
		rec.Token = nil
		rec.Ended = &Ended{At: c.cfg.Now(), Reason: "the server refused the refresh"}
		if serr := c.store.Save(key, rec); serr != nil {
			return "", serr
		}
		return "", fmt.Errorf("%w: %w", ErrLoginEnded, stepErr(stepRefresh, err))
	case err != nil:
		return "", stepErr(stepRefresh, err)
	}
	if next.RefreshToken == "" {
		next.RefreshToken = t.RefreshToken // the server did not rotate it
	}
	rec.Token = next
	rec.Ended = nil
	if err := c.store.Save(key, rec); err != nil {
		return "", err
	}
	return next.AccessToken, nil
}

func (c *Client) drop(ctx context.Context, key string, all bool) error {
	unlock, err := c.store.Lock(ctx, key)
	if err != nil {
		return err
	}
	defer unlock()
	rec, err := c.load(key)
	if err != nil {
		return err
	}
	var revokeErr error
	if t := rec.Token; t != nil && rec.Server != nil && rec.Client != nil && rec.Server.RevokeURL != "" {
		if t.RefreshToken != "" {
			revokeErr = c.revoke(ctx, *rec.Server, *rec.Client, t.RefreshToken, "refresh_token")
		}
		revokeErr = errors.Join(revokeErr, c.revoke(ctx, *rec.Server, *rec.Client, t.AccessToken, "access_token"))
	}
	if all {
		err = c.store.Delete(key)
	} else if rec.Token != nil {
		rec.Token = nil
		rec.Ended = nil
		err = c.store.Save(key, rec)
	}
	return errors.Join(stepErr(stepRevoke, revokeErr), err)
}

// load reads the record. No record is an empty one.
func (c *Client) load(key string) (Record, error) {
	rec, err := c.store.Load(key)
	if errors.Is(err, ErrNoRecord) {
		return Record{}, nil
	}
	return rec, err
}

func loginKey(l Login) (string, error) {
	if l.Key != "" {
		return l.Key, nil
	}
	return KeyFor(l.URL)
}

func stepErr(step string, err error) error {
	if err == nil {
		return nil
	}
	return &Error{Step: step, Err: err}
}

// union returns the distinct values of the lists in order.
func union(lists ...[]string) []string {
	var out []string
	for _, l := range lists {
		for _, v := range l {
			if v != "" && !slices.Contains(out, v) {
				out = append(out, v)
			}
		}
	}
	return out
}

// withQuery adds q to the query of raw.
func withQuery(raw string, q url.Values) (string, error) {
	u, err := url.Parse(raw)
	if err != nil {
		return "", err
	}
	old := u.Query()
	for k, v := range q {
		old[k] = v
	}
	u.RawQuery = old.Encode()
	return u.String(), nil
}

func loginScopes(srv *Server, rec Record, l Login, more []string) []string {
	scopes := union(srv.Scopes, l.Scopes, more)
	if rec.Token != nil && len(more) > 0 {
		scopes = union(scopes, rec.Token.Scopes)
	}
	return scopes
}

func newAuthRequest(srv *Server, client *Registration, ret ReturnAddr, scopes []string) (state, verifier, authURL string, err error) {
	verifier, err = randomString(32)
	if err != nil {
		return "", "", "", err
	}
	state, err = randomString(32)
	if err != nil {
		return "", "", "", err
	}
	if ret.StatePrefix != "" {
		state = ret.StatePrefix + "." + state
	}
	q := url.Values{
		"response_type":         {"code"},
		"client_id":             {client.ID},
		"redirect_uri":          {ret.URL},
		"code_challenge":        {challengeS256(verifier)},
		"code_challenge_method": {"S256"},
		"state":                 {state},
		"resource":              {srv.Resource},
	}
	if len(scopes) > 0 {
		q.Set("scope", strings.Join(scopes, " "))
	}
	authURL, err = withQuery(srv.AuthURL, q)
	if err != nil {
		return "", "", "", err
	}
	return state, verifier, authURL, nil
}
