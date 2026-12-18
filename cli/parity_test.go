package cli

import (
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/urfave/cli/v3"

	toolbed "github.com/trebi-ai/agent-toolbed"
	"github.com/trebi-ai/agent-toolbed/harness"
)

// commandMethods maps each leaf command that asks the library to one
// method of Bed, or of Hooks when the name starts with Hooks()..
var commandMethods = map[string]string{
	"add":          "Add",
	"remove":       "Remove",
	"ls":           "List",
	"which":        "Which",
	"lock":         "LockTools",
	"sync":         "Sync",
	"pin":          "Pin",
	"doctor":       "Doctor",
	"setup":        "Setup",
	"uninstall":    "Uninstall",
	"env":          "Env",
	"exec":         "ExecPlan",
	"hook add":     "Hooks().Add",
	"hook remove":  "Hooks().Remove",
	"hook status":  "Hooks().Status",
	"hook session": "Session",
	"state ls":     "StatePlan",
	"state pack":   "StatePack",
	"state unpack": "StateUnpack",
	"import":       "Import",
	"export":       "Export",
	"stub":         "RunStub",
	"hint":         "Hint",
	"mcp connect":  "MCPConnect",
	"mcp login":    "Logins().MCPLogin",
	"mcp logout":   "Logins().Logout",
	"mcp status":   "Logins().MCPStatus",
	"token":        "Logins().Token",
	"skills ls":    "SkillList",
	"which skill":  "WhichSkill",
	"diff":         "SkillDiff",
	"trust":        "TrustRepo",
	"add <set>":    "AddSet",
	"remove set:":  "RemoveSet",
}

func TestCommandParity(t *testing.T) {
	t.Parallel()
	root := Command(Options{})
	bedType := reflect.TypeOf(&toolbed.Bed{})
	hooksType := reflect.TypeOf(&harness.Hooks{})
	loginsType := reflect.TypeOf(&toolbed.Logins{})
	seen := map[string]bool{}
	var walk func(prefix string, cs []*cli.Command)
	walk = func(prefix string, cs []*cli.Command) {
		for _, c := range cs {
			path := strings.TrimSpace(prefix + " " + c.Name)
			if path == "which" {
				seen["which skill"] = true
			}
			if len(c.Commands) > 0 {
				walk(path, c.Commands)
			}
			if c.Action == nil || path == "version" || path == "skills" {
				continue
			}
			method, ok := commandMethods[path]
			if !ok {
				t.Errorf("%s has no entry in commandMethods", path)
				continue
			}
			seen[path] = true
			if rest, isHooks := strings.CutPrefix(method, "Hooks()."); isHooks {
				if _, ok := hooksType.MethodByName(rest); !ok {
					t.Errorf("%s: Hooks has no method %s", path, rest)
				}
				continue
			}
			if rest, isLogins := strings.CutPrefix(method, "Logins()."); isLogins {
				if _, ok := loginsType.MethodByName(rest); !ok {
					t.Errorf("%s: Logins has no method %s", path, rest)
				}
				continue
			}
			if _, ok := bedType.MethodByName(method); !ok {
				t.Errorf("%s: Bed has no method %s", path, method)
			}
		}
	}
	walk("", root.Commands)
	for path, method := range commandMethods {
		if seen[path] {
			continue
		}
		if path == "add <set>" || path == "remove set:" {
			if _, ok := bedType.MethodByName(method); !ok {
				t.Errorf("%s: Bed has no method %s", path, method)
			}
			continue
		}
		t.Errorf("commandMethods has %q, which is no command", path)
	}
}

func TestCLINoInternalImports(t *testing.T) {
	t.Parallel()
	des, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	for _, de := range des {
		name := de.Name()
		if de.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, filepath.Join(".", name), nil, parser.ImportsOnly)
		if err != nil {
			t.Fatal(err)
		}
		for _, imp := range f.Imports {
			if strings.Contains(imp.Path.Value, "/internal/") {
				t.Errorf("%s imports %s", name, imp.Path.Value)
			}
		}
	}
}
