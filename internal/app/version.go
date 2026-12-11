package app

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"runtime"

	"gitlab.gz.cvte.cn/lubo/system/ttypal/internal/protocol"
	"gitlab.gz.cvte.cn/lubo/system/ttypal/internal/version"
)

// Capabilities lists the machine-readable interfaces this build provides.
//
// Capabilities are additive: a consumer checks for the ones it needs and
// ignores the rest, so adding a value never breaks an older shell. Add a string
// here only when the interface is documented in docs/manual.md and covered by a
// test.
var Capabilities = []string{
	"ls-json",          // ttypal ls --json
	"ports-json",       // ttypal ports --json
	"defaults-json",    // ttypal defaults --json
	"connections-json", // ttypal connections --json
	"endpoints-json",   // ttypal endpoints --json
	"pair-json",        // ttypal pair --json
	"web",              // ttypal client/attach --web
	"web-ready-fd",     // --web-ready-fd N
	"web-url",          // ttypal web-url
	"web-write",        // --web-write (keyboard input + single-writer lease)
	"web-dir",          // ttypal web (session directory)
	"skill-install",    // ttypal skill status|install|uninstall --json
}

// RunVersion implements `ttypal version`.
func RunVersion(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("ttypal version", flag.ContinueOnError)
	fs.SetOutput(stderr)
	asJSON := fs.Bool("json", false, "print version information as JSON")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if !*asJSON {
		fmt.Fprintf(stdout, "ttypal %s (protocol %d)\n", version.Version, protocol.Version)
		return 0
	}
	enc := json.NewEncoder(stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(map[string]any{
		"version":      version.Version,
		"protocol":     protocol.Version,
		"go":           runtime.Version(),
		"capabilities": Capabilities,
	})
	return 0
}
