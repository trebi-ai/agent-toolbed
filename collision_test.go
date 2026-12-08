package toolbed

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestCollisions(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name  string
		setup func(m *versionMachine, repo string)
		want  []CollisionKind
		note  string
	}{
		{"two copies on PATH", func(m *versionMachine, _ string) {
			m.exe(filepath.Join(m.root, "local", "bin", "jq"))
			m.path = append(m.path, filepath.Join(m.root, "local", "bin"))
		}, []CollisionKind{CollisionTwoCopies}, "the first copy wins: "},
		{"a folder pin", func(m *versionMachine, repo string) {
			m.brewInstall("node", "22.1.0")
			m.write(filepath.Join(m.home, "toolbed.yaml"), "version: 1\ntools:\n  node:\n")
			m.write(filepath.Join(m.home, "toolbed.lock"), "version: 1\ntools:\n  node:\n    version: 20.11.0\n    source: system\n    system: {brew: node}\n")
			m.write(filepath.Join(repo, ".nvmrc"), "22\n")
		}, []CollisionKind{CollisionFolderPin}, "the folder pin wins for node: 22 in ~/src/app/.nvmrc; the lock has 20.11.0"},
		{"a folder pin in mise.toml that agrees", func(m *versionMachine, repo string) {
			m.write(filepath.Join(m.home, "toolbed.yaml"), "version: 1\ntools:\n  node:\n")
			m.write(filepath.Join(m.home, "toolbed.lock"), "version: 1\ntools:\n  node:\n    version: 20.11.0\n    source: system\n")
			m.write(filepath.Join(repo, "mise.toml"), "[tools]\nnode = \"20\"\n")
		}, nil, ""},
		{"two tools give one command", func(m *versionMachine, _ string) {
			m.write(filepath.Join(m.home, "toolbed.yaml"), "version: 1\ntools:\n  imagemagick:\n")
			m.write(filepath.Join(m.home, "layers", "product.yaml"), "version: 1\ntools:\n  graphicsmagick:\n")
			m.write(filepath.Join(m.home, "toolbed.lock"), "version: 1\ntools:\n"+
				"  imagemagick:\n    version: 7.1.1-41\n    source: system\n    bins: [magick, convert]\n"+
				"  graphicsmagick:\n    version: 1.3.45\n    source: system\n    bins: [gm, convert]\n")
		}, []CollisionKind{CollisionOneCommand}, "imagemagick and graphicsmagick give convert; imagemagick gets the link"},
		{"bins ends the one command collision", func(m *versionMachine, _ string) {
			m.write(filepath.Join(m.home, "toolbed.yaml"), "version: 1\ntools:\n  imagemagick:\n    bins: [magick]\n  graphicsmagick:\n")
			m.write(filepath.Join(m.home, "toolbed.lock"), "version: 1\ntools:\n"+
				"  imagemagick:\n    version: 7.1.1-41\n    source: system\n    bins: [magick, convert]\n"+
				"  graphicsmagick:\n    version: 1.3.45\n    source: system\n    bins: [gm, convert]\n")
		}, nil, ""},
		{"two builds of one version", func(m *versionMachine, _ string) {
			m.write(filepath.Join(m.home, "toolbed.yaml"), "version: 1\ntools:\n  jq:\n")
			m.write(filepath.Join(m.prefix, "Cellar", "jq", "1.7.1", "bin", "jq"), "#!/bin/sh\necho jq-1.7.1\n")
			release := m.write(filepath.Join(m.user, ".local", "share", "mise", "installs", "aqua-jqlang-jq", "1.7.1", "bin", "jq"),
				"#!/bin/sh\necho 'jq-1.7.1 (release)'\n")
			if err := os.Chmod(release, 0o755); err != nil {
				t.Fatal(err)
			}
			m.symlink(release, filepath.Join(m.home, "bin", "jq"))
		}, []CollisionKind{CollisionBuildDiffers}, "two builds of jq 1.7.1 give a different --version"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			m := newVersionMachine(t, nil)
			m.write(filepath.Join(m.home, "toolbed.yaml"), "version: 1\ntools:\n  jq:\n")
			repo := m.repo()
			tt.setup(m, repo)
			cs, err := m.open(Options{}).Collisions(t.Context(), filepath.Join(repo, "web"))
			if err != nil {
				t.Fatal(err)
			}
			var kinds []CollisionKind
			for _, c := range cs {
				kinds = append(kinds, c.Kind)
				if tt.note != "" && !strings.Contains(c.Note, tt.note) {
					t.Errorf("note = %q, want %q", c.Note, tt.note)
				}
			}
			if !slices.Equal(kinds, tt.want) {
				t.Fatalf("collisions = %+v, want %v", cs, tt.want)
			}
		})
	}
}

func TestReadPinFile(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	tests := []struct {
		name, text string
		want       map[string]string
	}{
		{"mise.toml", "[tools]\nnode = [\"22\", \"20\"]\npython = { version = \"3.12\" }\njq = \"1.7\"\n", map[string]string{"node": "22", "python": "3.12"}},
		{".tool-versions", "# comment\nnodejs 20.11.0\ngolang 1.22.3 1.21\n", map[string]string{"node": "20.11.0", "go": "1.22.3"}},
		{".nvmrc", "\nv20.11.0\n", map[string]string{"node": "v20.11.0"}},
		{".python-version", "3.12.1\n3.11\n", map[string]string{"python": "3.12.1"}},
	}
	for _, tt := range tests {
		p := filepath.Join(dir, tt.name)
		if err := os.WriteFile(p, []byte(tt.text), 0o600); err != nil {
			t.Fatal(err)
		}
		got := readPinFile(p)
		if len(got) != len(tt.want) {
			t.Errorf("%s = %v", tt.name, got)
		}
		for k, v := range tt.want {
			if got[k] != v {
				t.Errorf("%s = %v, want %v", tt.name, got, tt.want)
			}
		}
	}
}
