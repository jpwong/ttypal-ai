package app

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"strings"
	"testing"

	"gitlab.gz.cvte.cn/lubo/system/ttypal/internal/api"
	"gitlab.gz.cvte.cn/lubo/system/ttypal/internal/bridge"
	"gitlab.gz.cvte.cn/lubo/system/ttypal/internal/ringbuf"
	"gitlab.gz.cvte.cn/lubo/system/ttypal/internal/serial"
	"gitlab.gz.cvte.cn/lubo/system/ttypal/internal/session"
	"gitlab.gz.cvte.cn/lubo/system/ttypal/internal/version"
)

// isolateRuntimeDir points the discovery directory at a temp dir so a test sees
// only the sessions it starts. api.Dir uses XDG_RUNTIME_DIR on POSIX and the
// temp directory on Windows.
func isolateRuntimeDir(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("XDG_RUNTIME_DIR", dir)
	t.Setenv("TMPDIR", dir)
	t.Setenv("TMP", dir)
	t.Setenv("TEMP", dir)
}

// startContractSession runs a real control API for one session, which is what
// `web-url` and `ls --json` read.
func startContractSession(t *testing.T, name, webURL, webToken string) *api.Server {
	t.Helper()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	ring := ringbuf.New(64<<10, bridge.NewBootID())
	dev := &webTestDevice{updates: make(chan struct{}, 1)}
	sess := session.New(ring, dev, session.Options{Logger: logger})

	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go sess.Run(ctx)
	t.Cleanup(sess.Close)

	pub := newPublisher(ctx, nil, serial.DefaultConfig(), ring, sess, nil,
		ring.BootID(), version.Version, logger, true)
	t.Cleanup(pub.Close)

	srv := api.New(&clientBackend{sess: sess, logPath: "test.log", pub: pub},
		name, "/dev/ttyUSB9", 115200, logger)
	if webURL != "" {
		if err := srv.SetWeb(webURL, webToken); err != nil {
			t.Fatalf("SetWeb: %v", err)
		}
	}
	if err := srv.Start(); err != nil {
		t.Fatalf("api start: %v", err)
	}
	t.Cleanup(srv.Close)
	return srv
}

func TestWebURLPrintsAddressWithToken(t *testing.T) {
	isolateRuntimeDir(t)
	startContractSession(t, "board", "http://127.0.0.1:7681/", "wtok")

	var out, errOut bytes.Buffer
	if code := RunWebURL([]string{"-S", "board"}, &out, &errOut); code != 0 {
		t.Fatalf("exit %d: %s", code, errOut.String())
	}
	if got := strings.TrimSpace(out.String()); got != "http://127.0.0.1:7681/?token=wtok" {
		t.Fatalf("url = %q", got)
	}
}

func TestWebURLJSONSplitsURLAndToken(t *testing.T) {
	isolateRuntimeDir(t)
	startContractSession(t, "board", "http://127.0.0.1:7681/", "wtok")

	var out, errOut bytes.Buffer
	if code := RunWebURL([]string{"-S", "board", "--json"}, &out, &errOut); code != 0 {
		t.Fatalf("exit %d: %s", code, errOut.String())
	}
	var got struct {
		Session string `json:"session"`
		URL     string `json:"url"`
		Token   string `json:"token"`
	}
	if err := json.Unmarshal(out.Bytes(), &got); err != nil {
		t.Fatalf("json: %v (%s)", err, out.String())
	}
	if got.Session != "board" || got.URL != "http://127.0.0.1:7681/" || got.Token != "wtok" {
		t.Fatalf("web-url json = %+v", got)
	}
}

func TestWebURLNoToken(t *testing.T) {
	isolateRuntimeDir(t)
	startContractSession(t, "board", "http://127.0.0.1:7681/", "wtok")

	var out, errOut bytes.Buffer
	if code := RunWebURL([]string{"-S", "board", "--no-token"}, &out, &errOut); code != 0 {
		t.Fatalf("exit %d: %s", code, errOut.String())
	}
	if got := strings.TrimSpace(out.String()); got != "http://127.0.0.1:7681/" {
		t.Fatalf("url = %q", got)
	}
}

func TestWebURLWithoutConsoleExplainsTheFlag(t *testing.T) {
	isolateRuntimeDir(t)
	startContractSession(t, "plain", "", "")

	var out, errOut bytes.Buffer
	if code := RunWebURL([]string{"-S", "plain"}, &out, &errOut); code != 1 {
		t.Fatalf("exit = %d, want 1", code)
	}
	if !strings.Contains(errOut.String(), "--web") {
		t.Fatalf("message does not mention --web: %s", errOut.String())
	}
}

func TestListJSONExposesWebWithoutToken(t *testing.T) {
	isolateRuntimeDir(t)
	startContractSession(t, "board", "http://127.0.0.1:7681/", "wtok")

	var out, errOut bytes.Buffer
	if code := RunList([]string{"--json"}, &out, &errOut); code != 0 {
		t.Fatalf("exit %d: %s", code, errOut.String())
	}
	if strings.Contains(out.String(), "wtok") {
		t.Fatalf("ls --json leaked the console token: %s", out.String())
	}
	var rows []sessionRow
	if err := json.Unmarshal(out.Bytes(), &rows); err != nil {
		t.Fatalf("json: %v", err)
	}
	if len(rows) != 1 || rows[0].Name != "board" {
		t.Fatalf("rows = %+v", rows)
	}
	if rows[0].Web != "http://127.0.0.1:7681/" {
		t.Fatalf("web = %q", rows[0].Web)
	}
}

func TestVersionJSONListsCapabilities(t *testing.T) {
	var out, errOut bytes.Buffer
	if code := RunVersion([]string{"--json"}, &out, &errOut); code != 0 {
		t.Fatalf("exit %d: %s", code, errOut.String())
	}
	var got struct {
		Version      string   `json:"version"`
		Protocol     int      `json:"protocol"`
		Go           string   `json:"go"`
		Capabilities []string `json:"capabilities"`
	}
	if err := json.Unmarshal(out.Bytes(), &got); err != nil {
		t.Fatalf("json: %v", err)
	}
	want := map[string]bool{
		"ls-json": false, "ports-json": false, "defaults-json": false,
		"connections-json": false, "endpoints-json": false, "pair-json": false,
		"web": false, "web-ready-fd": false, "web-url": false, "web-write": false, "web-dir": false,
	}
	for _, c := range got.Capabilities {
		if _, ok := want[c]; ok {
			want[c] = true
		}
	}
	for name, seen := range want {
		if !seen {
			t.Fatalf("capability %q missing from %v", name, got.Capabilities)
		}
	}
	if got.Go == "" || got.Version == "" {
		t.Fatalf("version json = %+v", got)
	}
}
