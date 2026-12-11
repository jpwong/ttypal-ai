package app

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/url"

	"gitlab.gz.cvte.cn/lubo/system/ttypal/internal/api"
)

// RunWebURL implements `ttypal web-url`: print the browser console address of a
// running session.
//
// A desktop shell cannot guess the console port or its token, so it asks here
// instead of parsing the startup log. The address is stored in the discovery
// file while the session runs.
func RunWebURL(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("ttypal web-url", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var session string
	fs.StringVar(&session, "session", "", "session name")
	fs.StringVar(&session, "S", "", "session name (shorthand)")
	asJSON := fs.Bool("json", false, "print JSON instead of the URL")
	noToken := fs.Bool("no-token", false, "omit the token; the page will ask for it")
	if err := fs.Parse(args); err != nil {
		return 2
	}

	name, info, err := api.Locate(session)
	if err != nil {
		fmt.Fprintf(stderr, "ttypal web-url: %v\n", err)
		return 1
	}
	if info.Web == "" {
		fmt.Fprintf(stderr, "ttypal web-url: session %q has no browser console; start it with --web\n", name)
		return 1
	}
	if live, ok := api.LiveSession(name); ok {
		info = live
	} else {
		fmt.Fprintf(stderr, "ttypal web-url: session %q is not answering; check `ttypal ls`\n", name)
		return 1
	}

	withToken := info.Web
	if info.WebToken != "" && !*noToken {
		// Build the query instead of concatenating so a recorded address with
		// an existing query or no trailing slash still yields a valid URL.
		if u, err := url.Parse(info.Web); err == nil {
			q := u.Query()
			q.Set("token", info.WebToken)
			u.RawQuery = q.Encode()
			withToken = u.String()
		}
	}

	if *asJSON {
		out := map[string]any{
			"session": name,
			"url":     info.Web,
		}
		if info.WebToken != "" && !*noToken {
			out["token"] = info.WebToken
		}
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(out)
		return 0
	}
	fmt.Fprintln(stdout, withToken)
	return 0
}
