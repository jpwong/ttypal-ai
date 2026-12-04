package app

import (
	"fmt"
	"io"
)

// RunClient implements `ttypal client`.
func RunClient(args []string, stdout, stderr io.Writer) int {
	_ = args
	_ = stdout
	fmt.Fprintln(stderr, "ttypal client: not implemented yet (P2)")
	return 1
}
