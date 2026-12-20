// Package sessionlog reads the shell calls of agent sessions (through
// agent-wire) and of shell history files. It imports nothing from this
// module, so other commands and products can use it. A Call carries the
// shell text as a shellcmd.Script of agent-wire, and the command parser
// lives there.
package sessionlog

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	agentwire "github.com/trebi-ai/agent-wire"
	"github.com/trebi-ai/agent-wire/shellcmd"
)

// Kind is the format of a log root.
type Kind string

// Root is one place to read: the harness home of a session kind, or a
// history file. Label is the name for a filter, for example claude, codex,
// omp, opencode or shell, or a label that a product gives.
type Root struct {
	Label string `json:"label"`
	Kind  Kind   `json:"kind"`
	Path  string `json:"path"`
}

// Env holds the env vars that move the logs: CLAUDE_CONFIG_DIR, CODEX_HOME,
// XDG_DATA_HOME and HISTFILE. The caller reads them; this package reads no
// env var.
type Env struct {
	ClaudeConfigDir string
	CodexHome       string
	HistFile        string
	XDGDataHome     string
}

// Call is one shell call of a session. Session is the session id of the
// agent (a sub-agent has the id of its parent), or the path of a history
// file. Origin is the program that started the session, empty for a history.
// Dir is the work folder, empty when the log has none. Time is zero when the
// log has no time. Script is the shell text; Script.Uses gives its commands.
type Call struct {
	Label   string
	Kind    Kind
	Session string
	Origin  string
	Dir     string
	Time    time.Time
	Script  shellcmd.Script
}

// ReaderOptions configures a Reader. Workers 0 is runtime.GOMAXPROCS(0).
type ReaderOptions struct {
	Since   time.Time
	Workers int
	Logger  *slog.Logger
}

// Stats counts what a Read found. Sessions counts the sessions with at
// least one call. NoTime lists the files whose calls have no time, so Since
// did not apply to them.
type Stats struct {
	Files    int      `json:"files"`
	Sessions int      `json:"sessions"`
	Calls    int      `json:"calls"`
	BadLines int      `json:"bad_lines"`
	BadFiles []string `json:"bad_files,omitempty"`
	NoTime   []string `json:"no_time"`
}

// Reader reads the calls of its roots.
type Reader struct {
	roots   []Root
	since   time.Time
	workers int
	log     *slog.Logger
}

// logFormat is one log format: how to list its units and read one unit.
type logFormat interface {
	units(root Root, since time.Time) ([]unit, error)
	read(ctx context.Context, u unit, fn func(Call)) (bad int, err error)
}

// fileResult is the outcome of one unit.
type fileResult struct {
	root  Root
	unit  unit
	path  string
	calls []Call
	bad   int
	err   error
}

const (
	KindClaude   Kind = "claude"
	KindCodex    Kind = "codex"
	KindOMP      Kind = "omp"
	KindOpenCode Kind = "opencode"
	KindBash     Kind = "bash"
	KindZsh      Kind = "zsh"
	KindFish     Kind = "fish"
)

// The labels of DefaultRoots.
const (
	LabelClaude   = "claude"
	LabelCodex    = "codex"
	LabelOMP      = "omp"
	LabelOpenCode = "opencode"
	LabelShell    = "shell"
)

// ErrNoRoots means that no root of a Read exists.
var ErrNoRoots = errors.New("no session logs found")

// DefaultRoots gives the harness homes of Claude Code, Codex, OMP, and
// OpenCode, and each shell history file that exists. A root that does not
// exist stays out of the list; Read skips a root that disappears.
func DefaultRoots(home string, env Env) []Root {
	all := []Root{
		{Label: LabelClaude, Kind: KindClaude, Path: cmp.Or(env.ClaudeConfigDir, filepath.Join(home, ".claude"))},
		{Label: LabelCodex, Kind: KindCodex, Path: cmp.Or(env.CodexHome, filepath.Join(home, ".codex"))},
		{Label: LabelOMP, Kind: KindOMP, Path: filepath.Join(home, ".omp", "agent")},
		{Label: LabelOpenCode, Kind: KindOpenCode, Path: cmp.Or(env.XDGDataHome, filepath.Join(home, ".local", "share"))},
	}
	var roots []Root
	for _, r := range all {
		if _, err := os.Stat(r.Path); err == nil {
			roots = append(roots, r)
		}
	}
	var seen []string
	for _, p := range []string{env.HistFile, filepath.Join(home, ".bash_history"), filepath.Join(home, ".zsh_history"),
		filepath.Join(home, ".local", "share", "fish", "fish_history")} {
		if p == "" || slices.Contains(seen, filepath.Clean(p)) {
			continue
		}
		if fi, err := os.Stat(p); err != nil || !fi.Mode().IsRegular() {
			continue
		}
		seen = append(seen, filepath.Clean(p))
		roots = append(roots, Root{Label: LabelShell, Kind: HistoryKind(p), Path: p})
	}
	return roots
}

// HistoryKind gives the kind of a history file from its name: zsh, fish,
// else bash.
func HistoryKind(path string) Kind {
	base := strings.ToLower(filepath.Base(path))
	switch {
	case strings.Contains(base, "zsh"):
		return KindZsh
	case strings.Contains(base, "fish"):
		return KindFish
	}
	return KindBash
}

func NewReader(roots []Root, opts ReaderOptions) *Reader {
	w := opts.Workers
	if w <= 0 {
		w = runtime.GOMAXPROCS(0)
	}
	return &Reader{roots: slices.Clone(roots), since: opts.Since, workers: w, log: cmp.Or(opts.Logger, slog.Default())}
}

// Read lists the units of each root, skips a unit before Since, reads the
// units in parallel, and calls fn on one goroutine for each call at or after
// Since. A call with no time always passes. A bad line or a unit that does
// not read goes into Stats and does not stop the read.
func (r *Reader) Read(ctx context.Context, fn func(Call)) (Stats, error) {
	st := Stats{NoTime: []string{}}
	jobs, err := r.jobs(&st)
	if err != nil {
		return st, err
	}
	results := make(chan fileResult)
	next := make(chan fileResult)
	var wg sync.WaitGroup
	for range min(r.workers, max(len(jobs), 1)) {
		wg.Go(func() {
			for j := range next {
				j.bad, j.err = r.format(j.root.Kind).read(ctx, j.unit, func(c Call) { j.calls = append(j.calls, c) })
				results <- j
			}
		})
	}
	go func() {
		defer close(next)
		for _, j := range jobs {
			select {
			case next <- j:
			case <-ctx.Done():
				return
			}
		}
	}()
	go func() { wg.Wait(); close(results) }()
	sessions := map[string]bool{}
	for res := range results {
		r.collect(res, &st, sessions, fn)
	}
	st.Sessions = len(sessions)
	slices.Sort(st.NoTime)
	slices.Sort(st.BadFiles)
	if err := ctx.Err(); err != nil {
		return st, fmt.Errorf("read session logs: %w", err)
	}
	return st, nil
}

// jobs lists the units to read. A root that does not exist is skipped.
func (r *Reader) jobs(st *Stats) ([]fileResult, error) {
	var jobs []fileResult
	found := false
	for _, root := range r.roots {
		if _, err := os.Stat(root.Path); err != nil {
			continue
		}
		found = true
		f := r.format(root.Kind)
		if f == nil {
			r.log.Warn("unknown log kind", "kind", root.Kind, "path", root.Path)
			continue
		}
		units, err := f.units(root, r.since)
		if err != nil {
			st.BadFiles = append(st.BadFiles, root.Path)
			r.log.Debug("list session logs", "path", root.Path, "err", err)
			continue
		}
		for _, u := range units {
			jobs = append(jobs, fileResult{root: root, unit: u, path: u.path})
		}
	}
	if !found {
		return nil, ErrNoRoots
	}
	st.Files = len(jobs)
	return jobs, nil
}

// collect adds the result of one unit to st and calls fn.
func (r *Reader) collect(res fileResult, st *Stats, sessions map[string]bool, fn func(Call)) {
	st.BadLines += res.bad
	if res.err != nil {
		st.BadFiles = append(st.BadFiles, res.path)
		r.log.Debug("read session log", "path", res.path, "err", res.err)
	}
	noTime := false
	for _, c := range res.calls {
		if c.Time.IsZero() {
			noTime = true
		} else if !r.since.IsZero() && c.Time.Before(r.since) {
			continue
		}
		c.Label, c.Kind = res.root.Label, res.root.Kind
		sessions[c.Label+"\x00"+c.Session] = true
		st.Calls++
		fn(c)
	}
	if noTime {
		st.NoTime = append(st.NoTime, res.path)
	}
}

// format gives the format of a kind, or nil.
func (r *Reader) format(k Kind) logFormat {
	switch k {
	case KindClaude:
		return wireLog{h: agentwire.Claude}
	case KindCodex:
		return wireLog{h: agentwire.Codex}
	case KindOMP:
		return wireLog{h: agentwire.OMP}
	case KindOpenCode:
		return wireLog{h: agentwire.OpenCode}
	case KindBash, KindZsh, KindFish:
		return historyFile{kind: k}
	}
	return nil
}

// readLines calls fn for each line of a file, with no newline. A line can
// have any length. The slice is valid only during the call.
func readLines(ctx context.Context, path string, fn func(line []byte)) error {
	f, err := os.Open(path)
	if err != nil {
		return fmt.Errorf("open %s: %w", path, err)
	}
	defer f.Close() //nolint:errcheck // read only
	br := bufio.NewReaderSize(f, 1<<16)
	var long []byte
	for n := 0; ; n++ {
		if n%1024 == 0 && ctx.Err() != nil {
			return ctx.Err()
		}
		chunk, err := br.ReadSlice('\n')
		if errors.Is(err, bufio.ErrBufferFull) {
			long = append(long, chunk...)
			continue
		}
		line := chunk
		if long != nil {
			long = append(long, chunk...)
			line = long
		}
		if len(line) > 0 {
			fn(trimNewline(line))
		}
		long = long[:0:0]
		switch {
		case errors.Is(err, io.EOF):
			return nil
		case err != nil:
			return fmt.Errorf("read %s: %w", path, err)
		}
	}
}

func trimNewline(b []byte) []byte {
	return bytes.TrimSuffix(bytes.TrimSuffix(b, []byte("\n")), []byte("\r"))
}
