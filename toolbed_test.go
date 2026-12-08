package toolbed

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/trebi-ai/agent-toolbed/internal/fakebin"
)

func TestMain(m *testing.M) { fakebin.Main(m) }

// TestNoProductWords keeps this public library free of product names and
// ticket keys. The organization path is allowed.
func TestNoProductWords(t *testing.T) {
	t.Parallel()
	words := []string{"tre" + "bi", "over" + "sire"}
	exts := map[string]bool{".go": true, ".yaml": true, ".yml": true, ".md": true, ".sh": true, ".toml": true}
	err := filepath.WalkDir(".", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() && p != "." && strings.HasPrefix(d.Name(), ".") && d.Name() != ".github" {
			return filepath.SkipDir
		}
		if d.IsDir() || (!exts[filepath.Ext(p)] && filepath.Base(p) != "install.sh") {
			return nil
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		text := strings.ReplaceAll(strings.ToLower(string(data)), words[0]+"-ai", "")
		for _, w := range words {
			if i := strings.Index(text, w); i >= 0 {
				line := strings.Count(text[:i], "\n") + 1
				t.Errorf("%s:%d: names a product or a ticket", p, line)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
