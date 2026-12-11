package app

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"

	"golang.org/x/term"

	"gitlab.gz.cvte.cn/lubo/system/ttypal/internal/session"
)

// quitByte is Ctrl-] in the raw console.
const quitByte = 0x1d

// interactiveTTY reports whether both ends of the console are terminals, so
// ttypal can safely take them over.
func interactiveTTY() bool {
	return term.IsTerminal(int(os.Stdin.Fd())) && term.IsTerminal(int(os.Stdout.Fd()))
}

// runRawConsole hands the terminal to the device: RX bytes go to stdout
// unchanged and stdin bytes go to the serial port. Nothing is parsed or
// rewritten, so full-screen programs (vi, top) and colour output work.
// quit is called after the user presses Ctrl-].
func runRawConsole(ctx context.Context, quit func(), sess *session.Session, sub *session.Subscriber, stdout, stderr io.Writer, logger *slog.Logger) {
	restore := makeRaw(stderr)
	defer restore()
	startRawInput(sess, quit, logger)

	for {
		select {
		case <-ctx.Done():
			return
		case <-sub.Done():
			return
		case ev := <-sub.C:
			if ev.Gap > 0 {
				fmt.Fprintf(stdout, "\r\n[ttypal] gap: lost %d bytes\r\n", ev.Gap)
			}
			if _, err := stdout.Write(ev.Data); err != nil {
				return
			}
		}
	}
}

func makeRaw(stderr io.Writer) func() {
	if !term.IsTerminal(int(os.Stdin.Fd())) {
		return func() {}
	}
	oldState, err := term.MakeRaw(int(os.Stdin.Fd()))
	if err != nil {
		fmt.Fprintf(stderr, "raw mode: %v\r\n", err)
		return func() {}
	}
	fmt.Fprintf(stderr, "raw console, Ctrl-] quits\r\n")
	return func() { _ = term.Restore(int(os.Stdin.Fd()), oldState) }
}

func startRawInput(sess *session.Session, quit func(), logger *slog.Logger) {
	go func() {
		buf := make([]byte, 1024)
		for {
			n, err := os.Stdin.Read(buf)
			if n > 0 {
				chunk := buf[:n]
				stop := false
				if idx := bytes.IndexByte(chunk, quitByte); idx >= 0 {
					chunk = chunk[:idx]
					stop = true
				}
				if len(chunk) > 0 {
					// TX is never buffered or replayed: a command that cannot go
					// out now must fail, not arrive seconds later.
					if err := sess.Write(chunk); err != nil {
						logger.Error("serial write failed", "bytes", len(chunk), "err", err)
					}
				}
				if stop {
					quit()
					return
				}
			}
			if err != nil {
				return
			}
		}
	}()
}
