//go:build windows

package installer

import (
	"errors"
	"fmt"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

const environmentKey = `Environment`

// broadcastEnvironmentChange tells Explorer and other top-level windows to
// reload the environment so that new terminals see the updated PATH. Failure
// only delays the change until the next logon, so it is ignored.
func broadcastEnvironmentChange() {
	const (
		hwndBroadcast   = 0xffff
		wmSettingChange = 0x001a
		smtoAbortIfHung = 0x0002
		timeoutMillis   = 5000
	)
	param, err := windows.UTF16PtrFromString(environmentKey)
	if err != nil {
		return
	}
	proc := windows.NewLazySystemDLL("user32.dll").NewProc("SendMessageTimeoutW")
	var result uintptr
	_, _, _ = proc.Call(hwndBroadcast, wmSettingChange, 0, uintptr(unsafe.Pointer(param)),
		smtoAbortIfHung, timeoutMillis, uintptr(unsafe.Pointer(&result)))
}

// registryPathEditor edits the Path value of HKEY_CURRENT_USER\Environment.
type registryPathEditor struct{}

func (registryPathEditor) UserPath() (string, error) {
	k, err := registry.OpenKey(registry.CURRENT_USER, environmentKey, registry.QUERY_VALUE)
	if err != nil {
		return "", fmt.Errorf("open HKCU\\%s: %w", environmentKey, err)
	}
	defer k.Close()

	v, _, err := k.GetStringValue("Path")
	if errors.Is(err, registry.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("read HKCU\\%s\\Path: %w", environmentKey, err)
	}
	return v, nil
}

func (registryPathEditor) SetUserPath(value string) error {
	k, err := registry.OpenKey(registry.CURRENT_USER, environmentKey, registry.SET_VALUE)
	if err != nil {
		return fmt.Errorf("open HKCU\\%s: %w", environmentKey, err)
	}
	defer k.Close()

	// REG_EXPAND_SZ keeps entries such as %USERPROFILE%\bin working.
	if err := k.SetExpandStringValue("Path", value); err != nil {
		return fmt.Errorf("write HKCU\\%s\\Path: %w", environmentKey, err)
	}
	broadcastEnvironmentChange()
	return nil
}

// SystemPathEditor returns an editor for the persistent user PATH stored in
// HKEY_CURRENT_USER\Environment.
func SystemPathEditor() PathEditor {
	return registryPathEditor{}
}
