package toolbed

import (
	"archive/tar"
	"cmp"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// SkillStore is the one copy of each skill in <home>/skills.
type SkillStore struct {
	dir string
}

// maxSkillBytes bounds the extracted files and the download of one skill.
const maxSkillBytes = 32 << 20

// githubAPIDefault is the GitHub API root.
const githubAPIDefault = "https://api.github.com"

// skillWaitDefault bounds one skill command.
const skillWaitDefault = 20 * time.Second

// gitHub reads the GitHub API for the skill part.
type gitHub struct {
	api   string
	http  *http.Client
	token string
}

// fetchedSkill is one skill from a source.
type fetchedSkill struct {
	name   string
	dir    string
	hash   string
	commit string
}

// tailBuffer keeps the last max bytes that are written to it.
type tailBuffer struct {
	buf []byte
	max int
}

// SkillStore gives the store of this bed.
func (b *Bed) SkillStore() SkillStore { return SkillStore{dir: b.home.Skills()} }

// Path gives the folder of one skill in the store.
func (s SkillStore) Path(name string) string { return filepath.Join(s.dir, name) }

// Has is true when the store has a copy of the skill.
func (s SkillStore) Has(name string) bool {
	st, err := os.Stat(s.Path(name))
	return err == nil && st.IsDir()
}

// Hash gives the content hash of the store copy of one skill.
func (s SkillStore) Hash(name string) (string, error) {
	if err := checkSkillName(name); err != nil {
		return "", err
	}
	if !s.Has(name) {
		return "", fmt.Errorf("%w: skill %s", ErrNotFound, name)
	}
	return SkillHash(os.DirFS(s.Path(name)))
}

// Names gives the skill names in the store, sorted.
func (s SkillStore) Names() ([]string, error) {
	entries, err := os.ReadDir(s.dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", s.dir, err)
	}
	var out []string
	for _, e := range entries {
		if e.IsDir() && !strings.HasPrefix(e.Name(), ".") {
			out = append(out, e.Name())
		}
	}
	return out, nil
}

// Replace copies src into the store under name. The old copy stays when
// the copy fails.
func (s SkillStore) Replace(name, src string) error {
	return s.replace(name, src, false)
}

// Remove moves the store copy to backup when backup is not empty, else
// deletes it.
func (s SkillStore) Remove(name, backup string) error {
	if err := checkSkillName(name); err != nil {
		return err
	}
	p := s.Path(name)
	if _, err := os.Lstat(p); errors.Is(err, fs.ErrNotExist) {
		return nil
	} else if err != nil {
		return fmt.Errorf("stat %s: %w", p, err)
	}
	if backup == "" {
		if err := os.RemoveAll(p); err != nil {
			return fmt.Errorf("remove %s: %w", p, err)
		}
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(backup), 0o700); err != nil {
		return fmt.Errorf("make %s: %w", filepath.Dir(backup), err)
	}
	if err := os.Rename(p, backup); err != nil {
		return fmt.Errorf("move %s to %s: %w", p, backup, err)
	}
	return nil
}

// replaceLocal copies a skill from a local harness folder. A symlink to a
// file outside that folder is copied as a regular file.
func (s SkillStore) replaceLocal(name, src string) error {
	return s.replace(name, src, true)
}

func (s SkillStore) replace(name, src string, allowExternal bool) error {
	if err := checkSkillName(name); err != nil {
		return err
	}
	if err := os.MkdirAll(s.dir, 0o700); err != nil {
		return fmt.Errorf("make %s: %w", s.dir, err)
	}
	if _, err := os.Stat(src); err != nil {
		return fmt.Errorf("read %s: %w", src, err)
	}
	tmp, err := os.MkdirTemp(s.dir, "."+name+".tmp-")
	if err != nil {
		return fmt.Errorf("make a copy of %s: %w", src, err)
	}
	if err := copySkillTree(src, tmp, allowExternal); err != nil {
		_ = os.RemoveAll(tmp) // the copy error wins
		return err
	}
	dest := s.Path(name)
	if err := replaceDir(dest, tmp); err != nil {
		_ = os.RemoveAll(tmp) // the replace error wins
		return err
	}
	return nil
}

// Commit gives the commit id of ref, or HEAD when ref is empty.
func (g gitHub) Commit(ctx context.Context, owner, repo, ref string) (string, error) {
	if ref == "" {
		ref = "HEAD"
	}
	base := cmp.Or(g.api, githubAPIDefault)
	u := fmt.Sprintf("%s/repos/%s/%s/commits/%s", strings.TrimSuffix(base, "/"), url.PathEscape(owner), url.PathEscape(repo), url.PathEscape(ref))
	resp, err := g.get(ctx, u, "application/vnd.github.sha")
	if err != nil {
		return "", err
	}
	defer resp.Body.Close() //nolint:errcheck // a read response has no close error
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxSkillBytes))
	if err != nil {
		return "", fmt.Errorf("read %s: %w", u, err)
	}
	commit := strings.TrimSpace(string(data))
	if commit == "" {
		return "", fmt.Errorf("GET %s: no commit", u)
	}
	return commit, nil
}

// Fetch downloads the tar of one commit and extracts only path into dst.
func (g gitHub) Fetch(ctx context.Context, owner, repo, commit, dir, dst string) error {
	base := cmp.Or(g.api, githubAPIDefault)
	u := fmt.Sprintf("%s/repos/%s/%s/tarball/%s", strings.TrimSuffix(base, "/"), url.PathEscape(owner), url.PathEscape(repo), url.PathEscape(commit))
	resp, err := g.get(ctx, u, "application/vnd.github+json")
	if err != nil {
		return err
	}
	defer resp.Body.Close() //nolint:errcheck // a read response has no close error
	gz, err := gzip.NewReader(resp.Body)
	if err != nil {
		return fmt.Errorf("read %s: %w", u, err)
	}
	defer gz.Close() //nolint:errcheck // a read stream has no close error
	if err := os.MkdirAll(dst, 0o700); err != nil {
		return fmt.Errorf("make %s: %w", dst, err)
	}
	return extractSkillTar(tar.NewReader(gz), dst, dir)
}

// FetchFile gives the bytes of one file of a commit, at most maxSkillBytes.
// An empty file is AGENTS.md.
func (g gitHub) FetchFile(ctx context.Context, owner, repo, commit, file string) ([]byte, error) {
	if file == "" {
		file = "AGENTS.md"
	}
	base := cmp.Or(g.api, githubAPIDefault)
	parts := strings.Split(file, "/")
	for i, p := range parts {
		parts[i] = url.PathEscape(p)
	}
	u := fmt.Sprintf("%s/repos/%s/%s/contents/%s?ref=%s", strings.TrimSuffix(base, "/"),
		url.PathEscape(owner), url.PathEscape(repo), strings.Join(parts, "/"), url.PathEscape(commit))
	resp, err := g.get(ctx, u, "application/vnd.github.raw")
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close() //nolint:errcheck // a read response has no close error
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxSkillBytes+1))
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", u, err)
	}
	if len(data) > maxSkillBytes {
		return nil, fmt.Errorf("GET %s: more than 32 MiB", u)
	}
	return data, nil
}

func (g gitHub) get(ctx context.Context, u, accept string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, fmt.Errorf("GET %s: %w", u, err)
	}
	req.Header.Set("Accept", accept)
	req.Header.Set("User-Agent", "toolbed")
	if g.token != "" {
		req.Header.Set("Authorization", "Bearer "+g.token)
	}
	client := g.http
	if client == nil {
		client = http.DefaultClient
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("GET %s: %w", u, err)
	}
	if resp.StatusCode != http.StatusOK {
		_ = resp.Body.Close() // the status error wins
		return nil, fmt.Errorf("GET %s: %s", u, resp.Status)
	}
	return resp, nil
}

// Write keeps the last max bytes of p.
func (t *tailBuffer) Write(p []byte) (int, error) {
	t.buf = append(t.buf, p...)
	if len(t.buf) > t.max {
		t.buf = t.buf[len(t.buf)-t.max:]
	}
	return len(p), nil
}

func (t *tailBuffer) String() string { return string(t.buf) }

// fetchSkills gives the fresh skills of one declared tool. The caller
// calls the func to remove the temporary folders.
func (b *Bed) fetchSkills(ctx context.Context, d Declared, e LockEntry) ([]fetchedSkill, func(), error) {
	var dirs []string
	clean := func() {
		for _, p := range dirs {
			_ = os.RemoveAll(p) // a temporary folder
		}
	}
	cleanup := clean
	cache := filepath.Join(b.home.Cache(), "skills")
	newTemp := func() (string, error) {
		if err := os.MkdirAll(cache, 0o700); err != nil {
			return "", fmt.Errorf("make %s: %w", cache, err)
		}
		dir, err := os.MkdirTemp(cache, "skill-")
		if err != nil {
			return "", fmt.Errorf("make a skill folder: %w", err)
		}
		dirs = append(dirs, dir)
		return dir, nil
	}
	spec := d.Spec.Skills
	if spec == nil {
		return nil, cleanup, ErrSkillSource
	}
	switch spec.Kind() {
	case SkillCommand:
		return b.fetchCommandSkill(ctx, d, newTemp, clean)
	case SkillGitHub:
		return b.fetchGitHubSkill(ctx, d, e, newTemp, clean)
	case SkillOwn:
		return b.fetchOwnSkill(d, clean)
	case SkillLocal:
		return b.fetchLocalSkill(d, clean)
	case SkillSet:
		return b.fetchSetSkill(d, clean)
	}
	return nil, cleanup, fmt.Errorf("%w: skills: unknown source", ErrInvalid)
}

func (b *Bed) fetchCommandSkill(ctx context.Context, d Declared, newTemp func() (string, error), clean func()) ([]fetchedSkill, func(), error) {
	dir, err := newTemp()
	if err != nil {
		return nil, clean, err
	}
	spec := d.Spec.Skills
	argv := make([]string, len(spec.Command))
	for i, a := range spec.Command {
		argv[i] = strings.ReplaceAll(a, "{dir}", dir)
	}
	if slices.Contains(b.commands(d), argv[0]) && exists(filepath.Join(b.home.Bin(), argv[0])) {
		argv[0] = filepath.Join(b.home.Bin(), argv[0])
	} else if prog, err := b.env.LookPath(argv[0]); err == nil {
		argv[0] = prog
	}
	wait := b.skillTimeout
	if wait <= 0 {
		wait = skillWaitDefault
	}
	cctx, cancel := context.WithTimeout(ctx, wait)
	defer cancel()
	cmd := exec.CommandContext(cctx, argv[0], argv[1:]...)
	cmd.Env = append(os.Environ(), "PATH="+strings.Join(b.env.Path, string(os.PathListSeparator)))
	cmd.Stdout = io.Discard
	cmd.WaitDelay = 100 * time.Millisecond
	tail := &tailBuffer{max: 2048}
	cmd.Stderr = tail
	if err := cmd.Run(); err != nil {
		if errors.Is(cctx.Err(), context.DeadlineExceeded) {
			return nil, clean, fmt.Errorf("run %s: timeout after %s: %w", strings.Join(argv, " "), wait, cctx.Err())
		}
		if msg := strings.TrimSpace(tail.String()); msg != "" {
			return nil, clean, fmt.Errorf("run %s: %w: %s", strings.Join(argv, " "), err, msg)
		}
		return nil, clean, fmt.Errorf("run %s: %w", strings.Join(argv, " "), err)
	}
	skills, err := scanSkillDir(dir, d.Name, "")
	if err != nil {
		clean()
		return nil, clean, err
	}
	return skills, clean, nil
}

func (b *Bed) fetchGitHubSkill(ctx context.Context, d Declared, e LockEntry, newTemp func() (string, error), clean func()) ([]fetchedSkill, func(), error) {
	owner, repo, p, ref, ok := d.Spec.Skills.From.GitHub()
	if !ok {
		return nil, clean, fmt.Errorf("%w: skills: from: %s", ErrInvalid, d.Spec.Skills.From)
	}
	p = strings.Trim(p, "/")
	g := gitHub{api: b.githubAPI, http: b.http, token: b.getenvValue("GITHUB_TOKEN")}
	commit := lockedSkillCommit(e)
	if commit == "" {
		var err error
		if commit, err = g.Commit(ctx, owner, repo, ref); err != nil {
			return nil, clean, err
		}
	}
	dir, err := newTemp()
	if err != nil {
		return nil, clean, err
	}
	if err := g.Fetch(ctx, owner, repo, commit, p, dir); err != nil {
		clean()
		return nil, clean, err
	}
	name := repo
	if p != "" {
		name = path.Base(p)
	}
	skills, err := scanSkillDir(dir, name, commit)
	if err != nil {
		clean()
		return nil, clean, err
	}
	return skills, clean, nil
}

func (b *Bed) fetchOwnSkill(d Declared, clean func()) ([]fetchedSkill, func(), error) {
	store := b.SkillStore()
	dirs := map[string]bool{}
	if store.Has(d.Name) {
		dirs[store.Path(d.Name)] = true
	}
	entries, err := os.ReadDir(store.dir)
	if err == nil {
		for _, ent := range entries {
			if ent.IsDir() && strings.HasPrefix(ent.Name(), d.Name+"@") {
				dirs[store.Path(ent.Name())] = true
			}
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return nil, clean, fmt.Errorf("read %s: %w", store.dir, err)
	}
	var out []fetchedSkill
	for _, dir := range slices.Sorted(maps.Keys(dirs)) {
		skills, err := scanSkillDir(dir, filepath.Base(dir), "")
		if err != nil {
			continue
		}
		out = append(out, skills...)
	}
	if len(out) == 0 {
		return nil, clean, ErrSkillSource
	}
	slices.SortFunc(out, func(a, b fetchedSkill) int { return cmp.Compare(a.name, b.name) })
	return out, clean, nil
}

func (b *Bed) fetchLocalSkill(d Declared, clean func()) ([]fetchedSkill, func(), error) {
	p, ok := d.Spec.Skills.From.Local(b.env.Home, d.Base)
	if !ok {
		return nil, clean, fmt.Errorf("%w: skills: from: %s", ErrInvalid, d.Spec.Skills.From)
	}
	if _, err := os.Stat(p); err != nil {
		return nil, clean, fmt.Errorf("skill source %s: %w", p, err)
	}
	skills, err := scanSkillDir(p, filepath.Base(p), "")
	if err != nil {
		return nil, clean, err
	}
	return skills, clean, nil
}

func (b *Bed) fetchSetSkill(d Declared, clean func()) ([]fetchedSkill, func(), error) {
	name, ok := strings.CutPrefix(string(d.Spec.Skills.From), "set:")
	if !ok || !setName.MatchString(name) {
		return nil, clean, fmt.Errorf("%w: skills: from: %s", ErrInvalid, d.Spec.Skills.From)
	}
	if d.Base == "" {
		return nil, clean, fmt.Errorf("skill source %s: no config folder", d.Spec.Skills.From)
	}
	p := filepath.Join(d.Base, "skills", name)
	if _, err := os.Stat(p); err != nil {
		return nil, clean, fmt.Errorf("skill source %s: %w", p, err)
	}
	skills, err := scanSkillDir(p, name, "")
	if err != nil {
		return nil, clean, err
	}
	return skills, clean, nil
}

// lockedSkillCommit gives the commit that the lock keeps for a git skill.
func lockedSkillCommit(e LockEntry) string {
	for _, name := range slices.Sorted(maps.Keys(e.Skills)) {
		if c := e.Skills[name].Commit; c != "" {
			return c
		}
	}
	return ""
}

// scanSkillDir gives the skills in a folder. A folder with SKILL.md is one
// skill named defaultName. A folder with no SKILL.md gives one skill for
// each subfolder with SKILL.md.
func scanSkillDir(dir, defaultName, commit string) ([]fetchedSkill, error) {
	if _, err := os.Stat(filepath.Join(dir, "SKILL.md")); err == nil {
		hash, err := SkillHash(os.DirFS(dir))
		if err != nil {
			return nil, err
		}
		return []fetchedSkill{{name: defaultName, dir: dir, hash: hash, commit: commit}}, nil
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", dir, err)
	}
	var out []fetchedSkill
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		sub := filepath.Join(dir, e.Name())
		if _, err := os.Stat(filepath.Join(sub, "SKILL.md")); err != nil {
			continue
		}
		hash, err := SkillHash(os.DirFS(sub))
		if err != nil {
			return nil, err
		}
		out = append(out, fetchedSkill{name: e.Name(), dir: sub, hash: hash, commit: commit})
	}
	if len(out) == 0 {
		return nil, ErrSkillSource
	}
	slices.SortFunc(out, func(a, b fetchedSkill) int { return cmp.Compare(a.name, b.name) })
	return out, nil
}

func checkSkillName(name string) error {
	if name == "" || name == "." || strings.ContainsAny(name, `/\`) || strings.Contains(name, "..") {
		return fmt.Errorf("%w: skill name %q", ErrInvalid, name)
	}
	return nil
}

// replaceDir moves the old copy away, puts tmp in its place, then removes
// the old copy.
func replaceDir(dest, tmp string) error {
	old := ""
	if _, err := os.Lstat(dest); err == nil {
		dir := filepath.Dir(dest)
		spare, err := os.MkdirTemp(dir, "."+filepath.Base(dest)+".old-")
		if err != nil {
			return fmt.Errorf("replace %s: %w", dest, err)
		}
		_ = os.Remove(spare) // rename takes its place
		if err := os.Rename(dest, spare); err != nil {
			return fmt.Errorf("replace %s: %w", dest, err)
		}
		old = spare
	}
	if err := os.Rename(tmp, dest); err != nil {
		if old != "" {
			_ = os.Rename(old, dest) // the rename error wins
		}
		return fmt.Errorf("replace %s: %w", dest, err)
	}
	if old != "" {
		_ = os.RemoveAll(old) // the old copy
	}
	return nil
}

func copySkillTree(src, dst string, allowExternal bool) error {
	return filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return fmt.Errorf("copy %s: %w", p, err)
		}
		if p == src {
			return nil
		}
		rel, err := filepath.Rel(src, p)
		if err != nil {
			return fmt.Errorf("copy %s: %w", p, err)
		}
		target := filepath.Join(dst, rel)
		fi, err := os.Lstat(p)
		if err != nil {
			return fmt.Errorf("copy %s: %w", p, err)
		}
		return copySkillEntry(src, p, target, fi, allowExternal)
	})
}

func copySkillEntry(src, p, target string, fi os.FileInfo, allowExternal bool) error {
	switch {
	case fi.Mode()&os.ModeSymlink != 0:
		return copySkillSymlink(src, p, target, allowExternal)
	case fi.IsDir():
		if err := os.MkdirAll(target, 0o700); err != nil {
			return fmt.Errorf("copy %s: %w", p, err)
		}
		return nil
	case fi.Mode().IsRegular():
		return copySkillFile(p, target, skillMode(fi.Mode()))
	default:
		return fmt.Errorf("copy %s: unsupported file type %v", p, fi.Mode().Type())
	}
}

func skillMode(mode os.FileMode) os.FileMode {
	if mode.Perm()&0o111 != 0 {
		return 0o700
	}
	return 0o600
}

func copySkillSymlink(src, p, target string, allowExternal bool) error {
	link, err := os.Readlink(p)
	if err != nil {
		return fmt.Errorf("copy %s: %w", p, err)
	}
	if err := checkLinkInside(src, p, link); err != nil {
		if !allowExternal {
			return err
		}
		return copyExternalSkillLink(p, target, link, err)
	}
	if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
		return fmt.Errorf("copy %s: %w", p, err)
	}
	if err := os.Symlink(link, target); err != nil {
		return fmt.Errorf("copy %s: %w", p, err)
	}
	return nil
}

func copyExternalSkillLink(p, target, link string, outside error) error {
	targetPath := link
	if !filepath.IsAbs(targetPath) {
		targetPath = filepath.Join(filepath.Dir(p), targetPath)
	}
	tfi, err := os.Stat(targetPath)
	if err != nil {
		return fmt.Errorf("copy %s: %w", p, err)
	}
	if !tfi.Mode().IsRegular() {
		return outside
	}
	if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
		return fmt.Errorf("copy %s: %w", p, err)
	}
	return copySkillFile(p, target, skillMode(tfi.Mode()))
}

func checkLinkInside(root, linkPath, target string) error {
	if filepath.IsAbs(target) {
		return fmt.Errorf("copy %s: link %s points outside the folder", linkPath, target)
	}
	resolved := filepath.Clean(filepath.Join(filepath.Dir(linkPath), target))
	rel, err := filepath.Rel(root, resolved)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return fmt.Errorf("copy %s: link %s points outside the folder", linkPath, target)
	}
	return nil
}

func copySkillFile(src, dst string, mode os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
		return fmt.Errorf("copy %s: %w", src, err)
	}
	in, err := os.Open(src)
	if err != nil {
		return fmt.Errorf("copy %s: %w", src, err)
	}
	defer in.Close() //nolint:errcheck // read only
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode)
	if err != nil {
		return fmt.Errorf("copy %s: %w", src, err)
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close() // the copy error wins
		return fmt.Errorf("copy %s: %w", src, err)
	}
	if err := out.Close(); err != nil {
		return fmt.Errorf("copy %s: %w", src, err)
	}
	return nil
}

// tarball name checks: the first part is the archive root.

func extractSkillTar(tr *tar.Reader, dst, dir string) error {
	want := strings.Trim(strings.ReplaceAll(dir, `\`, "/"), "/")
	var wantParts []string
	if want != "" {
		wantParts = strings.Split(want, "/")
	}
	var total int64
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("read the archive: %w", err)
		}
		if err := extractTarEntry(tr, hdr, dst, wantParts, &total); err != nil {
			return err
		}
	}
}

func extractTarEntry(tr *tar.Reader, hdr *tar.Header, dst string, wantParts []string, total *int64) error {
	cleanName, err := tarName(hdr.Name)
	if err != nil {
		return err
	}
	parts := strings.Split(cleanName, "/")
	if len(parts) < 2 {
		return nil
	}
	rest := parts[1:]
	if len(wantParts) > 0 {
		if len(rest) < len(wantParts) || !slices.Equal(rest[:len(wantParts)], wantParts) {
			return nil
		}
		rest = rest[len(wantParts):]
	}
	if len(rest) == 0 {
		return nil
	}
	rel := strings.Join(rest, "/")
	target := filepath.Join(dst, filepath.FromSlash(rel))
	switch hdr.Typeflag {
	case tar.TypeDir:
		if err := os.MkdirAll(target, 0o700); err != nil {
			return fmt.Errorf("extract %s: %w", rel, err)
		}
	case tar.TypeReg:
		if hdr.Size < 0 || *total+hdr.Size > maxSkillBytes {
			return fmt.Errorf("extract %s: more than 32 MiB", rel)
		}
		if err := extractTarFile(tr, target, hdr.Size, hdr.Mode); err != nil {
			return err
		}
		*total += hdr.Size
	case tar.TypeSymlink:
		return extractTarLink(rel, hdr.Linkname, target)
	default:
		return fmt.Errorf("extract %s: unsupported file type %q", rel, hdr.Typeflag)
	}
	return nil
}

func extractTarLink(rel, link, target string) error {
	if err := checkTarLink(rel, link); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
		return fmt.Errorf("extract %s: %w", rel, err)
	}
	if err := os.Symlink(link, target); err != nil {
		return fmt.Errorf("extract %s: %w", rel, err)
	}
	return nil
}

func tarName(name string) (string, error) {
	n := strings.ReplaceAll(name, `\`, "/")
	if strings.HasPrefix(n, "/") || (len(n) >= 2 && n[1] == ':') {
		return "", fmt.Errorf("%w: archive name %q is absolute", ErrInvalid, name)
	}
	parts := strings.Split(n, "/")
	var out []string
	for _, p := range parts {
		if p == ".." {
			return "", fmt.Errorf("%w: archive name %q holds a parent segment", ErrInvalid, name)
		}
		if p == "" || p == "." {
			continue
		}
		out = append(out, p)
	}
	return strings.Join(out, "/"), nil
}

func checkTarLink(rel, target string) error {
	if strings.HasPrefix(target, "/") || filepath.IsAbs(target) {
		return fmt.Errorf("%w: archive link %s points to %s", ErrInvalid, rel, target)
	}
	resolved := path.Clean(path.Join(path.Dir(rel), strings.ReplaceAll(target, `\`, "/")))
	if resolved == ".." || strings.HasPrefix(resolved, "../") {
		return fmt.Errorf("%w: archive link %s points outside the folder", ErrInvalid, rel)
	}
	return nil
}

func extractTarFile(tr *tar.Reader, target string, size, tarMode int64) error {
	if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
		return fmt.Errorf("extract %s: %w", target, err)
	}
	mode := os.FileMode(0o600)
	if tarMode&0o111 != 0 {
		mode = 0o700
	}
	f, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode)
	if err != nil {
		return fmt.Errorf("extract %s: %w", target, err)
	}
	if _, err := io.CopyN(f, tr, size); err != nil {
		_ = f.Close() // the copy error wins
		return fmt.Errorf("extract %s: %w", target, err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("extract %s: %w", target, err)
	}
	return nil
}
