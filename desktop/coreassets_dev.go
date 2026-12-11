//go:build !embedcore

package main

import "errors"

// corePayload is one binary embedded into the shell.
type corePayload struct {
	name string
}

// Development builds keep the core next to the shell (make -C desktop build)
// or behind TTYPAL_BIN, so there is nothing to extract.
var embeddedPayloads []corePayload

func readEmbeddedPayload(corePayload) ([]byte, error) {
	return nil, errors.New("this build does not embed the ttypal core")
}
