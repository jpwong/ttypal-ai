package app

import (
	"fmt"
	"io"
)

// RunRelay implements `ttypal relay`. The relay is Linux-only for now.
func RunRelay(args []string, stdout, stderr io.Writer) int {
	_ = args
	_ = stdout
	fmt.Fprintln(stderr, "ttypal relay: not implemented yet (P1)")
	return 1
}
