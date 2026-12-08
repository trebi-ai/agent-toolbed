// Package shell writes the text that a shell runs at start: the PATH line,
// the not-found handler and the notices. It also edits the marked block in a
// shell file.
package shell

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"
)

// Shell is a shell that has a start file.
type Shell string

// EnvOptions configures Env. Bin is the folder that goes last on PATH, or
// the only toolbed folder with Strict. Self is the argv of the CLI for the
// not-found handler. System is the system folders of a strict PATH; empty
// is SystemPath.
type EnvOptions struct {
	Bin     string
	Self    []string
	Hint    bool
	Notices []string
	Strict  bool
	System  []string
}

const (
	Bash Shell = "bash"
	Zsh  Shell = "zsh"
	Fish Shell = "fish"
)

// prevHandler is the new name of a not-found handler that existed before.
const prevHandler = "__agent_toolbed_prev_cnf"

// hintGuard is set when the handler is defined, so a second eval in the
// same shell keeps the old handler.
const hintGuard = "__agent_toolbed_hint"

var ErrUnknown = errors.New("shell: unknown shell; want bash, zsh or fish")

// All gives each shell, in a fixed order.
func All() []Shell { return []Shell{Bash, Zsh, Fish} }

// SystemPath gives the system folders of a strict PATH.
func SystemPath() []string { return []string{"/usr/bin", "/bin", "/usr/sbin", "/sbin"} }

// Parse reads a shell name.
func Parse(s string) (Shell, error) {
	for _, sh := range All() {
		if string(sh) == s {
			return sh, nil
		}
	}
	return "", fmt.Errorf("%w: %q", ErrUnknown, s)
}

// FromEnv gives the shell of a $SHELL value, for example /bin/zsh. A login
// shell name such as -zsh also works.
func FromEnv(shellVar string) (Shell, bool) {
	if shellVar == "" {
		return "", false
	}
	s, err := Parse(strings.TrimPrefix(filepath.Base(shellVar), "-"))
	return s, err == nil
}

// RCFile gives the start file of the shell in the user home: ~/.bashrc,
// $ZDOTDIR/.zshrc (else ~/.zshrc), or the fish config.
func (s Shell) RCFile(home string, getenv func(string) string) string {
	if getenv == nil {
		getenv = func(string) string { return "" }
	}
	switch s {
	case Zsh:
		if d := getenv("ZDOTDIR"); d != "" {
			return filepath.Join(d, ".zshrc")
		}
		return filepath.Join(home, ".zshrc")
	case Fish:
		if d := getenv("XDG_CONFIG_HOME"); d != "" {
			return filepath.Join(d, "fish", "config.fish")
		}
		return filepath.Join(home, ".config", "fish", "config.fish")
	}
	return filepath.Join(home, ".bashrc")
}

// Env gives the text that the shell runs: the PATH line, the not-found
// handler with Hint, and one stderr line for each notice. The bin folder
// goes at the end of PATH, once, so the copies of the user stay first. With
// Strict, PATH is only the bin folder and the system folders.
func (s Shell) Env(o EnvOptions) string {
	var b strings.Builder
	system := o.System
	if len(system) == 0 {
		system = SystemPath()
	}
	switch {
	case o.Strict && s == Fish:
		fmt.Fprintf(&b, "set -gx PATH %s\n", s.words(append([]string{o.Bin}, system...)))
	case o.Strict:
		fmt.Fprintf(&b, "export PATH=%s\n", s.quote(strings.Join(append([]string{o.Bin}, system...), ":")))
	case s == Fish:
		bin := s.quote(o.Bin)
		fmt.Fprintf(&b, "contains -- %s $PATH; or set -gx PATH $PATH %s\n", bin, bin)
	default:
		bin := s.quote(o.Bin)
		fmt.Fprintf(&b, "case \":$PATH:\" in *:%s:*) ;; *) export PATH=\"${PATH:+$PATH:}\"%s ;; esac\n", bin, bin)
	}
	if o.Hint {
		b.WriteString(s.handler(o.Self))
	}
	for _, n := range o.Notices {
		fmt.Fprintf(&b, "printf '%%s\\n' %s >&2\n", s.quote(n))
	}
	return b.String()
}

// Line is the one line in the marked block. It does nothing when the
// program is gone.
func (s Shell) Line(self []string) string {
	call := s.call(self) + " env --shell " + string(s)
	if s == Fish {
		return fmt.Sprintf("if %s; %s | source; end", s.present(self), call)
	}
	return fmt.Sprintf("if %s; then eval \"$(%s)\"; fi", s.present(self), call)
}

// handler defines the not-found handler. It prints the hint of the CLI,
// then calls the handler that existed before, for example the apt hint of
// a distribution.
func (s Shell) handler(self []string) string {
	hint := fmt.Sprintf("  if %s; then %s hint \"$1\"; fi\n", s.present(self), s.call(self))
	if s == Fish {
		return "if not set -q " + hintGuard + "\n  set -g " + hintGuard + " 1\n" +
			"  if functions -q fish_command_not_found; and not functions -q " + prevHandler + "\n" +
			"    functions --copy fish_command_not_found " + prevHandler + "\n  end\n" +
			"  function fish_command_not_found\n" +
			"    if " + s.present(self) + "; " + s.call(self) + " hint $argv[1]; end\n" +
			"    if functions -q " + prevHandler + "; " + prevHandler + " $argv; end\n" +
			"  end\nend\n"
	}
	name, has, rename, msg := "command_not_found_handle", "declare -F %s >/dev/null",
		"  __agent_toolbed_f=$(declare -f command_not_found_handle)\n"+
			"  eval \""+prevHandler+"${__agent_toolbed_f#command_not_found_handle}\"\n  unset __agent_toolbed_f\n",
		"bash: %s: command not found"
	if s == Zsh {
		name, has, rename, msg = "command_not_found_handler", "(( ${+functions[%s]} ))",
			"  functions["+prevHandler+"]=$functions[command_not_found_handler]\n", "zsh: command not found: %s"
	}
	return "if [ -z \"${" + hintGuard + "-}\" ]; then\n" + hintGuard + "=1\n" +
		"if " + fmt.Sprintf(has, name) + "; then\n" + rename + "fi\n" +
		name + "() {\n" +
		"  if " + fmt.Sprintf(has, prevHandler) + "; then\n" +
		"  " + hint + "    " + prevHandler + " \"$@\"; return $?\n  fi\n" +
		"  printf '" + msg + "\\n' \"$1\" >&2\n" + hint +
		"  return 127\n}\nfi\n"
}

// present is the test that the program of self exists.
func (s Shell) present(self []string) string {
	if len(self) > 0 && filepath.IsAbs(self[0]) {
		if s == Fish {
			return "test -x " + s.quote(self[0])
		}
		return "[ -x " + s.quote(self[0]) + " ]"
	}
	if s == Fish {
		return "command -q agent-toolbed"
	}
	return "command -v agent-toolbed >/dev/null 2>&1"
}

// call is self as quoted words, else agent-toolbed from PATH.
func (s Shell) call(self []string) string {
	if len(self) == 0 {
		return "agent-toolbed"
	}
	return s.words(self)
}

func (s Shell) words(ws []string) string {
	q := make([]string, len(ws))
	for i, w := range ws {
		q[i] = s.quote(w)
	}
	return strings.Join(q, " ")
}

// quote quotes a word in single quotes. fish reads \' and \\ in single
// quotes; sh reads no escape there.
func (s Shell) quote(w string) string {
	if s == Fish {
		return "'" + strings.NewReplacer(`\`, `\\`, `'`, `\'`).Replace(w) + "'"
	}
	return "'" + strings.ReplaceAll(w, "'", `'\''`) + "'"
}
