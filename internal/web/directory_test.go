package web

import (
	"html"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

func startDirectory(t *testing.T, list func() ([]DirEntry, error)) *Directory {
	t.Helper()
	dir := NewDirectory(DirectoryOptions{
		Token:  "dir-token",
		List:   list,
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	if err := dir.Start("127.0.0.1:0"); err != nil {
		t.Fatalf("start directory: %v", err)
	}
	t.Cleanup(func() { _ = dir.Close() })
	return dir
}

func dirGet(t *testing.T, dir *Directory, path string, hdr map[string]string) *http.Response {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, dir.URL()+strings.TrimPrefix(path, "/"), nil)
	if err != nil {
		t.Fatal(err)
	}
	for k, v := range hdr {
		if k == "Host" {
			req.Host = v
			continue
		}
		req.Header.Set(k, v)
	}
	resp, err := testClient.Do(req)
	if err != nil {
		t.Fatalf("get %s: %v", path, err)
	}
	t.Cleanup(func() { _ = resp.Body.Close() })
	return resp
}

func sampleEntries() ([]DirEntry, error) {
	return []DirEntry{
		{Name: "board", Port: "/dev/ttyUSB0", Baud: 115200, RX: 42,
			Web: "http://127.0.0.1:7681/", WebToken: "wt ok&1",
			Reachable: true, Writable: true},
		{Name: "lab", Port: "/dev/ttyUSB1", Baud: 921600,
			Web: "http://127.0.0.1:7682/", WebToken: "ro-token",
			Reachable: true, Writable: false},
		{Name: "serial-only", Port: "/dev/ttyUSB2", Baud: 1500000},
		{Name: "ghost", Web: "http://127.0.0.1:7683/", WebToken: "gone"},
	}, nil
}

func TestDirectoryRequiresTokenAndSetsCookie(t *testing.T) {
	dir := startDirectory(t, sampleEntries)

	resp := dirGet(t, dir, "/", nil)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("directory without token = %d, want 401", resp.StatusCode)
	}
	body, _ := io.ReadAll(resp.Body)
	if !strings.Contains(string(body), "requires the session token") {
		t.Fatal("401 page does not ask for a token")
	}

	resp = dirGet(t, dir, "/?token=wrong", nil)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("directory with a wrong token = %d, want 401", resp.StatusCode)
	}

	resp = dirGet(t, dir, "/?token=dir-token", nil)
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("directory with token = %d, want 303", resp.StatusCode)
	}
	if loc := resp.Header.Get("Location"); loc != "/" {
		t.Fatalf("redirect = %q, want /", loc)
	}
	var cookie *http.Cookie
	for _, c := range resp.Cookies() {
		if c.Name == dir.gate.cookie {
			cookie = c
		}
	}
	if cookie == nil {
		t.Fatal("no directory cookie set")
	}
	if !cookie.HttpOnly || cookie.SameSite != http.SameSiteStrictMode {
		t.Fatalf("cookie = %+v, want HttpOnly and SameSite=Strict", cookie)
	}
}

func TestDirectoryListsConsoles(t *testing.T) {
	dir := startDirectory(t, sampleEntries)

	resp := dirGet(t, dir, "/", map[string]string{"Cookie": dir.gate.cookie + "=dir-token"})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("directory with cookie = %d, want 200", resp.StatusCode)
	}
	if resp.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("Cache-Control = %q, want no-store", resp.Header.Get("Cache-Control"))
	}
	if resp.Header.Get("Content-Security-Policy") == "" {
		t.Fatal("missing CSP header")
	}
	body, _ := io.ReadAll(resp.Body)
	page := string(body)
	for _, want := range []string{
		"4 live", "board", "/dev/ttyUSB0", "115200", "42",
		"WRITE", "READ-ONLY", "unreachable", "no console",
		"open console", "start it with --web",
	} {
		if !strings.Contains(page, want) {
			t.Fatalf("page is missing %q:\n%s", want, page)
		}
	}

	// Each console link carries that console's own token, built as a real query
	// so an existing query or a missing trailing slash still yields a URL.
	href := consoleURL("http://127.0.0.1:7681/", "wt ok&1")
	u, err := url.Parse(href)
	if err != nil {
		t.Fatal(err)
	}
	if u.Query().Get("token") != "wt ok&1" {
		t.Fatalf("console token round-trip = %q", u.Query().Get("token"))
	}
	// html/template escapes "+" in an attribute; unescape before looking for the
	// query the browser will actually send.
	if !strings.Contains(html.UnescapeString(page), "token=wt+ok%261") {
		t.Fatalf("page does not carry the escaped console token:\n%s", page)
	}
}

func TestDirectoryRejectsForeignHost(t *testing.T) {
	dir := startDirectory(t, sampleEntries)
	resp := dirGet(t, dir, "/?token=dir-token", map[string]string{"Host": "evil.example:80"})
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("foreign Host = %d, want 403", resp.StatusCode)
	}
}

func TestDirectoryMethodsAndPaths(t *testing.T) {
	dir := startDirectory(t, sampleEntries)
	cookie := map[string]string{"Cookie": dir.gate.cookie + "=dir-token"}

	resp := dirGet(t, dir, "/sessions", cookie)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("GET /sessions = %d, want 404", resp.StatusCode)
	}

	req, err := http.NewRequest(http.MethodPost, dir.URL(), strings.NewReader(""))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Cookie", cookie["Cookie"])
	respPost, err := testClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer respPost.Body.Close()
	if respPost.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("POST / = %d, want 405", respPost.StatusCode)
	}
}

func TestDirectoryReportsListError(t *testing.T) {
	dir := startDirectory(t, func() ([]DirEntry, error) {
		return nil, io.ErrUnexpectedEOF
	})
	resp := dirGet(t, dir, "/", map[string]string{"Cookie": dir.gate.cookie + "=dir-token"})
	if resp.StatusCode != http.StatusInternalServerError {
		t.Fatalf("list error = %d, want 500", resp.StatusCode)
	}
	body, _ := io.ReadAll(resp.Body)
	if !strings.Contains(string(body), "unexpected EOF") {
		t.Fatalf("page does not show the listing error:\n%s", body)
	}
}

func TestDirectoryEmpty(t *testing.T) {
	dir := startDirectory(t, func() ([]DirEntry, error) { return nil, nil })
	resp := dirGet(t, dir, "/", map[string]string{"Cookie": dir.gate.cookie + "=dir-token"})
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("empty directory = %d, want 200", resp.StatusCode)
	}
	if !strings.Contains(string(body), "No live ttypal sessions") {
		t.Fatalf("empty page = %s", body)
	}
}

func TestConsoleURLEdgeCases(t *testing.T) {
	cases := []struct{ base, token, want string }{
		{"http://127.0.0.1:7681/", "", "http://127.0.0.1:7681/"},
		{"http://127.0.0.1:7681", "t", "http://127.0.0.1:7681?token=t"},
		{"http://127.0.0.1:7681/x?a=1", "t", "http://127.0.0.1:7681/x?a=1&token=t"},
	}
	for _, c := range cases {
		if got := consoleURL(c.base, c.token); got != c.want {
			t.Fatalf("consoleURL(%q, %q) = %q, want %q", c.base, c.token, got, c.want)
		}
	}
}

func TestGateCookiesArePerPort(t *testing.T) {
	a := newGate("127.0.0.1", "7680", "x")
	b := newGate("127.0.0.1", "7681", "x")
	if a.cookie == b.cookie {
		t.Fatalf("both gates use cookie %q", a.cookie)
	}
}
