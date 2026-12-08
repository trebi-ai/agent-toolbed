package toolbed

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"

	"go.yaml.in/yaml/v3"
)

// RepoFile is .agent-toolbed.yaml at the root of a repository: the tools that
// the repository needs. A needs file has the same format.
type RepoFile struct {
	Needs []string
	file  *yamlFile
}

const RepoFileName = ".agent-toolbed.yaml"

// emptyRepoFile is the text of a repository file that does not exist yet.
const emptyRepoFile = "needs: []\n"

var ErrNoRepository = errors.New("toolbed: not in a repository")

// LoadRepoFile reads a repository file or a needs file. A missing file gives
// an empty file.
func LoadRepoFile(path string) (*RepoFile, error) {
	f, err := readYAMLFile(path, emptyRepoFile)
	if err != nil {
		return nil, err
	}
	r := &RepoFile{file: f}
	if err := r.decode(); err != nil {
		return nil, err
	}
	return r, nil
}

// FindRepoFile walks up from dir to the root of the repository: the first
// folder with a .git folder or a .git file, so a worktree counts as its
// repository. It gives the path of the repository file there, and ok false
// when that file does not exist. The walk stops below userHome, so a home
// folder in git is not a repository. The path is empty when dir is not in a
// repository.
func FindRepoFile(dir, userHome string) (path string, ok bool, err error) {
	dir, err = filepath.Abs(dir)
	if err != nil {
		return "", false, fmt.Errorf("find %s: %w", RepoFileName, err)
	}
	userHome = filepath.Clean(userHome)
	for {
		if userHome != "." && dir == userHome {
			return "", false, nil
		}
		if _, err := os.Lstat(filepath.Join(dir, ".git")); err == nil {
			p := filepath.Join(dir, RepoFileName)
			_, err := os.Stat(p)
			switch {
			case err == nil:
				return p, true, nil
			case errors.Is(err, fs.ErrNotExist):
				return p, false, nil
			default:
				return "", false, fmt.Errorf("find %s: %w", RepoFileName, err)
			}
		}
		up := filepath.Dir(dir)
		if up == dir {
			return "", false, nil
		}
		dir = up
	}
}

func (r *RepoFile) Path() string { return r.file.path }

// Bytes gives the text of the file with the edits.
func (r *RepoFile) Bytes() ([]byte, error) { return r.file.src, nil }

// Add adds name at the end of needs. It gives false when it is there.
func (r *RepoFile) Add(name string) (bool, error) {
	if err := checkName(name); err != nil {
		return false, err
	}
	if slices.Contains(r.Needs, name) {
		return false, nil
	}
	return true, r.editNeeds(func(seq *yaml.Node) { seq.Content = append(seq.Content, scalar(name)) })
}

// Remove removes name from needs. It gives false when it is not there.
func (r *RepoFile) Remove(name string) (bool, error) {
	if !slices.Contains(r.Needs, name) {
		return false, nil
	}
	return true, r.editNeeds(func(seq *yaml.Node) {
		seq.Content = slices.DeleteFunc(seq.Content, func(n *yaml.Node) bool { return n.Value == name })
	})
}

// Save writes the file when its bytes change.
func (r *RepoFile) Save() error { return r.file.save() }

// editNeeds changes the needs sequence and writes its entry again. A flow
// sequence stays a flow sequence.
func (r *RepoFile) editNeeds(change func(seq *yaml.Node)) error {
	top := r.file.top()
	i := keyIndex(top, "needs")
	if i < 0 {
		seq := &yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq", Style: yaml.FlowStyle}
		change(seq)
		if err := r.file.appendTop(scalar("needs"), seq); err != nil {
			return err
		}
		return r.decode()
	}
	seq := top.Content[i+1]
	if seq.Kind != yaml.SequenceNode {
		*seq = yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq", Style: yaml.FlowStyle}
	}
	change(seq)
	if err := r.file.setEntry(top, i); err != nil {
		return err
	}
	return r.decode()
}

func (r *RepoFile) decode() error {
	f := r.file
	r.Needs = nil
	top := f.top()
	for i := 0; i < len(top.Content); i += 2 {
		k, v := top.Content[i], top.Content[i+1]
		if k.Value != "needs" {
			return f.errorf(k, "unknown key %q: this file has only needs", k.Value)
		}
		if v.Tag == "!!null" {
			continue
		}
		if v.Kind != yaml.SequenceNode {
			return f.errorf(v, "needs must be a list of tool names")
		}
		for _, n := range v.Content {
			if err := checkName(n.Value); err != nil {
				return f.errorf(n, "tool name %q: use letters, digits and . _ @ + -, or @scope/name", n.Value)
			}
			r.Needs = append(r.Needs, n.Value)
		}
	}
	return nil
}
