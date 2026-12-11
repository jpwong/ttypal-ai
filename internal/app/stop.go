package app

import (
	"flag"
	"fmt"
	"io"
	"time"

	"gitlab.gz.cvte.cn/lubo/system/ttypal/internal/api"
	"gitlab.gz.cvte.cn/lubo/system/ttypal/internal/sessions"
)

// RunStop implements `ttypal stop`: ask a session (foreground or headless) to
// shut down and wait for it to disappear.
func RunStop(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("ttypal stop", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var (
		session = fs.String("session", "", "session name")
		timeout = fs.Duration("timeout", 10*time.Second, "how long to wait for the session to exit")
	)
	fs.StringVar(session, "S", "", "session name (shorthand)")
	if err := fs.Parse(args); err != nil {
		return 2
	}

	name, info, err := api.Locate(*session)
	if err != nil {
		fmt.Fprintf(stderr, "ttypal stop: %v\n", err)
		return 1
	}
	if err := sessions.Stop(name, info.PID, *timeout); err != nil {
		fmt.Fprintf(stderr, "ttypal stop: %v\n", err)
		return 1
	}
	fmt.Fprintf(stdout, "stopped session=%s pid=%d\n", name, info.PID)
	return 0
}
