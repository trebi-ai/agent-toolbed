//go:build !windows

package toolbed

import (
	"os"
	"path/filepath"
	"testing"
)

func TestStubScript(t *testing.T) {
	t.Parallel()
	tests := []struct {
		self []string
		want string
	}{
		{[]string{"/x/agent-toolbed"}, "#!/bin/sh\n# agent-toolbed stub 1 tool=jq\n" +
			"if [ -x '/x/agent-toolbed' ]; then exec '/x/agent-toolbed' stub 'jq' -- \"$@\"; fi\n" +
			"exec agent-toolbed stub 'jq' -- \"$@\"\n"},
		{[]string{"/x/prod", "toolbed"}, "#!/bin/sh\n# agent-toolbed stub 1 tool=jq\n" +
			"if [ -x '/x/prod' ]; then exec '/x/prod' 'toolbed' stub 'jq' -- \"$@\"; fi\n" +
			"exec agent-toolbed stub 'jq' -- \"$@\"\n"},
		{[]string{"/Applications/My App/it's"}, "#!/bin/sh\n# agent-toolbed stub 1 tool=jq\n" +
			"if [ -x '/Applications/My App/it'\\''s' ]; then exec '/Applications/My App/it'\\''s' stub 'jq' -- \"$@\"; fi\n" +
			"exec agent-toolbed stub 'jq' -- \"$@\"\n"},
		{nil, "#!/bin/sh\n# agent-toolbed stub 1 tool=jq\nexec agent-toolbed stub 'jq' -- \"$@\"\n"},
	}
	for _, tt := range tests {
		if got := string(NewBin("/b", tt.self).stubText("jq", "jq")); got != tt.want {
			t.Errorf("self %q:\n%s\nwant\n%s", tt.self, got, tt.want)
		}
	}
}

func TestStubFile(t *testing.T) {
	t.Parallel()
	bin := t.TempDir()
	b := NewBin(bin, []string{"/x/prod", "toolbed"})
	if err := b.Stub("convert", "imagemagick"); err != nil {
		t.Fatal(err)
	}
	entries, err := b.Entries()
	if err != nil || len(entries) != 1 || !entries[0].Stub || entries[0].Tool != "imagemagick" {
		t.Fatalf("entries = %+v, %v", entries, err)
	}
	st, err := os.Stat(filepath.Join(bin, "convert"))
	if err != nil || st.Mode().Perm() != 0o755 {
		t.Fatalf("stat = %v, %v", st, err)
	}
}
