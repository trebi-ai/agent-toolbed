package toolbed

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/trebi-ai/agent-toolbed/harness"
)

// Hooks gives the hooks of this machine: the marked block in shell files,
// the entry in each harness config, and the user PATH of Windows.
func (b *Bed) Hooks() *harness.Hooks {
	if b.hookOpts != nil {
		return harness.NewHooks(*b.hookOpts)
	}
	return harness.NewHooks(b.derivedHookOptions())
}

// derivedHookOptions builds the hook options from the bed.
func (b *Bed) derivedHookOptions() harness.HookOptions {
	return harness.HookOptions{
		UserHome: b.env.Home,
		Getenv:   b.env.Getenv,
		GOOS:     b.platform.OS(),
		Self:     b.self,
		Bin:      b.home.Bin(),
		Backups:  b.home.Backups(),
		DryRun:   b.dryRun,
	}
}

// hooksWithDry gives the hooks with DryRun set for a one-off dry run.
func (b *Bed) hooksWithDry(dry bool) *harness.Hooks {
	if b.hookOpts != nil {
		o := *b.hookOpts
		if dry {
			o.DryRun = true
		}
		return harness.NewHooks(o)
	}
	o := b.derivedHookOptions()
	o.DryRun = o.DryRun || dry
	return harness.NewHooks(o)
}

// SessionOptions configures Session. EnvFile is the value of the env file
// of the harness (the CLI reads CLAUDE_ENV_FILE). Timeout zero is 3 s.
type SessionOptions struct {
	EnvFile string
	Name    string
	Timeout time.Duration
}

// SessionReport is the lines of a session hook.
type SessionReport struct {
	Lines []string `json:"lines"`
}

// sessionTimeout is the default limit of the notice check in a session.
const sessionTimeout = 3 * time.Second

// Session runs the session hook: it appends the PATH line to EnvFile once,
// gives one line for each notice, then the skills line. Errors are joined;
// the caller prints them and exits 0.
func (b *Bed) Session(ctx context.Context, o SessionOptions) (SessionReport, error) {
	var errs []error
	if o.EnvFile != "" {
		errs = append(errs, harness.AppendEnvLine(o.EnvFile, harness.EnvLine(b.home.Bin())))
	}
	nctx, cancel := context.WithTimeout(ctx, cmpTimeout(o.Timeout))
	defer cancel()
	ns, err := b.Notices(nctx, NoticeOptions{})
	errs = append(errs, err)
	lines := make([]string, 0, len(ns)+1)
	for _, n := range ns {
		lines = append(lines, n.Text)
	}
	lines = append(lines, skillsLine(cmpName(o.Name, b.name)))
	return SessionReport{Lines: lines}, errors.Join(errs...)
}

// SessionFallback runs the session hook with no bed (a config that does
// not parse): the PATH line and the skills line only.
func (h Home) SessionFallback(o SessionOptions) (SessionReport, error) {
	var errs []error
	if o.EnvFile != "" {
		errs = append(errs, harness.AppendEnvLine(o.EnvFile, harness.EnvLine(h.Bin())))
	}
	return SessionReport{Lines: []string{skillsLine(cmpName(o.Name, "toolbed"))}}, errors.Join(errs...)
}

func skillsLine(name string) string {
	return fmt.Sprintf("For a missing or changed tool, run `%s skills`.", name)
}

func cmpTimeout(d time.Duration) time.Duration {
	if d <= 0 {
		return sessionTimeout
	}
	return d
}

func cmpName(a, b string) string {
	if a == "" {
		return b
	}
	return a
}
