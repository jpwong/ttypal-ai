//go:build windows

package api

import "os"

// ownedByCurrentUser cannot be checked cheaply on Windows; the endpoint is
// still validated and the TCP listener requires a token.
func ownedByCurrentUser(os.FileInfo) bool { return true }
