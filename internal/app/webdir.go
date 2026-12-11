package app

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"time"

	"gitlab.gz.cvte.cn/lubo/system/ttypal/internal/api"
	"gitlab.gz.cvte.cn/lubo/system/ttypal/internal/sessions"
	"gitlab.gz.cvte.cn/lubo/system/ttypal/internal/web"
)

// RunWebDirectory implements `ttypal web`: a directory page for every live
// session that has a browser console.
//
// The page is a plain link list. Each link points at the console's own port, so
// serial traffic and WebSocket clients keep talking to the process that owns
// the device; the directory never proxies them.
func RunWebDirectory(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("ttypal web", flag.ContinueOnError)
	fs.SetOutput(stderr)
	listen := fs.String("listen", web.DefaultDirectoryAddr, "listen address for the session directory")
	token := fs.String("token", "", "fixed directory token (default: random per run)")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(stderr, "ttypal web: unexpected argument %q\n", fs.Arg(0))
		return 2
	}

	logger := newLogger("info", stderr)
	dir := web.NewDirectory(web.DirectoryOptions{
		Token:  *token,
		Logger: logger,
		List:   listConsoleSessions,
	})
	if err := dir.Start(*listen); err != nil {
		fmt.Fprintf(stderr, "ttypal web: %v\n", err)
		return 1
	}
	defer dir.Close()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	<-ctx.Done()
	return 0
}

// listConsoleSessions builds directory rows from the same discovery records
// `ttypal ls` uses. The token stays out of `ls --json`; it is read here and
// embedded in the links, so the directory token is a master key over the
// consoles it lists.
func listConsoleSessions() ([]web.DirEntry, error) {
	rows, err := sessions.List(400 * time.Millisecond)
	if err != nil {
		return nil, err
	}
	out := make([]web.DirEntry, 0, len(rows))
	for _, r := range rows {
		if !r.Live {
			continue
		}
		e := web.DirEntry{
			Name:    r.Name,
			Port:    r.Port,
			Baud:    r.Baud,
			Started: displayStarted(r.Started),
			RX:      r.RX,
		}
		if info, ok := api.LoadSession(r.Name); ok {
			e.Web, e.WebToken = info.Web, info.WebToken
		}
		out = append(out, e)
	}

	// Probe consoles in parallel: the page should wait for one timeout, not one
	// per unreachable console.
	var wg sync.WaitGroup
	for i := range out {
		if out[i].Web == "" {
			continue
		}
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			out[i].Reachable, out[i].Writable = probeConsole(out[i].Web, out[i].WebToken)
		}(i)
	}
	wg.Wait()
	return out, nil
}

// probeConsole asks a console for its mode, so the directory can label it
// READ-ONLY or WRITE without opening a WebSocket. A console that does not
// answer is still listed and linked; the page may have just restarted.
func probeConsole(base, token string) (reachable, writable bool) {
	u, err := url.Parse(base)
	if err != nil {
		return false, false
	}
	u.Path = strings.TrimSuffix(u.Path, "/") + "/api/status"
	q := url.Values{}
	if token != "" {
		q.Set("token", token)
	}
	u.RawQuery = q.Encode()

	client := &http.Client{Timeout: time.Second}
	resp, err := client.Get(u.String())
	if err != nil {
		return false, false
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return false, false
	}
	var st struct {
		ReadOnly bool `json:"read_only"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&st); err != nil {
		return false, false
	}
	return true, !st.ReadOnly
}
