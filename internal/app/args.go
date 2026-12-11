package app

import (
	"flag"
	"strings"
)

// reorderArgs moves positional arguments after flags. Go's flag package stops
// at the first non-flag token, but ttypal accepts a profile or a canonical
// platform/endpoint before or after the flags.
//
// Whether a flag consumes the next token is read from fs, so boolean flags such
// as --web-write never swallow the flag that follows them (for example
// `--web-write --log-dir /path` must keep /path as the log directory).
func reorderArgs(args []string, fs *flag.FlagSet) []string {
	valueFlag := make(map[string]bool)
	fs.VisitAll(func(f *flag.Flag) {
		if bf, ok := f.Value.(interface{ IsBoolFlag() bool }); ok && bf.IsBoolFlag() {
			return
		}
		valueFlag["-"+f.Name] = true
	})

	var flags, positional []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			positional = append(positional, args[i+1:]...)
			break
		}
		if a == "-" || !strings.HasPrefix(a, "-") {
			positional = append(positional, a)
			continue
		}
		flags = append(flags, a)
		if strings.Contains(a, "=") {
			continue
		}
		name := a
		if strings.HasPrefix(a, "--") {
			name = a[1:]
		}
		if valueFlag[name] && i+1 < len(args) {
			flags = append(flags, args[i+1])
			i++
		}
	}
	return append(flags, positional...)
}
