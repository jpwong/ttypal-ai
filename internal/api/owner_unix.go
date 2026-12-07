//go:build !windows

package api

import (
	"os"
	"syscall"
)

// ownedByCurrentUser reports whether the file belongs to this process' user.
// Session files live in /tmp, so another user's file must never be trusted.
func ownedByCurrentUser(fi os.FileInfo) bool {
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return true
	}
	uid := os.Getuid()
	if uid < 0 {
		return true
	}
	return st.Uid == uint32(uid)
}
