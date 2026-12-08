package toolbed

import (
	"bufio"
	"bytes"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
)

// ProjectKind is the kind of a project of a work folder.
type ProjectKind string

// Project is the project of a work folder: a git repository, a folder that
// is not in a repository (for example a workspace root), or none (the home
// folder, a temp folder, or no folder). Remote is the origin URL with no
// scheme, user and .git, for example github.com/org/repo.
type Project struct {
	Root   string      `json:"root"`
	Kind   ProjectKind `json:"kind"`
	Name   string      `json:"name"`
	Remote string      `json:"remote"`
}

// ProjectResolver maps work folders to projects. A git worktree counts as
// its main repository. It keeps the result of each folder.
type ProjectResolver struct {
	home  string
	temp  []string
	mu    sync.Mutex
	cache map[string]Project
	// stat is os.Lstat; a test counts the calls.
	stat func(string) (os.FileInfo, error)
}

const (
	ProjectRepo   ProjectKind = "repo"
	ProjectFolder ProjectKind = "folder"
	ProjectNone   ProjectKind = "none"
)

var (
	worktreeGroup = regexp.MustCompile(`/\.wt/[^/]+(/|$)`)
	gitURLScheme  = regexp.MustCompile(`^[a-z+]+://`)
	gitSCP        = regexp.MustCompile(`^(?:[^@/]+@)?([^:/]+):(.+)$`)
)

// NewProjectResolver makes a resolver. home is the home folder of the user.
// A folder below one of tempDirs has no project. A temp folder that holds
// the home folder does not count.
func NewProjectResolver(home string, tempDirs []string) *ProjectResolver {
	r := &ProjectResolver{home: filepath.Clean(home), cache: map[string]Project{}, stat: os.Lstat}
	for _, t := range tempDirs {
		if t == "" {
			continue
		}
		t = filepath.Clean(t)
		if home != "" && strings.HasPrefix(r.home+string(filepath.Separator), t+string(filepath.Separator)) {
			continue
		}
		r.temp = append(r.temp, t)
	}
	return r
}

// Resolve gives the project of dir. A dir that does not exist loses a
// /.wt/<task>/ segment (a removed worktree group), and then the nearest
// folder that exists counts. The first folder up to the home folder with
// .git is the root. With no .git, the folder itself is a folder project.
func (r *ProjectResolver) Resolve(dir string) Project {
	r.mu.Lock()
	defer r.mu.Unlock()
	if p, ok := r.cache[dir]; ok {
		return p
	}
	p := r.resolve(dir)
	r.cache[dir] = p
	return p
}

func (r *ProjectResolver) resolve(dir string) Project {
	if rest, ok := strings.CutPrefix(dir, "~"); ok && (rest == "" || rest[0] == '/') {
		dir = r.home + rest
	}
	if dir == "" || !filepath.IsAbs(dir) || r.none(filepath.Clean(dir)) {
		return Project{Kind: ProjectNone}
	}
	dir = filepath.Clean(dir)
	if !r.exists(dir) {
		dir = r.nearest(filepath.FromSlash(worktreeGroup.ReplaceAllString(filepath.ToSlash(dir), "/")))
		if r.none(dir) {
			return Project{Kind: ProjectNone}
		}
	}
	if p, ok := r.repo(dir); ok {
		return p
	}
	if s := filepath.ToSlash(dir); worktreeGroup.MatchString(s) {
		// A worktree group folder counts as its workspace.
		return r.resolve(filepath.FromSlash(strings.TrimSuffix(worktreeGroup.ReplaceAllString(s, "/"), "/")))
	}
	return Project{Root: dir, Kind: ProjectFolder, Name: filepath.Base(dir)}
}

// none is true for the home folder and for a temp folder.
func (r *ProjectResolver) none(dir string) bool {
	if dir == r.home || dir == string(filepath.Separator) {
		return true
	}
	for _, t := range r.temp {
		if dir == t || strings.HasPrefix(dir, t+string(filepath.Separator)) {
			return true
		}
	}
	return false
}

func (r *ProjectResolver) exists(p string) bool {
	_, err := r.stat(p)
	return err == nil
}

// nearest gives dir or the nearest parent that exists.
func (r *ProjectResolver) nearest(dir string) string {
	for !r.exists(dir) {
		up := filepath.Dir(dir)
		if up == dir {
			return dir
		}
		dir = up
	}
	return dir
}

// repo walks up from dir to the home folder and finds .git.
func (r *ProjectResolver) repo(dir string) (Project, bool) {
	for cur := dir; cur != r.home; {
		fi, err := r.stat(filepath.Join(cur, ".git"))
		if err == nil {
			root := cur
			if !fi.IsDir() {
				root = worktreeMain(filepath.Join(cur, ".git"), cur)
			}
			return Project{Root: root, Kind: ProjectRepo, Name: filepath.Base(root), Remote: originRemote(root)}, true
		}
		up := filepath.Dir(cur)
		if up == cur {
			break
		}
		cur = up
	}
	return Project{}, false
}

// worktreeMain reads a .git file ("gitdir: <main>/.git/worktrees/<name>")
// and gives <main>. Another .git file (a submodule) gives dir.
func worktreeMain(gitFile, dir string) string {
	data, err := os.ReadFile(gitFile)
	if err != nil {
		return dir
	}
	gitdir, ok := strings.CutPrefix(strings.TrimSpace(string(data)), "gitdir:")
	if !ok {
		return dir
	}
	gitdir = strings.TrimSpace(gitdir)
	if !filepath.IsAbs(gitdir) {
		gitdir = filepath.Join(dir, gitdir)
	}
	sep := string(filepath.Separator)
	if i := strings.LastIndex(gitdir, sep+".git"+sep+"worktrees"+sep); i >= 0 {
		return gitdir[:i]
	}
	return dir
}

// originRemote reads the origin URL of a repository from .git/config.
func originRemote(root string) string {
	data, err := os.ReadFile(filepath.Join(root, ".git", "config"))
	if err != nil {
		return ""
	}
	in := false
	sc := bufio.NewScanner(bytes.NewReader(data))
	for sc.Scan() {
		l := strings.TrimSpace(sc.Text())
		if strings.HasPrefix(l, "[") {
			in = l == `[remote "origin"]`
			continue
		}
		if k, v, ok := strings.Cut(l, "="); in && ok && strings.TrimSpace(k) == "url" {
			return remoteName(strings.TrimSpace(v))
		}
	}
	return ""
}

// remoteName removes the scheme, the user and .git from a git URL.
func remoteName(u string) string {
	switch {
	case gitURLScheme.MatchString(u):
		u = gitURLScheme.ReplaceAllString(u, "")
		if at := strings.Index(u, "@"); at >= 0 && at < strings.Index(u+"/", "/") {
			u = u[at+1:]
		}
	case gitSCP.MatchString(u):
		m := gitSCP.FindStringSubmatch(u)
		u = m[1] + "/" + m[2]
	}
	return strings.TrimSuffix(strings.TrimSuffix(u, "/"), ".git")
}
