package mise

import (
	"archive/zip"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"
)

// ErrNoProgram tells that a release archive has no mise.exe.
var ErrNoProgram = errors.New("mise: the release archive has no mise.exe")

// zip is true for a release that is a zip archive with mise.exe in it.
func (p pin) zip() bool { return strings.HasSuffix(p.Asset, ".zip") }

// program gives the mise program of the pin in the cache.
func (p pin) program(cacheDir string) string {
	name := "mise"
	if p.zip() {
		name = "mise.exe"
	}
	return filepath.Join(cacheDir, "mise", Version, name)
}

// stamp keeps the sha256 of the zip and of the mise.exe from it, because
// the cache keeps the program only.
func (p pin) stamp(cacheDir string) string { return p.program(cacheDir) + ".sha256" }

// cached is true when the program in the cache comes from the pin.
func (p pin) cached(cacheDir string) bool {
	sum, err := fileSHA256(p.program(cacheDir))
	if err != nil {
		return false
	}
	if !p.zip() {
		return sum == p.SHA256
	}
	data, err := os.ReadFile(p.stamp(cacheDir))
	if err != nil {
		return false
	}
	return strings.Join(strings.Fields(string(data)), " ") == p.SHA256+" "+sum
}

// unpack writes the mise.exe of archive to program, then the stamp.
func (p pin) unpack(archive, program string) error {
	r, err := zip.OpenReader(archive)
	if err != nil {
		return fmt.Errorf("open %s: %w", archive, err)
	}
	defer r.Close()
	for _, f := range r.File {
		if f.FileInfo().IsDir() || !strings.EqualFold(path.Base(f.Name), "mise.exe") {
			continue
		}
		rc, err := f.Open()
		if err != nil {
			return fmt.Errorf("open %s in %s: %w", f.Name, archive, err)
		}
		data, err := io.ReadAll(rc)
		_ = rc.Close() // the read error wins
		if err != nil {
			return fmt.Errorf("read %s in %s: %w", f.Name, archive, err)
		}
		if err := writeFile(program, data, 0o755); err != nil {
			return err
		}
		sum, err := fileSHA256(program)
		if err != nil {
			return fmt.Errorf("read %s: %w", program, err)
		}
		return writeFile(program+".sha256", []byte(p.SHA256+" "+sum+"\n"), 0o600)
	}
	return fmt.Errorf("%w: %s", ErrNoProgram, filepath.Base(archive))
}
