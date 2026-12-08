// Package sessionlog reads the shell calls of agent session logs (Claude
// Code, Codex) and of shell history files. It imports nothing from this
// module, so other commands and products can use it.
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
)

// Kind is the format of a log root.
type Kind string

// Root is one place to read: a folder of session logs, or a history file.
// Label is the name for a filter, for example claude, codex or shell, or a
// label that a product gives.
type Root struct {
	Label string `json:"label"`
	Kind  Kind   `json:"kind"`
	Path  string `json:"path"`
}

// Env holds the env vars that move the logs: CLAUDE_CONFIG_DIR, CODEX_HOME
// and HISTFILE. The caller reads them; this package reads no env var.
type Env struct {
	ClaudeConfigDir string
	CodexHome       string
	HistFile        string
}

// Call is one shell call of a session. Session is the Claude session id (a
// sub-agent has the id of its parent), the Codex session id, or the path of
// a history file. Origin is the program that started the session, empty for
// a history. Dir is the work folder, empty when the log has none. Time is
// zero when the log has no time.
type Call struct {
	Label   string
	Kind    Kind
	Session string
	Origin  string
	Dir     string
	Time    time.Time
	Script  Script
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

// logFormat is one log format: how to list its files and read one file.
type logFormat interface {
	files(root Root) ([]string, error)
	read(ctx context.Context, path string, fn func(Call)) (bad int, err error)
}

// fileResult is the outcome of one file.
type fileResult struct {
	root  Root
	path  string
	calls []Call
	bad   int
	err   error
}

const (
	KindClaude Kind = "claude"
	KindCodex  Kind = "codex"
	KindBash   Kind = "bash"
	KindZsh    Kind = "zsh"
	KindFish   Kind = "fish"
)

// The labels of DefaultRoots.
const (
	LabelClaude = "claude"
	LabelCodex  = "codex"
	LabelShell  = "shell"
)

// ErrNoRoots means that no root of a Read exists.
var ErrNoRoots = errors.New("no session logs found")

// DefaultRoots gives the Claude projects folder, the Codex sessions folder,
// and each shell history file that exists. A folder that does not exist
// stays in the list; Read skips it.
func DefaultRoots(home string, env Env) []Root {
	roots := []Root{
		{Label: LabelClaude, Kind: KindClaude, Path: filepath.Join(cmp.Or(env.ClaudeConfigDir, filepath.Join(home, ".claude")), "projects")},
		{Label: LabelCodex, Kind: KindCodex, Path: filepath.Join(cmp.Or(env.CodexHome, filepath.Join(home, ".codex")), "sessions")},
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

// Read lists the files of each root, skips a file whose mtime is before
// Since, reads the files in parallel, and calls fn on one goroutine for each
// call at or after Since. A call with no time always passes. A bad line or a
// file that does not read goes into Stats and does not stop the read.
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
				j.bad, j.err = r.format(j.root.Kind).read(ctx, j.path, func(c Call) { j.calls = append(j.calls, c) })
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

// jobs lists the files to read. A root that does not exist is skipped.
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
		paths, err := f.files(root)
		if err != nil {
			st.BadFiles = append(st.BadFiles, root.Path)
			r.log.Debug("list session logs", "path", root.Path, "err", err)
			continue
		}
		for _, p := range paths {
			fi, err := os.Stat(p)
			if err != nil {
				st.BadFiles = append(st.BadFiles, p)
				continue
			}
			// A history can have no time, so its mtime does not filter it.
			if _, history := f.(historyFile); !history && !r.since.IsZero() && fi.ModTime().Before(r.since) {
				continue
			}
			jobs = append(jobs, fileResult{root: root, path: p})
		}
	}
	if !found {
		return nil, ErrNoRoots
	}
	st.Files = len(jobs)
	return jobs, nil
}

// collect adds the result of one file to st and calls fn.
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
		return claudeLog{}
	case KindCodex:
		return codexLog{}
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
