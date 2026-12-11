//go:build windows

package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

// exposeOnPath appends the managed directory to the user's PATH. Symlinks need
// either administrator rights or Developer Mode, and a plain directory on PATH
// is what a Windows user expects anyway.
func exposeOnPath(dir string, names []string) pathResult {
	if dir == "" {
		return pathResult{Warnings: []string{"cannot resolve %LOCALAPPDATA%, so ttypal was not added to PATH"}}
	}
	key, err := registry.OpenKey(registry.CURRENT_USER, `Environment`, registry.QUERY_VALUE|registry.SET_VALUE)
	if err != nil {
		return pathResult{Warnings: []string{fmt.Sprintf("cannot open HKCU\\Environment: %v", err)}}
	}
	defer key.Close()

	current, kind, err := key.GetStringValue("Path")
	if err != nil && err != registry.ErrNotExist {
		return pathResult{Warnings: []string{fmt.Sprintf("cannot read the user PATH: %v", err)}}
	}
	for _, part := range filepath.SplitList(current) {
		if part != "" && samePath(part, dir) {
			return pathResult{}
		}
	}
	updated := current
	if updated != "" && !strings.HasSuffix(updated, ";") {
		updated += ";"
	}
	updated += dir
	if kind == registry.EXPAND_SZ {
		err = key.SetExpandStringValue("Path", updated)
	} else {
		err = key.SetStringValue("Path", updated)
	}
	if err != nil {
		return pathResult{Warnings: []string{fmt.Sprintf("cannot update the user PATH: %v", err)}}
	}
	broadcastEnvironmentChange()
	// New terminals started from this process should see the directory now.
	path := os.Getenv("PATH")
	if path != "" {
		path += string(os.PathListSeparator)
	}
	os.Setenv("PATH", path+dir)
	return pathResult{}
}

// broadcastEnvironmentChange tells Explorer that the user environment changed,
// so terminals opened from the Start menu inherit the new PATH without a
// sign-out.
func broadcastEnvironmentChange() {
	const (
		hwndBroadcast   = 0xffff
		wmSettingChange = 0x001a
		smtoAbortIfHung = 0x0002
		timeoutMS       = 5000
	)
	user32 := windows.NewLazySystemDLL("user32.dll")
	sendMessageTimeout := user32.NewProc("SendMessageTimeoutW")
	name, err := windows.UTF16PtrFromString("Environment")
	if err != nil {
		return
	}
	var result uintptr
	_, _, _ = sendMessageTimeout.Call(
		hwndBroadcast,
		wmSettingChange,
		0,
		uintptr(unsafe.Pointer(name)),
		smtoAbortIfHung,
		timeoutMS,
		uintptr(unsafe.Pointer(&result)),
	)
}
