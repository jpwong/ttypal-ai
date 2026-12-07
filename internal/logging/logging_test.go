package logging

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func openTest(t *testing.T, cfg Config) *Writer {
	t.Helper()
	if cfg.Dir == "" {
		cfg.Dir = t.TempDir()
	}
	if cfg.Name == "" {
		cfg.Name = "sv15"
	}
	if cfg.now == nil {
		base := time.Date(2026, 12, 7, 10, 30, 0, 0, time.UTC)
		cfg.now = func() time.Time { return base }
	}
	w, err := Open(cfg)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = w.Close() })
	return w
}

func TestWriterTimestampsEachLine(t *testing.T) {
	w := openTest(t, Config{TimestampFormat: "15:04:05"})
	if _, err := w.Write([]byte("boot\nlogin:\r\n# ")); err != nil {
		t.Fatalf("Write: %v", err)
	}
	got := read(t, w.Path())
	want := "[10:30:00] boot\n[10:30:00] login:\r\n[10:30:00] # "
	if got != want {
		t.Fatalf("log contents\n got: %q\nwant: %q", got, want)
	}
}

func TestWriterContinuesPartialLine(t *testing.T) {
	w := openTest(t, Config{TimestampFormat: "15:04:05"})
	if _, err := w.Write([]byte("abc")); err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write([]byte("def\n")); err != nil {
		t.Fatal(err)
	}
	if got, want := read(t, w.Path()), "[10:30:00] abcdef\n"; got != want {
		t.Fatalf("got %q want %q", got, want)
	}
}

func TestWriterRawMode(t *testing.T) {
	w := openTest(t, Config{TimestampFormat: ""})
	payload := []byte{0x0e, 'a', '\n', 0x0f}
	if _, err := w.Write(payload); err != nil {
		t.Fatal(err)
	}
	if got := []byte(read(t, w.Path())); string(got) != string(payload) {
		t.Fatalf("raw log changed bytes: % x", got)
	}
}

func TestWriterAppendsWithoutGlue(t *testing.T) {
	dir := t.TempDir()
	w1 := openTest(t, Config{Dir: dir, TimestampFormat: "15:04:05"})
	if _, err := w1.Write([]byte("partial")); err != nil {
		t.Fatal(err)
	}
	if err := w1.Close(); err != nil {
		t.Fatal(err)
	}

	w2 := openTest(t, Config{Dir: dir, TimestampFormat: "15:04:05"})
	if _, err := w2.Write([]byte("next\n")); err != nil {
		t.Fatal(err)
	}
	got := read(t, w2.Path())
	if strings.Contains(got, "partial[") {
		t.Fatalf("timestamp glued to previous line: %q", got)
	}
	if !strings.HasSuffix(got, "[10:30:00] next\n") {
		t.Fatalf("missing timestamp after restart: %q", got)
	}
}

func TestWriterRotatesAndPrunes(t *testing.T) {
	dir := t.TempDir()
	base := time.Date(2026, 12, 7, 10, 30, 0, 0, time.UTC)
	tick := 0
	now := func() time.Time {
		tick++
		return base.Add(time.Duration(tick) * time.Second)
	}
	w := openTest(t, Config{
		Dir:             dir,
		TimestampFormat: "15:04:05",
		RotateBytes:     1,
		MaxFiles:        2,
		now:             now,
	})
	for i := 0; i < 6; i++ {
		if _, err := w.Write([]byte("line\n")); err != nil {
			t.Fatal(err)
		}
	}
	matches, err := filepath.Glob(filepath.Join(dir, "session-sv15-*.log"))
	if err != nil {
		t.Fatal(err)
	}
	if len(matches) != 2 {
		t.Fatalf("archives = %d, want 2 (%v)", len(matches), matches)
	}
	if _, err := os.Stat(w.Path()); err != nil {
		t.Fatalf("active log missing: %v", err)
	}
	for _, m := range matches {
		if strings.HasSuffix(m, "sv15.log") {
			t.Fatalf("pruned active file %s", m)
		}
	}
}

func TestRotationKeepsUniqueArchives(t *testing.T) {
	dir := t.TempDir()
	fixed := time.Date(2026, 12, 7, 10, 30, 0, 0, time.UTC)
	w := openTest(t, Config{
		Dir:         dir,
		RotateBytes: 1,
		MaxFiles:    0, // keep all
		now:         func() time.Time { return fixed },
	})
	for i := 0; i < 3; i++ {
		if _, err := w.Write([]byte("x\n")); err != nil {
			t.Fatal(err)
		}
	}
	matches, err := filepath.Glob(filepath.Join(dir, "session-sv15-*.log"))
	if err != nil {
		t.Fatal(err)
	}
	if len(matches) != 3 {
		t.Fatalf("archives = %d, want 3 (%v)", len(matches), matches)
	}
}

func TestWriterConcurrent(t *testing.T) {
	w := openTest(t, Config{TimestampFormat: "15:04:05"})
	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 50; j++ {
				if _, err := w.Write([]byte("x\n")); err != nil {
					t.Errorf("Write: %v", err)
					return
				}
			}
		}()
	}
	wg.Wait()
	if got := strings.Count(read(t, w.Path()), "x\n"); got != 16*50 {
		t.Fatalf("lines = %d, want %d", got, 16*50)
	}
}

func TestOpenRequiresName(t *testing.T) {
	if _, err := Open(Config{Dir: t.TempDir()}); err == nil {
		t.Fatal("expected an error for an empty name")
	}
}

func read(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return string(b)
}
