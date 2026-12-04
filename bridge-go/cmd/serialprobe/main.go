// Command serialprobe is a development helper for the M0 serial spike. It
// opens one port with the bridge's exact settings and prints what arrives, so
// we can verify baud rate, DTR/RTS behaviour and byte integrity on real
// hardware before the relay runtime exists.
package main

import (
	"crypto/sha256"
	"encoding/hex"
	"flag"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/jpwong/ttypal-ai/bridge-go/internal/platform"
	"github.com/jpwong/ttypal-ai/bridge-go/internal/serial"
)

func main() {
	os.Exit(run())
}

func run() int {
	cfg := serial.DefaultConfig()
	var (
		duration     = flag.Duration("duration", 3*time.Second, "how long to read")
		idleTimeout  = flag.Duration("idle-timeout", 0, "stop after this long without data (0 disables)")
		hexDump      = flag.Bool("hex", false, "hex dump instead of escaped text")
		outPath      = flag.String("out", "", "write raw received bytes to this file")
		preSend      = flag.String("pre-send", "", "bytes sent before --send (supports \\r \\n)")
		preDelay     = flag.Duration("pre-delay", 300*time.Millisecond, "wait after --pre-send")
		send         = flag.String("send", "", "optional bytes to write after open (supports \\r \\n)")
		sendDelay    = flag.Duration("send-delay", 0, "wait before sending --send")
		payloadPath  = flag.String("payload", "", "file streamed after --send")
		payloadDelay = flag.Duration("payload-delay", 200*time.Millisecond, "wait before streaming --payload")
		loopbackPath = flag.String("loopback", "", "file looped back: write and read concurrently, then compare hashes")
		timerRes     = flag.Uint("timer-res", 0, "raise Windows timer resolution to N ms (0 disables)")
	)
	flag.StringVar(&cfg.Port, "port", cfg.Port, `serial port ("auto" or e.g. COM5)`)
	flag.IntVar(&cfg.Baud, "baud", cfg.Baud, "baud rate")
	flag.StringVar(&cfg.VID, "vid", "", "USB VID filter for auto selection")
	flag.StringVar(&cfg.PID, "pid", "", "USB PID filter for auto selection")
	flag.StringVar(&cfg.SerialNumber, "serial", "", "USB serial number filter for auto selection")
	flag.Parse()

	if *timerRes > 0 {
		restore, err := platform.SetTimerResolution(uint32(*timerRes))
		if err != nil {
			fmt.Fprintf(os.Stderr, "serialprobe: timer resolution: %v\n", err)
		} else {
			defer restore()
			fmt.Fprintf(os.Stderr, "serialprobe: timer resolution raised to %d ms\n", *timerRes)
		}
	}

	port, name, err := serial.OpenNamed(cfg)
	if err != nil {
		fmt.Fprintf(os.Stderr, "serialprobe: %v\n", err)
		return 1
	}
	defer port.Close()

	fmt.Fprintf(os.Stderr, "serialprobe: open %s at %d 8N1, dtr=%v rts=%v, reading %s\n",
		name, cfg.Baud, cfg.DTR, cfg.RTS, *duration)

	if *loopbackPath != "" {
		return runLoopback(port, *loopbackPath, *duration, *idleTimeout, *outPath)
	}

	writeString := func(label, s string) bool {
		payload := []byte(unescape(s))
		n, err := port.Write(payload)
		if err != nil {
			fmt.Fprintf(os.Stderr, "serialprobe: write %s: %v\n", label, err)
			return false
		}
		fmt.Fprintf(os.Stderr, "serialprobe: wrote %s %d bytes\n", label, n)
		return true
	}

	if *preSend != "" {
		if !writeString("pre-send", *preSend) {
			return 1
		}
		if *preDelay > 0 {
			time.Sleep(*preDelay)
		}
	}
	if *send != "" {
		if *sendDelay > 0 {
			time.Sleep(*sendDelay)
		}
		if !writeString("send", *send) {
			return 1
		}
	}
	if *payloadPath != "" {
		if *payloadDelay > 0 {
			time.Sleep(*payloadDelay)
		}
		f, err := os.Open(*payloadPath)
		if err != nil {
			fmt.Fprintf(os.Stderr, "serialprobe: open payload: %v\n", err)
			return 1
		}
		defer f.Close()
		buf := make([]byte, 4096)
		var sent int
		for {
			n, rerr := f.Read(buf)
			if n > 0 {
				w, werr := port.Write(buf[:n])
				sent += w
				if werr != nil {
					fmt.Fprintf(os.Stderr, "serialprobe: stream payload: %v\n", werr)
					return 1
				}
			}
			if rerr == io.EOF {
				break
			}
			if rerr != nil {
				fmt.Fprintf(os.Stderr, "serialprobe: read payload: %v\n", rerr)
				return 1
			}
		}
		fmt.Fprintf(os.Stderr, "serialprobe: streamed %d payload bytes\n", sent)
	}

	buf := make([]byte, 4096)
	deadline := time.Now().Add(*duration)
	var total int
	start := time.Now()
	var lastData time.Time

	var out *os.File
	if *outPath != "" {
		f, err := os.Create(*outPath)
		if err != nil {
			fmt.Fprintf(os.Stderr, "serialprobe: create %s: %v\n", *outPath, err)
			return 1
		}
		defer f.Close()
		out = f
	}

	for {
		now := time.Now()
		if !now.Before(deadline) {
			break
		}
		if *idleTimeout > 0 && total > 0 && now.Sub(lastData) >= *idleTimeout {
			break
		}
		n, err := port.Read(buf)
		if n > 0 {
			total += n
			lastData = time.Now()
			switch {
			case out != nil:
				if _, werr := out.Write(buf[:n]); werr != nil {
					fmt.Fprintf(os.Stderr, "serialprobe: write out: %v\n", werr)
					return 1
				}
			case *hexDump:
				fmt.Fprint(os.Stdout, hex.Dump(buf[:n]))
			default:
				os.Stdout.Write(sanitize(buf[:n]))
			}
		}
		if err != nil {
			fmt.Fprintf(os.Stderr, "serialprobe: read: %v\n", err)
			break
		}
	}
	elapsed := time.Since(start)
	span := elapsed
	if !lastData.IsZero() {
		span = lastData.Sub(start)
	}
	rate := 0.0
	if span > 0 {
		rate = float64(total) / span.Seconds()
	}
	fmt.Fprintf(os.Stderr, "\nserialprobe: read %d bytes, active %s (%.0f B/s), wall %s\n",
		total, span.Round(time.Millisecond), rate, elapsed.Round(time.Millisecond))
	return 0
}

func unescape(s string) string {
	out := make([]byte, 0, len(s))
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+1 < len(s) {
			switch s[i+1] {
			case 'r':
				out = append(out, '\r')
				i++
				continue
			case 'n':
				out = append(out, '\n')
				i++
				continue
			case 't':
				out = append(out, '\t')
				i++
				continue
			}
		}
		out = append(out, s[i])
	}
	return string(out)
}

func sanitize(b []byte) []byte {
	out := make([]byte, len(b))
	for i, c := range b {
		if c == '\r' || c == '\n' || c == '\t' || (c >= 0x20 && c < 0x7f) {
			out[i] = c
		} else {
			out[i] = '.'
		}
	}
	return out
}

// runLoopback streams a file into the port while reading it back on a second
// goroutine, then compares byte count and SHA256. This mirrors how the bridge
// reads RX while the relay writes TX.
func runLoopback(port io.ReadWriter, path string, total, idle time.Duration, outPath string) int {
	data, err := os.ReadFile(path)
	if err != nil {
		fmt.Fprintf(os.Stderr, "serialprobe: read %s: %v\n", path, err)
		return 1
	}
	want := sha256.Sum256(data)

	type readResult struct {
		n    int
		sum  [sha256.Size]byte
		span time.Duration
		recv []byte
	}
	readDone := make(chan readResult, 1)
	go func() {
		h := sha256.New()
		buf := make([]byte, 4096)
		start := time.Now()
		last := start
		var n int
		recv := make([]byte, 0, len(data))
		for {
			rn, rerr := port.Read(buf)
			if rn > 0 {
				h.Write(buf[:rn])
				recv = append(recv, buf[:rn]...)
				n += rn
				last = time.Now()
			}
			if rerr != nil {
				break
			}
			if n >= len(data) {
				break
			}
			if idle > 0 && n > 0 && time.Since(last) >= idle {
				break
			}
			if time.Since(start) >= total {
				break
			}
		}
		var sum [sha256.Size]byte
		copy(sum[:], h.Sum(nil))
		readDone <- readResult{n: n, sum: sum, span: last.Sub(start), recv: recv}
	}()

	// Give the reader a chance to block in Read before the first write, so a
	// startup race cannot masquerade as a line overrun.
	time.Sleep(50 * time.Millisecond)

	writeStart := time.Now()
	written := 0
	buf := make([]byte, 4096)
	for written < len(data) {
		chunk := data[written:]
		if len(chunk) > len(buf) {
			chunk = chunk[:len(buf)]
		}
		wn, werr := port.Write(chunk)
		written += wn
		if werr != nil {
			fmt.Fprintf(os.Stderr, "serialprobe: loopback write: %v\n", werr)
			return 1
		}
		if wn == 0 {
			fmt.Fprintln(os.Stderr, "serialprobe: loopback write made no progress")
			return 1
		}
	}
	writeSpan := time.Since(writeStart)

	var res readResult
	select {
	case res = <-readDone:
	case <-time.After(total + 5*time.Second):
		fmt.Fprintln(os.Stderr, "serialprobe: loopback read timed out")
		return 1
	}

	ok := res.n == len(data) && res.sum == want
	rate := 0.0
	if res.span > 0 {
		rate = float64(res.n) / res.span.Seconds()
	}
	fmt.Fprintf(os.Stderr, "serialprobe: loopback sent %d bytes in %s, received %d bytes in %s (%.0f B/s)\n",
		written, writeSpan.Round(time.Millisecond), res.n, res.span.Round(time.Millisecond), rate)
	fmt.Fprintf(os.Stderr, "serialprobe: sha256 sent=%x\n", want)
	fmt.Fprintf(os.Stderr, "serialprobe: sha256 recv=%x\n", res.sum)

	if firstBad := firstMismatch(data, res.recv); firstBad >= 0 {
		lo := firstBad - 8
		if lo < 0 {
			lo = 0
		}
		hiWant := firstBad + 16
		if hiWant > len(data) {
			hiWant = len(data)
		}
		hiRecv := firstBad + 16
		if hiRecv > len(res.recv) {
			hiRecv = len(res.recv)
		}
		fmt.Fprintf(os.Stderr, "serialprobe: first mismatch at byte %d: sent=%x recv=%x\n",
			firstBad, data[lo:hiWant], res.recv[lo:hiRecv])
	} else if len(res.recv) != len(data) {
		fmt.Fprintf(os.Stderr, "serialprobe: prefix matches, length differs (sent %d recv %d)\n", len(data), len(res.recv))
	}

	if outPath != "" {
		if err := os.WriteFile(outPath, res.recv, 0o644); err != nil {
			fmt.Fprintf(os.Stderr, "serialprobe: write %s: %v\n", outPath, err)
			return 1
		}
	}

	fmt.Fprintf(os.Stderr, "serialprobe: match=%v\n", ok)
	if !ok {
		return 1
	}
	return 0
}

// firstMismatch returns the index of the first differing byte, or -1 when the
// common prefix matches.
func firstMismatch(want, got []byte) int {
	n := len(want)
	if len(got) < n {
		n = len(got)
	}
	for i := 0; i < n; i++ {
		if want[i] != got[i] {
			return i
		}
	}
	return -1
}
