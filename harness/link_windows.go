//go:build windows

package harness

import (
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"unicode/utf16"
	"unsafe"

	"golang.org/x/sys/windows"
)

const reparseTagMountPoint = 0xA0000003

// makeLink makes a symlink, or a directory junction when the user has no
// right to make a symlink. A file system with no junctions gives errNoLink.
func makeLink(target, link string) error {
	err := os.Symlink(target, link)
	if err == nil {
		return nil
	}
	if !errors.Is(err, windows.ERROR_PRIVILEGE_NOT_HELD) {
		return err
	}
	return makeJunction(target, link)
}

// linkTarget gives the target of a symlink or a junction.
func linkTarget(link string) (string, bool) {
	t, err := os.Readlink(link)
	if err != nil {
		return "", false
	}
	t = strings.TrimPrefix(t, `\\?\`)
	t = strings.TrimPrefix(t, `\??\`)
	if !filepath.IsAbs(t) {
		t = filepath.Join(filepath.Dir(link), t)
	}
	return filepath.Clean(t), true
}

// makeJunction makes a directory junction at link that points to target.
func makeJunction(target, link string) error {
	if err := os.Mkdir(link, 0o700); err != nil {
		return err
	}
	target = filepath.Clean(target)
	sub := `\??\` + target
	subU := utf16.Encode([]rune(sub))
	subU = append(subU, 0)
	printU := utf16.Encode([]rune(target))
	printU = append(printU, 0)

	const header = 8
	const mount = 8
	pathBytes := (len(subU) + len(printU)) * 2
	buf := make([]byte, header+mount+pathBytes)
	binary.LittleEndian.PutUint32(buf[0:4], reparseTagMountPoint)
	binary.LittleEndian.PutUint16(buf[4:6], uint16(mount+pathBytes))
	binary.LittleEndian.PutUint16(buf[6:8], 0)
	binary.LittleEndian.PutUint16(buf[8:10], 0)
	binary.LittleEndian.PutUint16(buf[10:12], uint16(len(subU)*2))
	binary.LittleEndian.PutUint16(buf[12:14], uint16(len(subU)*2))
	binary.LittleEndian.PutUint16(buf[14:16], uint16(len(printU)*2))
	off := 16
	for _, v := range subU {
		binary.LittleEndian.PutUint16(buf[off:off+2], v)
		off += 2
	}
	for _, v := range printU {
		binary.LittleEndian.PutUint16(buf[off:off+2], v)
		off += 2
	}

	p, err := windows.UTF16PtrFromString(link)
	if err != nil {
		return err
	}
	h, err := windows.CreateFile(p, windows.GENERIC_WRITE, 0, nil, windows.OPEN_EXISTING,
		windows.FILE_FLAG_BACKUP_SEMANTICS|windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return junctionError(err)
	}
	defer windows.CloseHandle(h) //nolint:errcheck // close error is not the write error
	var ret uint32
	err = windows.DeviceIoControl(h, windows.FSCTL_SET_REPARSE_POINT,
		&buf[0], uint32(len(buf)), nil, 0, &ret, nil)
	if err != nil {
		return junctionError(err)
	}
	return nil
}

func junctionError(err error) error {
	if errors.Is(err, windows.ERROR_INVALID_FUNCTION) || errors.Is(err, windows.ERROR_NOT_SUPPORTED) ||
		errors.Is(err, syscall.Errno(50)) {
		return fmt.Errorf("%w: %v", errNoLink, err)
	}
	return err
}

var _ = unsafe.Sizeof(0)
