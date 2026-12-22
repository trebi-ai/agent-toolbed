// Package fakebin isolates tests from the machine. Main gives each test
// binary a temporary HOME, a temporary home of the tool and an empty PATH.
// Dir makes fake manager programs, so a test never runs a real manager.
package fakebin

import (
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

// Dir is a folder of fake programs for one test.
type Dir struct {
	t   testing.TB
	dir string
}

// envDispatch names the one script that each fake program links to. Some
// systems check each new program file at its first run, which is slow, so
// the tests make one file and many links.
const envDispatch = "FAKEBIN_DISPATCH"

// dispatch runs the body file of the link name. It uses only shell
// builtins, because PATH holds only the fake programs.
const dispatch = `#!/bin/sh
FAKE_DIR=${0%/*}
. "$FAKE_DIR/.body/${0##*/}"
`

// Main runs the tests of a package with a temporary HOME,
// TOOLBED_HOME, an empty PATH and a proxy that refuses each request.
func Main(m *testing.M) {
	fail := func(err error) {
		fmt.Fprintln(os.Stderr, "fakebin:", err)
		os.Exit(2)
	}
	tmp, err := os.MkdirTemp("", "toolbed-test-")
	if err != nil {
		fail(err)
	}
	empty := filepath.Join(tmp, "empty-path")
	for _, d := range []string{filepath.Join(tmp, "home"), empty} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			fail(err)
		}
	}
	script := filepath.Join(tmp, "dispatch")
	if err := os.WriteFile(script, []byte(dispatch), 0o755); err != nil {
		fail(err)
	}
	for k, v := range map[string]string{
		"HOME": filepath.Join(tmp, "home"), "USERPROFILE": filepath.Join(tmp, "home"),
		"TOOLBED_HOME": filepath.Join(tmp, "home", ".toolbed"), "PATH": empty,
		envDispatch: script,
		// A request that a test forgets to fake fails at once. Go never
		// sends a loopback request to the proxy, so a test server works.
		"HTTPS_PROXY": "http://127.0.0.1:9", "HTTP_PROXY": "http://127.0.0.1:9",
	} {
		if err := os.Setenv(k, v); err != nil {
			fail(err)
		}
	}
	code := m.Run()
	_ = os.RemoveAll(tmp) // a temporary folder
	os.Exit(code)
}

// New makes an empty folder of fake programs. The programs are sh scripts,
// so the test skips on Windows.
func New(t testing.TB) *Dir {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the fake programs are sh scripts")
	}
	if os.Getenv(envDispatch) == "" {
		t.Fatal("fakebin: call fakebin.Main in TestMain")
	}
	d := &Dir{t: t, dir: t.TempDir()}
	if err := os.MkdirAll(filepath.Join(d.dir, ".body"), 0o700); err != nil {
		t.Fatal(err)
	}
	return d
}

// Path is the folder. Put it on the PATH of the code under test.
func (d *Dir) Path() string { return d.dir }

// Program makes a program with an sh body. The body can use $FAKE_DIR, the
// folder of the fake programs, and the files that File writes there. Use
// only shell builtins and absolute paths, such as /bin/cat.
func (d *Dir) Program(name, body string) {
	d.t.Helper()
	if err := os.WriteFile(filepath.Join(d.dir, ".body", name), []byte(body+"\n"), 0o600); err != nil {
		d.t.Fatal(err)
	}
	link := filepath.Join(d.dir, name)
	if _, err := os.Lstat(link); err == nil {
		return
	}
	if err := os.Symlink(os.Getenv(envDispatch), link); err != nil {
		d.t.Fatal(err)
	}
}

// File writes a file of output for a program, under .out/<name>. A body
// prints it with: /bin/cat "$FAKE_DIR/.out/<name>".
func (d *Dir) File(name, text string) {
	d.t.Helper()
	p := filepath.Join(d.dir, ".out", name)
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		d.t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(strings.TrimPrefix(text, "\n")), 0o600); err != nil {
		d.t.Fatal(err)
	}
}

// SkillCLI makes a fake program with the skill standard. "skills --setup
// <dir>" writes <dir>/<skill>/SKILL.md for each skill. "skills --json"
// prints an index. Each other call exits 2. The texts are in
// .out/skills/<name>/.
func (d *Dir) SkillCLI(name string, skills map[string]string) {
	d.t.Helper()
	names := slices.Sorted(maps.Keys(skills))
	var b strings.Builder
	b.WriteString("case \"$1 $2\" in\n")
	index, _ := json.Marshal(map[string][]string{"skills": names}) // never fails for strings
	b.WriteString("\"skills --json\") echo '" + string(index) + "';;\n")
	b.WriteString("\"skills --setup\")\ndir=\"$3\"\n")
	for _, n := range names {
		d.File(filepath.Join("skills", name, n), skills[n])
		b.WriteString("/bin/mkdir -p \"$dir/" + n + "\"\n")
		b.WriteString("/bin/cat \"$FAKE_DIR/.out/skills/" + name + "/" + n + "\" >\"$dir/" + n + "/SKILL.md\"\n")
	}
	b.WriteString(";;\n*) exit 2;;\nesac")
	d.Program(name, b.String())
}

// Mise makes a fake mise in this folder and gives its path. Put the folder
// on no PATH, so no test finds it as a manager of the user. lock is the
// mise.lock that "mise lock" writes. "mise install" makes
// $HOME/.local/share/mise/installs/<backend>/<version>/bin/<cmd>, where cmd
// is the last part of the backend name, or the text of the file
// cmd.<backend> (the backend with - for : and /). "mise where" gives that
// folder, and "mise registry <name>" prints the file registry.<name>. Each
// call goes to .out/mise.argv, and each install to .out/installs. When the
// file sha256 is there, "mise install --locked" fails if mise.lock does not
// hold that sum.
func (d *Dir) Mise(lock string) string {
	d.t.Helper()
	d.File("mise.lock", lock)
	d.Program("mise", fakeMise)
	return filepath.Join(d.dir, "mise")
}

const fakeMise = `echo "$*" >>"$FAKE_DIR/.out/mise.argv"
DATA="$HOME/.local/share/mise/installs"
dir() { b=${1%@*}; v=${1##*@}; echo "$DATA/$(echo "$b" | /usr/bin/tr ':/' '--')/$v"; }
cmd() { b=$(echo "${1%@*}" | /usr/bin/tr ':/' '--'); if [ -f "$FAKE_DIR/.out/cmd.$b" ]; then /bin/cat "$FAKE_DIR/.out/cmd.$b"; else n=${1%@*}; echo "${n##*[:/]}"; fi; }
case "$1" in
lock) /bin/cat "$FAKE_DIR/.out/mise.lock" >mise.lock;;
install) shift; [ "$1" = --locked ] && { shift; if [ -f "$FAKE_DIR/.out/sha256" ] && ! /usr/bin/grep -q "$(/bin/cat "$FAKE_DIR/.out/sha256")" mise.lock; then echo "mise ERROR Checksum mismatch" >&2; exit 1; fi; }
  for a in "$@"; do echo "$a" >>"$FAKE_DIR/.out/installs"; d=$(dir "$a"); c=$(cmd "$a"); /bin/mkdir -p "$d/bin"; printf '#!/bin/sh\n' >"$d/bin/$c"; /bin/chmod 755 "$d/bin/$c"; done;;
where) d=$(dir "$2"); [ -d "$d" ] || { echo "mise ERROR $2 is not installed" >&2; exit 1; }; echo "$d";;
registry) [ -f "$FAKE_DIR/.out/registry.$2" ] && /bin/cat "$FAKE_DIR/.out/registry.$2"; exit 0;;
esac`
