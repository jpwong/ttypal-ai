package app

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
)

// defaultsResponse exposes the runtime defaults a GUI shell would otherwise
// have to duplicate. Paths are absolute when the platform gives us a home or
// state directory.
type defaultsResponse struct {
	LogDir string `json:"log_dir"`
}

// RunDefaults implements `ttypal defaults`: print the defaults used when a flag
// is left empty.
func RunDefaults(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("ttypal defaults", flag.ContinueOnError)
	fs.SetOutput(stderr)
	asJSON := fs.Bool("json", false, "print the defaults as JSON")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	res := defaultsResponse{LogDir: defaultLogDir()}
	if !*asJSON {
		fmt.Fprintln(stdout, res.LogDir)
		return 0
	}
	enc := json.NewEncoder(stdout)
	enc.SetIndent("", "  ")
	if err := enc.Encode(res); err != nil {
		fmt.Fprintf(stderr, "ttypal defaults: %v\n", err)
		return 1
	}
	return 0
}
