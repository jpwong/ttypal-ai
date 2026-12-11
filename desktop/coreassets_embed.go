//go:build embedcore

package main

import "embed"

// coreAssets carries the core and launcher binaries built for the same target
// as the shell. scripts/build-desktop.sh fills desktop/assets before this tag
// is used; a normal `go build` does not include it.
//
//go:embed assets/ttypal assets/ttypal-launcher
var coreAssets embed.FS

// corePayload is one binary embedded into the shell.
type corePayload struct {
	name string
}

var embeddedPayloads = []corePayload{
	{name: "ttypal"},
	{name: "ttypal-launcher"},
}

func readEmbeddedPayload(payload corePayload) ([]byte, error) {
	return coreAssets.ReadFile("assets/" + payload.name)
}
