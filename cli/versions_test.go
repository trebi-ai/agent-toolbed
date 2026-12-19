package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	toolbed "github.com/trebi-ai/agent-toolbed"
)

func TestPinDoctor(t *testing.T) {
	t.Parallel()
	m := newMachine(t)
	home := filepath.Join(m.root, "home")
	for p, text := range map[string]string{
		"toolbed.yaml": "version: 1\ntools:\n  jq:\n",
		"toolbed.lock": "version: 1\ntools:\n  jq:\n    version: 1.6.0\n    source: system\n    bins: [jq]\n    system: {brew: jq}\n",
	} {
		if err := os.MkdirAll(home, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(home, p), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	steps := []struct {
		args []string
		code int
		out  string
		err  string
	}{
		{[]string{"ls"}, 0, "TOOL  VERSION  INSTALLED BY  SOURCE  STATE  SKILLS  MCP  LOGIN  NOTE\n" +
			"jq    1.7.1    Homebrew      system  -      0       -    -      ! lock says 1.6.0\n\n1 tools · all on this machine\n" +
			"jq: run toolbed pin jq to follow this machine, or pin jq --keep\n", ""},
		{[]string{"doctor", "--dry-run"}, ExitError, "", ""},
		{[]string{"doctor"}, ExitError, "Managers      ✓ 1 found: brew\n" +
			"Links         ✗ jq: no link → toolbed doctor --fix\n" +
			"              ✗ toolbed: no link → toolbed doctor --fix\n" +
			"              ✓ 0 of 2 commands have a link or a stub\n" +
			"Versions      ✗ jq: 1.7.1 here, lock 1.6.0 → toolbed pin jq\n" +
			"Lock          ✓ 1 tools locked for " + string(toolbed.CurrentPlatform()) + "\n" +
			"Skills        ✓ 0 skills placed\n" +
			"Includes      ✓ none\n" +
			"Collisions    ✓ none\nState         ✓ no state folders declared\nLogins        ✓ no logins\nBinary        ✓ toolbed devel\n" +
			"Mcp           ✓ 0 servers in 0 harnesses\nInstructions  ✓ not managed\n\n" +
			"3 problems, 0 notes. Run: toolbed doctor --fix\n", ""},
		{[]string{"doctor", "--fix"}, ExitError, "  ✓ fixed jq: no link\n  ✓ fixed toolbed: no link\n", ""},
		{[]string{"pin", "jq", "--keep"}, ExitError, "", "jq cannot keep 1.6.0"},
		{[]string{"pin", "jq", "--dry-run"}, 0, "✓ lock: jq 1.6.0 → 1.7.1 (system)\n  other machines get 1.7.1 at their next sync\ndry run: nothing written\n", ""},
		{[]string{"pin", "jq"}, 0, "✓ lock: jq 1.6.0 → 1.7.1 (system)\n  other machines get 1.7.1 at their next sync\n", ""},
		{[]string{"pin", "jq"}, 0, "nothing to pin: jq is 1.7.1 here, and the lock accepts it (1.7.1)\n", ""},
		{[]string{"doctor", "--json"}, 0, "", ""},
	}
	for _, s := range steps {
		code, out, errOut := m.run(s.args...)
		if code != s.code || (s.out != "" && !strings.HasPrefix(out, s.out)) || !strings.Contains(errOut, s.err) {
			t.Fatalf("%v: code %d, stdout\n%s\nstderr %s\nwant code %d, stdout\n%s", s.args, code, out, errOut, s.code, s.out)
		}
	}
}
