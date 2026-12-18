//go:build windows

package harness

import (
	"errors"
	"fmt"
	"os"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

// registryStore is one key under HKEY_CURRENT_USER.
type registryStore struct{ subkey string }

// NewRegistryUserPath gives the UserPath of HKCU\Environment, which
// broadcasts WM_SETTINGCHANGE after each change.
func NewRegistryUserPath(backups string) *UserPath {
	return NewUserPath(registryStore{subkey: "Environment"}, os.Getenv, broadcastSettingChange, backups, time.Now)
}

func (r registryStore) Value(name string) (string, uint32, bool, error) {
	k, err := registry.OpenKey(registry.CURRENT_USER, r.subkey, registry.QUERY_VALUE)
	if err != nil {
		return "", 0, false, fmt.Errorf("open HKCU\\%s: %w", r.subkey, err)
	}
	defer k.Close()
	val, kind, err := k.GetStringValue(name)
	if errors.Is(err, registry.ErrNotExist) {
		return "", 0, false, nil
	}
	if err != nil {
		return "", 0, false, fmt.Errorf("read HKCU\\%s\\%s: %w", r.subkey, name, err)
	}
	return val, kind, true, nil
}

func (r registryStore) SetValue(name, val string, kind uint32) error {
	k, _, err := registry.CreateKey(registry.CURRENT_USER, r.subkey, registry.SET_VALUE)
	if err != nil {
		return fmt.Errorf("open HKCU\\%s: %w", r.subkey, err)
	}
	defer k.Close()
	if kind == registry.SZ {
		err = k.SetStringValue(name, val)
	} else {
		err = k.SetExpandStringValue(name, val)
	}
	if err != nil {
		return fmt.Errorf("write HKCU\\%s\\%s: %w", r.subkey, name, err)
	}
	return nil
}

func (r registryStore) DeleteValue(name string) error {
	k, err := registry.OpenKey(registry.CURRENT_USER, r.subkey, registry.SET_VALUE)
	if err != nil {
		return fmt.Errorf("open HKCU\\%s: %w", r.subkey, err)
	}
	defer k.Close()
	if err := k.DeleteValue(name); err != nil && !errors.Is(err, registry.ErrNotExist) {
		return fmt.Errorf("delete HKCU\\%s\\%s: %w", r.subkey, name, err)
	}
	return nil
}

// broadcastSettingChange tells the running programs that the environment
// changed. A program that does not answer in 5 s is no error.
func broadcastSettingChange() error {
	const (
		hwndBroadcast    = 0xffff
		wmSettingChange  = 0x001A
		smtoAbortIfHung  = 0x0002
		broadcastTimeout = 5000
	)
	env, err := windows.UTF16PtrFromString("Environment")
	if err != nil {
		return err
	}
	var result uintptr
	r, _, callErr := windows.NewLazySystemDLL("user32.dll").NewProc("SendMessageTimeoutW").Call(
		hwndBroadcast, wmSettingChange, 0, uintptr(unsafe.Pointer(env)), smtoAbortIfHung, broadcastTimeout, uintptr(unsafe.Pointer(&result)))
	if r == 0 && !errors.Is(callErr, windows.ERROR_TIMEOUT) && !errors.Is(callErr, windows.Errno(0)) {
		return fmt.Errorf("SendMessageTimeout: %w", callErr)
	}
	return nil
}
