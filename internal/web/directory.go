package web

import (
	"context"
	"errors"
	"fmt"
	"html/template"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// DefaultDirectoryAddr is the session directory's listen address. It sits one
// port below the default console so the two do not collide.
const DefaultDirectoryAddr = "127.0.0.1:7680"

// DirEntry is one live session on the directory page. The console address and
// token come from the session's discovery file, the same data `web-url` uses.
type DirEntry struct {
	Name    string
	Port    string
	Baud    int
	Started string
	// Web is the console root recorded at startup, without its token.
	Web string
	// WebToken is the token the console expects. The directory hands it to the
	// browser in the link, so whoever can read the directory can open a
	// console; treat the directory token as a master key.
	WebToken string
	RX       uint64
	// Reachable reports whether the console answered its status endpoint.
	Reachable bool
	// Writable reports whether that console accepts keyboard input. It is only
	// meaningful when Reachable is true.
	Writable bool
}

// DirectoryOptions configures the session directory.
type DirectoryOptions struct {
	// Token is the shared secret. Empty generates a random one.
	Token string
	// List returns the live sessions, already sorted. It is called on every
	// request, so the page always reflects the current state.
	List func() ([]DirEntry, error)
	// Logger receives startup diagnostics.
	Logger *slog.Logger
}

// Directory is one HTTP listener serving the session list. It does not proxy
// console traffic: each link points at the console's own origin.
type Directory struct {
	opts   DirectoryOptions
	logger *slog.Logger
	token  string

	http *http.Server
	addr string
	url  string
	gate *gate
}

// NewDirectory builds a directory server. Call Start to bind it.
func NewDirectory(opts DirectoryOptions) *Directory {
	if opts.Logger == nil {
		opts.Logger = slog.Default()
	}
	if opts.Token == "" {
		opts.Token = newToken()
	}
	return &Directory{
		opts:   opts,
		logger: opts.Logger,
		token:  opts.Token,
	}
}

// URL returns the directory root.
func (d *Directory) URL() string { return d.url }

// URLWithToken returns the root with the token, ready to paste into a browser.
func (d *Directory) URLWithToken() string { return d.url + "?token=" + url.QueryEscape(d.token) }

// Token returns the shared secret.
func (d *Directory) Token() string { return d.token }

// Addr returns the bound address, e.g. 127.0.0.1:7680.
func (d *Directory) Addr() string { return d.addr }

// Start binds addr and serves until Close is called. Like the console, a
// host-less address is downgraded to loopback: binding every interface has to
// be asked for explicitly.
func (d *Directory) Start(addr string) error {
	switch strings.TrimSpace(addr) {
	case "", "on":
		addr = DefaultDirectoryAddr
	}
	addr, err := NormalizeAddr(addr)
	if err != nil {
		return err
	}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return fmt.Errorf("web: listen %s: %w", addr, err)
	}

	d.addr = ln.Addr().String()
	host, port, err := net.SplitHostPort(d.addr)
	if err != nil {
		_ = ln.Close()
		return fmt.Errorf("web: listen address %q: %w", d.addr, err)
	}
	d.gate = newGate(host, port, d.token)
	displayHost := host
	if d.gate.wildcard {
		displayHost = "127.0.0.1"
	}
	d.url = "http://" + net.JoinHostPort(displayHost, port) + "/"

	d.http = &http.Server{
		Handler:           d.handler(),
		ReadHeaderTimeout: 10 * time.Second,
		MaxHeaderBytes:    16 << 10,
	}
	go func() {
		if err := d.http.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			d.logger.Warn("web directory stopped", "err", err)
		}
	}()

	if d.gate.wildcard {
		d.logger.Warn("web directory listens on every interface; the token is the only protection",
			"addr", d.addr)
	}
	d.logger.Info("web directory ready", "url", d.URLWithToken())
	return nil
}

// Close stops the listener.
func (d *Directory) Close() error {
	if d.http == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	_ = d.http.Shutdown(ctx)
	return d.http.Close()
}

func (d *Directory) handler() http.Handler {
	mux := http.NewServeMux()
	// The page redirects so the token leaves the address bar; the cookie is
	// scoped to this port and does not clash with the consoles.
	mux.HandleFunc("/", d.gate.auth(d.handleList, true))
	return d.gate.guard(mux)
}

// dirRow is a DirEntry prepared for the template.
type dirRow struct {
	DirEntry
	// URL is the console address including its token, or empty when this
	// session has no console.
	URL       string
	Mode      string
	ModeClass string
}

func (d *Directory) handleList(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		http.NotFound(w, r)
		return
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "read-only directory", http.StatusMethodNotAllowed)
		return
	}

	rows := []dirRow{}
	pageErr := ""
	if d.opts.List != nil {
		entries, err := d.opts.List()
		if err != nil {
			pageErr = err.Error()
		}
		for _, e := range entries {
			rows = append(rows, newDirRow(e))
		}
	}

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	status := http.StatusOK
	if pageErr != "" {
		status = http.StatusInternalServerError
	}
	w.WriteHeader(status)
	data := struct {
		Rows  []dirRow
		Error string
	}{Rows: rows, Error: pageErr}
	if err := dirTemplate.Execute(w, data); err != nil {
		d.logger.Warn("web directory render failed", "err", err)
	}
}

func newDirRow(e DirEntry) dirRow {
	row := dirRow{DirEntry: e, Mode: "no console", ModeClass: "none"}
	switch {
	case e.Web == "":
	case !e.Reachable:
		row.Mode, row.ModeClass = "unreachable", "none"
	case e.Writable:
		row.Mode, row.ModeClass = "WRITE", "write"
	default:
		row.Mode, row.ModeClass = "READ-ONLY", "readonly"
	}
	if e.Web != "" {
		row.URL = consoleURL(e.Web, e.WebToken)
	}
	return row
}

// consoleURL adds the console token to a recorded address without assuming a
// trailing slash or an empty query.
func consoleURL(base, token string) string {
	u, err := url.Parse(base)
	if err != nil {
		return base
	}
	if token != "" {
		q := u.Query()
		q.Set("token", token)
		u.RawQuery = q.Encode()
	}
	return u.String()
}

var dirTemplate = template.Must(template.New("directory").Parse(`<!doctype html>
<html lang="en"><head><meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1">
<title>ttypal sessions</title>
<style>
  color-scheme: dark;
  body { background:#0b0f14; color:#c8d2dc; margin:0; padding:24px;
         font:13px/1.5 ui-monospace,SFMono-Regular,Menlo,Consolas,monospace; }
  main { max-width: 72rem; margin: 0 auto; }
  header { display:flex; align-items:baseline; gap:14px; flex-wrap:wrap; margin-bottom:14px; }
  h1 { font-size:1rem; letter-spacing:.08em; text-transform:uppercase; color:#8b98a5; margin:0; }
  .count { color:#3fb950; }
  .refresh { margin-left:auto; }
  a { color:#58a6ff; text-decoration:none; }
  a:hover { text-decoration:underline; }
  table { border-collapse:collapse; width:100%; }
  th { text-align:left; font-weight:500; color:#8b98a5; border-bottom:1px solid #1d2733;
       padding:6px 10px; white-space:nowrap; }
  td { border-bottom:1px solid #151d26; padding:7px 10px; white-space:nowrap; }
  tr:hover td { background:#0e141b; }
  .name { color:#e6edf3; font-weight:600; }
  .dim { color:#5a6b7d; }
  .mode { font-size:11px; letter-spacing:.05em; border:1px solid #2a3644; border-radius:4px; padding:0 6px; }
  .mode.write { color:#3fb950; border-color:#1f4d2a; background:#0d2818; }
  .mode.readonly { color:#d29922; border-color:#3d2f12; background:#1c1608; }
  .mode.none { color:#f85149; border-color:#4d1f1f; background:#280d0d; }
  .hint { color:#5a6b7d; }
  .error { color:#f85149; }
  .empty { color:#8b98a5; }
  .workflow { margin-top:18px; color:#5a6b7d; }
  code { color:#8b98a5; }
</style></head>
<body><main>
<header>
  <h1>ttypal sessions</h1>
  <span class="count">{{len .Rows}} live</span>
  <span class="refresh"><a href="/">refresh</a></span>
</header>
{{if .Error}}<p class="error">listing sessions: {{.Error}}</p>{{end}}
{{if .Rows}}
<table>
  <thead><tr>
    <th>session</th><th>port</th><th>baud</th><th>rx</th><th>console</th><th>started</th><th></th>
  </tr></thead>
  <tbody>
  {{range .Rows}}<tr>
    <td class="name">{{.Name}}</td>
    <td>{{.Port}}</td>
    <td>{{.Baud}}</td>
    <td>{{.RX}}</td>
    <td>{{if .Web}}<span class="mode {{.ModeClass}}">{{.Mode}}</span>{{else}}<span class="mode none">no console</span>{{end}}</td>
    <td class="dim">{{.Started}}</td>
    <td>{{if .URL}}<a href="{{.URL}}">open console</a>{{else}}<span class="hint">start it with --web</span>{{end}}</td>
  </tr>{{end}}
  </tbody>
</table>
{{else}}<p class="empty">No live ttypal sessions. Start one with
<code>ttypal client --port /dev/ttyUSB0 --web 127.0.0.1:7681</code>.</p>{{end}}
<p class="workflow">A console marked WRITE accepts keyboard input; the directory
links to it directly and never proxies serial traffic.</p>
</main></body></html>`))
