package toolbed

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPinFollow(t *testing.T) {
	t.Parallel()
	m := newVersionMachine(t, map[string]string{"himalaya": "3.0.0"})
	m.write(filepath.Join(m.home, "cache", "machine.json"), `{"version": 1, "kept": {"himalaya": "1.2.0"}}`)
	res, err := m.open(Options{}).Pin(t.Context(), "himalaya", PinOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if res.From != "1.2.0" || res.To != "3.0.0" || res.Platforms != 4 || res.Source != "github:pimalaya/himalaya" || len(res.Warnings) != 0 {
		t.Fatalf("result = %+v", res)
	}
	lock, err := LoadLock(filepath.Join(m.home, "toolbed.lock"))
	if err != nil {
		t.Fatal(err)
	}
	e, _ := lock.Entry("himalaya")
	if e.Version != "3.0.0" || len(e.Assets) != 4 || !strings.Contains(e.Assets[DarwinARM64].URL, "3.0.0") {
		t.Fatalf("lock entry = %+v", e)
	}
	if !strings.Contains(m.out("mise.argv"), "lock --platform") || m.out("installs") != "" {
		t.Fatalf("mise calls = %q, installs %q", m.out("mise.argv"), m.out("installs"))
	}
	st, err := loadMachine(filepath.Join(m.home, "cache", "machine.json"))
	if err != nil || len(st.Kept) != 0 {
		t.Fatalf("kept = %+v, %v", st.Kept, err)
	}
	if target, _ := os.Readlink(filepath.Join(m.home, "bin", "himalaya")); target != filepath.Join(m.prefix, "bin", "himalaya") {
		t.Fatalf("link = %q", target)
	}
}

func TestPinKeep(t *testing.T) {
	t.Parallel()
	m := newVersionMachine(t, map[string]string{"himalaya": "3.0.0"})
	res, err := m.open(Options{}).Pin(t.Context(), "himalaya", PinOptions{Keep: true})
	if err != nil {
		t.Fatal(err)
	}
	lock := readFile(t, filepath.Join(m.home, "toolbed.lock"))
	if lock != himalayaLock {
		t.Fatalf("the lock changed:\n%s", lock)
	}
	if got := m.out("installs"); got != "github:pimalaya/himalaya@1.2.0\n" {
		t.Fatalf("installs = %q", got)
	}
	link := filepath.Join(m.home, "bin", "himalaya")
	target, _ := os.Readlink(link)
	if !strings.HasSuffix(target, filepath.Join("github-pimalaya-himalaya", "1.2.0", "bin", "himalaya")) || res.SecondCopy != target {
		t.Fatalf("link = %q, result %+v", target, res)
	}
	rows, err := m.open(Options{}).List(t.Context(), ListOptions{Tools: []string{"himalaya"}})
	if err != nil || len(rows) != 1 || rows[0].Status != StatusTwoCopies || rows[0].Version != "3.0.0" {
		t.Fatalf("rows = %+v, %v", rows, err)
	}
	if ns, err := m.open(Options{}).Notices(t.Context(), NoticeOptions{}); err != nil || len(ns) != 0 {
		t.Fatalf("a kept tool gives notices %+v, %v", ns, err)
	}
	if _, err := m.open(Options{}).Pin(t.Context(), "himalaya", PinOptions{}); err != nil {
		t.Fatal(err)
	}
	if target, _ := os.Readlink(link); target != filepath.Join(m.prefix, "bin", "himalaya") {
		t.Fatalf("link after pin = %q", target)
	}
	rows, err = m.open(Options{}).List(t.Context(), ListOptions{Tools: []string{"himalaya"}})
	if err != nil || rows[0].Status != StatusPresent {
		t.Fatalf("rows = %+v, %v", rows, err)
	}
}

func TestPinKeepSystem(t *testing.T) {
	t.Parallel()
	m := newVersionMachine(t, nil)
	m.write(filepath.Join(m.home, "toolbed.lock"), strings.Replace(himalayaLock, "version: 1.7.1", "version: 1.6.0", 1))
	_, err := m.open(Options{}).Pin(t.Context(), "jq", PinOptions{Keep: true})
	if !errors.Is(err, ErrSystemOnly) {
		t.Fatalf("err = %v, want ErrSystemOnly", err)
	}
	if m.out("installs") != "" {
		t.Fatal("pin --keep installed a tool")
	}
}

func TestPinNoMismatch(t *testing.T) {
	t.Parallel()
	m := newVersionMachine(t, map[string]string{"himalaya": "1.2.5"})
	for _, tool := range []string{"jq", "himalaya"} {
		if _, err := m.open(Options{}).Pin(t.Context(), tool, PinOptions{}); !errors.Is(err, ErrNoMismatch) {
			t.Fatalf("%s: err = %v, want ErrNoMismatch", tool, err)
		}
	}
	if _, err := m.open(Options{}).Pin(t.Context(), "rg", PinOptions{}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("rg: err = %v, want ErrNotFound", err)
	}
}

func TestPinDryRun(t *testing.T) {
	t.Parallel()
	m := newVersionMachine(t, map[string]string{"himalaya": "3.0.0"})
	res, err := m.open(Options{}).Pin(t.Context(), "himalaya", PinOptions{DryRun: true})
	if err != nil || res.To != "3.0.0" {
		t.Fatalf("result = %+v, %v", res, err)
	}
	if readFile(t, filepath.Join(m.home, "toolbed.lock")) != himalayaLock {
		t.Fatal("a dry run changed the lock")
	}
}
