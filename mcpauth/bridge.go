package mcpauth

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"strings"
	"sync"
)

// BridgeOptions configures a Bridge. LoginHint is the command shown when
// the server refuses the login.
type BridgeOptions struct {
	URL       string
	Headers   map[string]string
	Bearer    string
	LoginHint string
	Logger    *slog.Logger
}

// Bridge forwards JSON-RPC messages of one MCP session from stdin to a
// remote server and writes its answers to stdout.
type Bridge struct {
	t    *Transport
	o    BridgeOptions
	out  sync.Mutex
	sess string
}

// Bridge makes a bridge for one login key. An empty key sends a static
// bearer token or no auth.
func (c *Client) Bridge(key string, o BridgeOptions) *Bridge {
	if o.Logger == nil {
		o.Logger = slog.Default()
	}
	return &Bridge{
		t: c.Transport(key, TransportOptions{URL: o.URL, Headers: o.Headers, Bearer: o.Bearer}),
		o: o,
	}
}

type bridgeMessage struct {
	ID     json.RawMessage `json:"id,omitempty"`
	Method string          `json:"method,omitempty"`
}

// Serve reads one JSON-RPC message or batch on each line of in, posts each
// in its own goroutine, and writes each answer line to out. At EOF it
// sends DELETE with the session id.
func (b *Bridge) Serve(ctx context.Context, in io.Reader, out io.Writer) error {
	if b.o.Logger == nil {
		b.o.Logger = slog.Default()
	}
	sc := bufio.NewScanner(in)
	sc.Buffer(make([]byte, 0, 64*1024), MaxBody)
	streamCtx, cancelStream := context.WithCancel(ctx)
	var streamWG sync.WaitGroup
	var streamOnce sync.Once
	startStream := func() {
		streamOnce.Do(func() {
			streamWG.Add(1)
			go func() {
				defer streamWG.Done()
				b.events(streamCtx, out)
			}()
		})
	}
	var wg sync.WaitGroup
	var initDone chan struct{}
	var scanErr error
	for sc.Scan() {
		line := bytes.TrimSpace(sc.Bytes())
		if len(line) == 0 {
			continue
		}
		data := bytes.Clone(line)
		reqs, initialize := bridgeRequestInfo(data)
		ready := initDone
		var done chan struct{}
		if initialize {
			done = make(chan struct{})
			initDone = done
			ready = nil
		}
		wg.Add(1)
		go func(data []byte, reqs []bridgeMessage, initialize bool, ready <-chan struct{}, done chan struct{}) {
			defer wg.Done()
			if done != nil {
				defer close(done)
			}
			if ready != nil {
				select {
				case <-ready:
				case <-ctx.Done():
					return
				}
			}
			b.post(ctx, out, data, reqs, initialize, startStream)
		}(data, reqs, initialize, ready, done)
	}
	scanErr = sc.Err()
	b.finish(ctx, &wg, cancelStream, &streamWG)
	if scanErr != nil {
		return scanErr
	}
	return nil
}

func bridgeRequestInfo(data []byte) ([]bridgeMessage, bool) {
	initialize := false
	var reqs []bridgeMessage
	for _, m := range parseBridgeMessages(data) {
		if m.Method == "initialize" {
			initialize = true
		}
		if len(m.ID) > 0 && m.Method != "" {
			reqs = append(reqs, m)
		}
	}
	return reqs, initialize
}

func (b *Bridge) finish(ctx context.Context, wg *sync.WaitGroup, cancelStream context.CancelFunc, streamWG *sync.WaitGroup) {
	wg.Wait()
	if s := b.sessionID(); s != "" {
		hdr := http.Header{}
		hdr.Set("Mcp-Session-Id", s)
		resp, err := b.t.Do(ctx, http.MethodDelete, "", hdr, nil)
		if err != nil {
			b.o.Logger.Debug("mcp bridge: delete session", "err", err)
		} else {
			_ = resp.Body.Close() //nolint:errcheck // the answer has no content
		}
	}
	cancelStream()
	streamWG.Wait()
}

func parseBridgeMessages(data []byte) []bridgeMessage {
	if len(data) > 0 && data[0] == '[' {
		var msgs []bridgeMessage
		_ = json.Unmarshal(data, &msgs) // a bad line goes to the server as is
		return msgs
	}
	var m bridgeMessage
	if json.Unmarshal(data, &m) == nil {
		return []bridgeMessage{m}
	}
	return nil
}

func (b *Bridge) post(ctx context.Context, out io.Writer, data []byte, reqs []bridgeMessage, initialize bool, startStream func()) {
	hdr := http.Header{}
	hdr.Set("Content-Type", "application/json")
	hdr.Set("Accept", "application/json, text/event-stream")
	if s := b.sessionID(); s != "" {
		hdr.Set("Mcp-Session-Id", s)
	}
	resp, err := b.t.Do(ctx, http.MethodPost, "", hdr, data)
	if err != nil {
		b.postFailed(out, reqs, err)
		return
	}
	defer resp.Body.Close() //nolint:errcheck // a read body
	if v := resp.Header.Get("Mcp-Session-Id"); v != "" {
		b.setSessionID(v)
	}
	if initialize && resp.StatusCode/100 == 2 {
		startStream()
	}
	b.answerResponse(out, resp)
}

func (b *Bridge) postFailed(out io.Writer, reqs []bridgeMessage, err error) {
	var se *ScopeError
	if errors.Is(err, ErrLoginRequired) || errors.As(err, &se) {
		b.answerLogin(out, reqs)
		return
	}
	b.o.Logger.Warn("mcp bridge: post", "err", err)
	b.answerError(out, reqs, -32603, "the request failed")
}

func (b *Bridge) answerResponse(out io.Writer, resp *http.Response) {
	if resp.StatusCode == http.StatusAccepted {
		_, _ = io.Copy(io.Discard, resp.Body) //nolint:errcheck // no answer body
		return
	}
	mt, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	if mt == "text/event-stream" {
		rd := bufio.NewReader(resp.Body)
		for {
			ev, rerr := ReadEvent(rd)
			if ev.Data != "" {
				b.writeLine(out, ev.Data)
			}
			if rerr != nil {
				if !errors.Is(rerr, io.EOF) {
					b.o.Logger.Debug("mcp bridge: stream", "err", rerr)
				}
				return
			}
		}
	}
	body, rerr := io.ReadAll(io.LimitReader(resp.Body, MaxBody))
	if rerr != nil {
		b.o.Logger.Debug("mcp bridge: read answer", "err", rerr)
		return
	}
	if line := oneLine(body); line != "" {
		b.writeLine(out, line)
	}
}

func (b *Bridge) answerLogin(out io.Writer, reqs []bridgeMessage) {
	msg := fmt.Sprintf("%s needs a login: run %s", b.o.URL, b.o.LoginHint)
	for _, m := range reqs {
		b.answerError(out, []bridgeMessage{m}, -32002, msg)
	}
}

func (b *Bridge) answerError(out io.Writer, reqs []bridgeMessage, code int, msg string) {
	type rpcErr struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	}
	type answer struct {
		JSONRPC string          `json:"jsonrpc"`
		ID      json.RawMessage `json:"id"`
		Error   rpcErr          `json:"error"`
	}
	for _, m := range reqs {
		if len(m.ID) == 0 || m.Method == "" {
			continue
		}
		buf, err := json.Marshal(answer{JSONRPC: "2.0", ID: m.ID, Error: rpcErr{Code: code, Message: msg}})
		if err != nil {
			continue
		}
		b.writeLine(out, string(buf))
	}
}

func (b *Bridge) events(ctx context.Context, out io.Writer) {
	lastID := ""
	for attempt := 0; ; attempt++ {
		if ctx.Err() != nil {
			return
		}
		next, retry := b.eventsOnce(ctx, out, lastID)
		lastID = next
		if !retry || attempt > 0 || ctx.Err() != nil {
			return
		}
	}
}

func (b *Bridge) eventsOnce(ctx context.Context, out io.Writer, lastID string) (string, bool) {
	hdr := http.Header{}
	hdr.Set("Accept", "text/event-stream")
	if s := b.sessionID(); s != "" {
		hdr.Set("Mcp-Session-Id", s)
	}
	if lastID != "" {
		hdr.Set("Last-Event-Id", lastID)
	}
	resp, err := b.t.Do(ctx, http.MethodGet, "", hdr, nil)
	if err != nil {
		var se *ScopeError
		if errors.Is(err, ErrLoginRequired) || errors.As(err, &se) || ctx.Err() != nil {
			return lastID, false
		}
		b.o.Logger.Debug("mcp bridge: events", "err", err)
		return lastID, true
	}
	if resp.StatusCode == http.StatusMethodNotAllowed {
		_ = resp.Body.Close() //nolint:errcheck // no event stream
		return lastID, false
	}
	if resp.StatusCode/100 != 2 {
		_ = resp.Body.Close() //nolint:errcheck // no event stream
		return lastID, true
	}
	rd := bufio.NewReader(resp.Body)
	for {
		ev, rerr := ReadEvent(rd)
		if id := eventID(ev.Raw); id != "" {
			lastID = id
		}
		if ev.Data != "" {
			b.writeLine(out, ev.Data)
		}
		if rerr != nil {
			break
		}
	}
	_ = resp.Body.Close() //nolint:errcheck // stream ended
	return lastID, true
}

func eventID(raw []byte) string {
	id := ""
	for line := range strings.SplitSeq(string(raw), "\n") {
		trim := strings.TrimRight(line, "\r")
		if v, ok := strings.CutPrefix(trim, "id:"); ok {
			id = strings.TrimSpace(v)
		}
	}
	return id
}

func (b *Bridge) sessionID() string {
	b.out.Lock()
	defer b.out.Unlock()
	return b.sess
}

func (b *Bridge) setSessionID(s string) {
	b.out.Lock()
	defer b.out.Unlock()
	b.sess = s
}

func (b *Bridge) writeLine(out io.Writer, line string) {
	b.out.Lock()
	defer b.out.Unlock()
	if _, err := io.WriteString(out, line+"\n"); err != nil {
		b.o.Logger.Debug("mcp bridge: write", "err", err)
	}
}

func oneLine(b []byte) string {
	t := bytes.TrimSpace(b)
	if len(t) == 0 {
		return ""
	}
	if !bytes.ContainsAny(t, "\r\n") {
		return string(t)
	}
	var buf bytes.Buffer
	if json.Compact(&buf, t) == nil {
		return buf.String()
	}
	return strings.TrimSpace(strings.ReplaceAll(strings.ReplaceAll(string(t), "\r", ""), "\n", ""))
}
