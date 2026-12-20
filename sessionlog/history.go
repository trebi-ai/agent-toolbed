package sessionlog

import (
	"context"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/trebi-ai/agent-wire/shellcmd"
)

// historyFile reads a shell history file. A history has no work folder,
// and its calls have a time only when the shell wrote one.
type historyFile struct{ kind Kind }

var (
	bashTime = regexp.MustCompile(`^#([0-9]{9,})$`)
	zshTime  = regexp.MustCompile(`^: ([0-9]+):[0-9]+;(.*)$`)
	fishWhen = regexp.MustCompile(`^\s+when: ([0-9]+)$`)
)

func (h historyFile) units(root Root, _ time.Time) ([]unit, error) {
	return []unit{{path: root.Path}}, nil
}

// read gives one call per command. bash: a #<epoch> line sets the time of
// the next command. zsh: ": <epoch>:<n>;<cmd>" sets the time, and a line
// that ends in a backslash goes on. fish: "- cmd: <cmd>" and "when: <epoch>".
func (h historyFile) read(ctx context.Context, u unit, fn func(Call)) (int, error) {
	path := u.path
	var (
		pending *Call
		at      time.Time
		cont    bool
	)
	emit := func() {
		if pending != nil && strings.TrimSpace(string(pending.Script)) != "" {
			fn(*pending)
		}
		pending = nil
	}
	err := readLines(ctx, path, func(raw []byte) {
		line := string(raw)
		switch h.kind {
		case KindFish:
			if cmd, ok := strings.CutPrefix(line, "- cmd: "); ok {
				emit()
				pending = &Call{Session: path, Script: shellcmd.Script(unescapeFish(cmd))}
			} else if m := fishWhen.FindStringSubmatch(line); m != nil && pending != nil {
				pending.Time = epoch(m[1])
			}
		case KindZsh:
			if cont && pending != nil {
				pending.Script += shellcmd.Script("\n" + strings.TrimSuffix(line, `\`))
				cont = strings.HasSuffix(line, `\`)
				return
			}
			emit()
			c := Call{Session: path, Script: shellcmd.Script(line)}
			if m := zshTime.FindStringSubmatch(line); m != nil {
				c.Time, c.Script = epoch(m[1]), shellcmd.Script(m[2])
			}
			cont = strings.HasSuffix(string(c.Script), `\`)
			c.Script = shellcmd.Script(strings.TrimSuffix(string(c.Script), `\`))
			pending = &c
		default:
			if m := bashTime.FindStringSubmatch(line); m != nil {
				at = epoch(m[1])
				return
			}
			fn(Call{Session: path, Time: at, Script: shellcmd.Script(line)})
			at = time.Time{}
		}
	})
	emit()
	return 0, err
}

func epoch(s string) time.Time {
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil {
		return time.Time{}
	}
	return time.Unix(n, 0).UTC()
}

// unescapeFish undoes the escapes of a fish history entry.
func unescapeFish(s string) string {
	return strings.NewReplacer(`\\`, `\`, `\n`, "\n").Replace(s)
}
