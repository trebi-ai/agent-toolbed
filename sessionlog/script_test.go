package sessionlog

import (
	"path/filepath"
	"slices"
	"testing"
)

func TestScriptUses(t *testing.T) {
	t.Parallel()
	tests := []struct {
		script string
		dir    string
		want   []Use
	}{
		{"gh pr view | jq .x && just test || make", "/w", []Use{{"gh", "", "/w"}, {"jq", "", "/w"}, {"just", "", "/w"}, {"make", "", "/w"}}},
		{"FOO=1 BAR=2 sling run", "", []Use{{Name: "sling"}}},
		{"sudo -E env X=1 timeout 5 nohup ffmpeg -i a", "", []Use{{Name: "ffmpeg"}}},
		{"ls | xargs -n1 rg foo", "", []Use{{Name: "ls"}, {Name: "rg"}}},
		{"cat <<'EOF' > a.py\nimport json\nprune\nEOF\npython3 a.py", "", []Use{{Name: "cat"}, {Name: "python3"}}},
		{"python3 -c \"import os\nprint(1)\"", "", []Use{{Name: "python3"}}},
		{"echo $(jq -r .a f) `yq .b g`", "", []Use{{Name: "jq"}, {Name: "yq"}}},
		{"bash -lc 'rg x | sort'", "", []Use{{Name: "bash"}, {Name: "rg"}, {Name: "sort"}}},
		{"/opt/homebrew/bin/jq .", "", []Use{{Name: "jq", Path: "/opt/homebrew/bin/jq"}}},
		{"./scripts/test.sh", "", []Use{{Name: "test.sh", Path: "./scripts/test.sh"}}},
		{"cd app && go test ./x", "/w", []Use{{"go", "", filepath.Join("/w", "app")}}},
		{"cd $X && go test", "/w", []Use{{"go", "", "/w"}}},
		{"cd ~/p && go test", "/w", []Use{{"go", "", "~/p"}}},
		{"(cd sub && make) && make", "/w", []Use{{"make", "", filepath.Join("/w", "sub")}, {"make", "", "/w"}}},
		{"JQ .", "", []Use{{Name: "JQ"}}},
		{"if true; then gh api x; fi", "", []Use{{Name: "gh"}}},
		{"for f in $(ls); do wc -l $f; done", "", []Use{{Name: "ls"}, {Name: "wc"}}},
		{"command -v jq && time rg x", "", []Use{{Name: "rg"}}},
		{"echo \"a", "", nil},
		{"jq '.a' \"b", "", []Use{{Name: "jq"}}},
	}
	for _, tt := range tests {
		got := Script(tt.script).Uses(tt.dir)
		if !slices.Equal(got, tt.want) {
			t.Errorf("%q: uses = %+v, want %+v", tt.script, got, tt.want)
		}
	}
}
