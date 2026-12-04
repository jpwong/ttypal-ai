package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/jpwong/ttypal-ai/go/internal/link"
	"github.com/jpwong/ttypal-ai/go/internal/protocol"
	"github.com/jpwong/ttypal-ai/go/internal/version"
)

// fatalAttach marks ATTACH_ERR codes that must not be retried.
type fatalAttach struct{ code, message string }

func (e *fatalAttach) Error() string { return e.code + ": " + e.message }

// RunAttach implements `ttypal attach`: connect to a relay as a client.
func RunAttach(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("ttypal attach", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var (
		relayURL = fs.String("relay", "", "relay URL (tls://host:port)")
		device   = fs.String("device", "", "device id")
		token    = fs.String("token", "", "client token")
		caFile   = fs.String("ca", "", "CA bundle for the relay")
		insecure = fs.Bool("insecure", false, "skip relay certificate verification (testing only)")
		mode     = fs.String("mode", "rw", "attach mode: rw or ro")
		lastN    = fs.Uint64("last-n", 0, "replay this many history bytes (0=live only)")
		raw      = fs.Bool("raw", false, "raw console: stdin -> remote TX, Ctrl-] quits")
		follow   = fs.Bool("follow", true, "print remote output")
		duration = fs.Duration("duration", 0, "exit after this duration (0=until Ctrl-C)")
	)
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if *relayURL == "" || *device == "" || *token == "" {
		fmt.Fprintln(stderr, "ttypal attach: --relay, --device and --token are required")
		return 2
	}
	if *mode != "rw" && *mode != "ro" {
		fmt.Fprintln(stderr, "ttypal attach: --mode must be rw or ro")
		return 2
	}
	hintRaw(*raw, stderr)

	dial, err := link.NewTLSDialer(link.TLSConfig{
		URL:      *relayURL,
		CAFile:   *caFile,
		Insecure: *insecure,
	})
	if err != nil {
		fmt.Fprintf(stderr, "ttypal attach: %v\n", err)
		return 1
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if *duration > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, *duration)
		defer cancel()
	}

	opts := attachOptions{
		device: *device,
		token:  *token,
		mode:   *mode,
		lastN:  *lastN,
		raw:    *raw,
		follow: *follow,
	}
	for {
		if ctx.Err() != nil {
			return 0
		}
		conn, err := dial(ctx)
		if err != nil {
			fmt.Fprintf(stderr, "ttypal attach: dial: %v\n", err)
			if !sleepCtx(ctx, time.Second) {
				return 0
			}
			continue
		}
		err = attachSession(ctx, conn, opts, stdout, stderr)
		_ = conn.Close()
		if err == nil {
			return 0
		}
		if ctx.Err() != nil {
			return 0
		}
		var fatal *fatalAttach
		if errors.As(err, &fatal) {
			fmt.Fprintf(stderr, "ttypal attach: %v\n", err)
			return 1
		}
		fmt.Fprintf(stderr, "ttypal attach: %v; reconnecting\n", err)
		if !sleepCtx(ctx, time.Second) {
			return 0
		}
	}
}

type attachOptions struct {
	device string
	token  string
	mode   string
	lastN  uint64
	raw    bool
	follow bool
}

type frameWriter struct {
	mu   sync.Mutex
	conn net.Conn
}

func (w *frameWriter) send(f protocol.Frame) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	_ = w.conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
	return protocol.WriteFrame(w.conn, f)
}

func attachSession(ctx context.Context, conn net.Conn, opts attachOptions, stdout, stderr io.Writer) error {
	_ = conn.SetDeadline(time.Now().Add(10 * time.Second))
	w := &frameWriter{conn: conn}

	req := map[string]any{
		"protocol":  protocol.Version,
		"role":      "client",
		"device_id": opts.device,
		"token":     opts.token,
		"mode":      opts.mode,
		"from_seq":  0,
		"last_n":    opts.lastN,
		"client":    "ttypal " + version.Version,
	}
	f, err := protocol.NewJSONFrame(protocol.Attach, req)
	if err != nil {
		return err
	}
	if err := w.send(f); err != nil {
		return err
	}

	resp, err := protocol.ReadFrame(conn)
	if err != nil {
		return err
	}
	switch resp.Type {
	case protocol.AttachAck:
		_ = conn.SetDeadline(time.Time{})
	case protocol.AttachErr, protocol.Error:
		var e struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		}
		_ = resp.DecodeJSON(&e)
		if e.Message == "" {
			e.Message = "attach rejected"
		}
		return &fatalAttach{code: e.Code, message: e.Message}
	default:
		return fmt.Errorf("unexpected handshake frame %s", resp.Type)
	}

	quit := make(chan struct{})
	var quitOnce sync.Once
	stop := func() { quitOnce.Do(func() { close(quit) }) }
	defer stop()

	if opts.raw {
		restore := makeRaw(stderr)
		defer restore()
		startAttachInput(w, quit, stop)
	}

	frames := make(chan protocol.Frame, 64)
	readErr := make(chan error, 1)
	go func() {
		for {
			f, err := protocol.ReadFrame(conn)
			if err != nil {
				readErr <- err
				return
			}
			select {
			case frames <- f:
			case <-quit:
				return
			}
		}
	}()

	lastRecv := time.Now()
	heartbeat := time.NewTicker(5 * time.Second)
	defer heartbeat.Stop()

	for {
		select {
		case <-ctx.Done():
			_ = w.sendJSON(protocol.Detach, map[string]any{"reason": "client exit"})
			return ctx.Err()
		case <-quit:
			_ = w.sendJSON(protocol.Detach, map[string]any{"reason": "client exit"})
			return nil
		case err := <-readErr:
			return err
		case f := <-frames:
			lastRecv = time.Now()
			switch f.Type {
			case protocol.Data:
				if !opts.follow {
					continue
				}
				_, data, err := protocol.ParseDataPayload(f.Payload)
				if err == nil {
					if _, werr := stdout.Write(data); werr != nil {
						return nil
					}
				}
			case protocol.Gap:
				fmt.Fprintf(stdout, "\r\n[ttypal] gap: %s\r\n", string(f.Payload))
			case protocol.Status:
				fmt.Fprintf(stderr, "ttypal attach: status %s\n", string(f.Payload))
			case protocol.Error:
				fmt.Fprintf(stderr, "ttypal attach: relay error %s\n", string(f.Payload))
			case protocol.Heartbeat:
				_ = w.sendJSON(protocol.HeartbeatAck, json.RawMessage(f.Payload))
			case protocol.Bye:
				return nil
			}
		case <-heartbeat.C:
			if time.Since(lastRecv) > 15*time.Second {
				return fmt.Errorf("heartbeat timeout")
			}
			if err := w.sendJSON(protocol.Heartbeat, map[string]any{"rx_seq": 0}); err != nil {
				return err
			}
		}
	}
}

func startAttachInput(w *frameWriter, quit <-chan struct{}, stop func()) {
	go func() {
		buf := make([]byte, 1024)
		for {
			select {
			case <-quit:
				return
			default:
			}
			n, err := os.Stdin.Read(buf)
			if n > 0 {
				chunk := buf[:n]
				stopIt := false
				if idx := bytes.IndexByte(chunk, quitByte); idx >= 0 {
					chunk = chunk[:idx]
					stopIt = true
				}
				if len(chunk) > 0 {
					_ = w.send(protocol.Frame{Type: protocol.Tx, Payload: append([]byte(nil), chunk...)})
				}
				if stopIt {
					stop()
					return
				}
			}
			if err != nil {
				return
			}
		}
	}()
}

func (w *frameWriter) sendJSON(t protocol.Type, v any) error {
	f, err := protocol.NewJSONFrame(t, v)
	if err != nil {
		return err
	}
	return w.send(f)
}

func sleepCtx(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

var _ = strings.TrimSpace
