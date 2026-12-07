// Package logging writes the session console log.
//
// The log keeps every byte received from the device, prefixed with a timestamp
// at the start of each line, and rotates by size so a long-running session
// cannot fill the disk. Rotation archives the active file as
// "<prefix>-<name>-<timestamp>.log" and starts a fresh active file, so the
// active path stays stable for `ttypal tail` and the status API.
package logging

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// DefaultTimeFormat is the timestamp written at the start of every line.
const DefaultTimeFormat = "2006-01-02 15:04:05.000"

// DefaultRotateBytes is the default active-file size limit (10 MiB).
const DefaultRotateBytes int64 = 10 << 20

// DefaultMaxFiles is the default number of rotated archives to keep.
const DefaultMaxFiles = 5

// Config controls a log Writer.
type Config struct {
	// Dir is the log directory. Created with mode 0700 when missing.
	Dir string
	// Prefix groups logs by producer, for example "client" or "remote".
	Prefix string
	// Name identifies the session. It must not be empty.
	Name string
	// TimestampFormat is a Go time layout. Empty disables timestamps and
	// writes the raw device stream.
	TimestampFormat string
	// RotateBytes is the active-file size limit. <= 0 disables rotation.
	RotateBytes int64
	// MaxFiles is the number of rotated archives kept. <= 0 keeps all.
	MaxFiles int

	// now is overridable in tests.
	now func() time.Time
}

// Writer is a concurrency-safe console log writer.
type Writer struct {
	mu   sync.Mutex
	cfg  Config
	file *os.File
	path string

	lineStart bool
	written   int64

	lastErr error
	closed  bool
}

// Open creates the log directory and opens (or appends to) the active log.
func Open(cfg Config) (*Writer, error) {
	if cfg.Name == "" {
		return nil, errors.New("logging: name is required")
	}
	if cfg.Prefix == "" {
		cfg.Prefix = "session"
	}
	if cfg.now == nil {
		cfg.now = time.Now
	}
	if err := os.MkdirAll(cfg.Dir, 0o700); err != nil {
		return nil, fmt.Errorf("logging: create %s: %w", cfg.Dir, err)
	}
	w := &Writer{
		cfg:       cfg,
		path:      filepath.Join(cfg.Dir, cfg.Prefix+"-"+sanitize(cfg.Name)+".log"),
		lineStart: true,
	}
	if err := w.openActive(); err != nil {
		return nil, err
	}
	return w, nil
}

func (w *Writer) openActive() error {
	// Console logs can contain passwords typed at a root shell: keep them
	// owner-only.
	f, err := os.OpenFile(w.path, os.O_CREATE|os.O_RDWR|os.O_APPEND, 0o600)
	if err != nil {
		return fmt.Errorf("logging: open %s: %w", w.path, err)
	}
	st, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return fmt.Errorf("logging: stat %s: %w", w.path, err)
	}
	w.file = f
	w.written = st.Size()
	w.lineStart = true
	if st.Size() > 0 {
		// Appending after a crash or restart: do not glue a timestamp onto the
		// previous line.
		last := make([]byte, 1)
		if _, err := f.ReadAt(last, st.Size()-1); err == nil && last[0] != '\n' {
			if _, err := f.Write([]byte("\r\n")); err == nil {
				w.written += 2
			}
		}
	}
	return nil
}

// Path returns the active log path.
func (w *Writer) Path() string { return w.path }

// LastError reports the most recent non-fatal rotation error.
func (w *Writer) LastError() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.lastErr
}

// Write appends p, prefixing a timestamp at every line start, and rotates the
// file when it grows past the configured limit.
func (w *Writer) Write(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed {
		return 0, errors.New("logging: writer is closed")
	}

	if err := w.writeLocked(p); err != nil {
		return 0, err
	}
	if w.cfg.RotateBytes > 0 && w.written >= w.cfg.RotateBytes {
		w.rotateLocked()
	}
	return len(p), nil
}

func (w *Writer) writeLocked(p []byte) error {
	if w.cfg.TimestampFormat == "" {
		n, err := w.file.Write(p)
		w.written += int64(n)
		return err
	}

	start := 0
	var err error
	for i, b := range p {
		if w.lineStart {
			ts := w.cfg.now().Format(w.cfg.TimestampFormat)
			if _, err = fmt.Fprintf(w.file, "[%s] ", ts); err != nil {
				return err
			}
			// Fprintf bypasses the byte counter; the timestamp length is
			// accounted for by the size check below through the file offset.
			w.lineStart = false
			start = i
		}
		if b == '\n' {
			if _, err = w.file.Write(p[start : i+1]); err != nil {
				return err
			}
			start = i + 1
			w.lineStart = true
		}
	}
	if start < len(p) {
		if _, err = w.file.Write(p[start:]); err != nil {
			return err
		}
	}
	// The exact size is not tracked per byte; stat is cheap and accurate after
	// a flush-less append on POSIX. On Windows the size is updated on close, so
	// fall back to counting the bytes we wrote.
	if st, statErr := w.file.Stat(); statErr == nil {
		w.written = st.Size()
	} else {
		w.written += int64(len(p))
	}
	return nil
}

func (w *Writer) rotateLocked() {
	if w.file == nil {
		return
	}
	if err := w.file.Close(); err != nil {
		w.lastErr = err
	}
	base := strings.TrimSuffix(w.path, ".log") + "-" + w.cfg.now().Format("20060102-150405.000")
	archive := base + ".log"
	for i := 1; ; i++ {
		if _, err := os.Stat(archive); os.IsNotExist(err) {
			break
		}
		archive = fmt.Sprintf("%s-%d.log", base, i)
	}
	if err := os.Rename(w.path, archive); err != nil {
		w.lastErr = err
		// Keep writing to the existing file rather than losing data.
		if f, openErr := os.OpenFile(w.path, os.O_CREATE|os.O_RDWR|os.O_APPEND, 0o600); openErr == nil {
			w.file = f
		}
		return
	}
	if err := w.openActive(); err != nil {
		w.lastErr = err
		return
	}
	w.pruneLocked()
}

func (w *Writer) pruneLocked() {
	if w.cfg.MaxFiles <= 0 {
		return
	}
	dir := filepath.Dir(w.path)
	prefix := filepath.Base(strings.TrimSuffix(w.path, ".log")) + "-"
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	var archives []string
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		if strings.HasPrefix(name, prefix) && strings.HasSuffix(name, ".log") {
			archives = append(archives, filepath.Join(dir, name))
		}
	}
	if len(archives) <= w.cfg.MaxFiles {
		return
	}
	sort.Strings(archives)
	for _, old := range archives[:len(archives)-w.cfg.MaxFiles] {
		_ = os.Remove(old)
	}
}

// Close flushes and closes the active file. It is safe to call twice.
func (w *Writer) Close() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed {
		return nil
	}
	w.closed = true
	if w.file == nil {
		return nil
	}
	err := w.file.Close()
	w.file = nil
	return err
}

func sanitize(name string) string {
	replacer := strings.NewReplacer(
		string(filepath.Separator), "_",
		"/", "_",
		"\\", "_",
		":", "_",
		" ", "_",
	)
	return replacer.Replace(name)
}
