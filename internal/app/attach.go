package app

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"golang.org/x/term"

	"github.com/jpwong/ttypal-ai/internal/api"
	"github.com/jpwong/ttypal-ai/internal/bridge"
	"github.com/jpwong/ttypal-ai/internal/link"
	"github.com/jpwong/ttypal-ai/internal/logging"
	"github.com/jpwong/ttypal-ai/internal/remote"
	"github.com/jpwong/ttypal-ai/internal/ringbuf"
	"github.com/jpwong/ttypal-ai/internal/serial"
	"github.com/jpwong/ttypal-ai/internal/session"
	"github.com/jpwong/ttypal-ai/internal/version"
)

// RunAttach implements `ttypal attach`: a remote device as a normal session
// (TUI, raw console, follow mode and local API).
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
		lastN    = fs.Uint64("last-n", 1<<20, "replay this many history bytes on first attach")
		raw      = fs.Bool("raw", false, "raw console: stdin -> remote TX, Ctrl-] quits")
		tuiFlag  = fs.Bool("tui", false, "force the full-screen TUI")
		noTUI    = fs.Bool("no-tui", false, "disable the TUI and use plain follow mode")
		follow   = fs.Bool("follow", true, "print remote output")
		duration = fs.Duration("duration", 0, "exit after this duration (0=until Ctrl-C)")

		sessionName = fs.String("session", "", "session name for discovery (default: device)")
		profileName = fs.String("profile", "", "board profile for discovery")
		noAPI       = fs.Bool("no-api", false, "disable the local control socket")
		logDir      = fs.String("log-dir", "", "log directory")
		logRotateMB = fs.Int("log-rotate-mb", 10, "rotate the console log at this size in MiB (0=never)")
		logKeep     = fs.Int("log-keep", logging.DefaultMaxFiles, "number of rotated logs to keep (0=all)")
		logStamps   = fs.Bool("log-timestamps", true, "prefix each log line with a timestamp")
		logTimeFmt  = fs.String("log-time-format", logging.DefaultTimeFormat, "timestamp layout for log lines")
	)
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if *token == "" {
		// Keep the token out of the process table and shell history.
		*token = os.Getenv("TTYPAL_REMOTE_TOKEN")
	}
	if *relayURL == "" || *device == "" || *token == "" {
		fmt.Fprintln(stderr, "ttypal attach: --relay, --device and --token (or $TTYPAL_REMOTE_TOKEN) are required")
		return 2
	}
	if *mode != "rw" && *mode != "ro" {
		fmt.Fprintln(stderr, "ttypal attach: --mode must be rw or ro")
		return 2
	}

	sessionLabel := *sessionName
	if sessionLabel == "" {
		sessionLabel = sanitizeName(strings.ReplaceAll(*device, "/", "_"))
	}

	useTUI := decideTUI(*tuiFlag, *noTUI, *raw)
	if useTUI && !term.IsTerminal(int(os.Stdout.Fd())) {
		fmt.Fprintln(stderr, "ttypal attach: --tui requires a terminal")
		return 1
	}
	if !useTUI {
		hintRaw(*raw, stderr)
	}

	dial, err := link.NewTLSDialer(link.TLSConfig{
		URL:      *relayURL,
		CAFile:   *caFile,
		Insecure: *insecure,
	})
	if err != nil {
		fmt.Fprintf(stderr, "ttypal attach: %v\n", err)
		return 1
	}

	logTimeFormat := *logTimeFmt
	if !*logStamps {
		logTimeFormat = ""
	}
	logPath, logFile, err := openLog(logging.Config{
		Dir:             *logDir,
		Prefix:          "remote",
		Name:            sessionLabel,
		TimestampFormat: logTimeFormat,
		RotateBytes:     int64(*logRotateMB) << 20,
		MaxFiles:        *logKeep,
	})
	if err != nil {
		fmt.Fprintf(stderr, "ttypal attach: %v\n", err)
		return 1
	}
	defer logFile.Close()

	logWriter := io.Writer(stderr)
	if useTUI {
		debugPath := strings.TrimSuffix(logPath, ".log") + ".debug.log"
		if f, derr := os.OpenFile(debugPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600); derr == nil {
			defer f.Close()
			logWriter = f
		} else {
			logWriter = io.Discard
		}
	}
	logger := newLogger("info", logWriter)

	bootID := bridge.NewBootID()
	ring := ringbuf.New(8<<20, bootID)
	rcfg := remote.DefaultConfig()
	rcfg.DeviceID = *device
	rcfg.Token = *token
	rcfg.Mode = *mode
	rcfg.LastN = *lastN
	rcfg.Client = "ttypal " + version.Version
	src := remote.New(rcfg, dial, ring, logger)
	sess := session.New(ring, src, session.Options{LogWriter: logFile, Logger: logger})

	baseCtx, stopSignals := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stopSignals()
	ctx, cancel := context.WithCancel(baseCtx)
	defer cancel()
	if *duration > 0 {
		var stop context.CancelFunc
		ctx, stop = context.WithTimeout(ctx, *duration)
		defer stop()
	}

	fatalCh := make(chan error, 1)
	go func() {
		err := src.Run(ctx)
		if err == nil || errors.Is(err, context.Canceled) {
			return
		}
		var fatal *remote.FatalError
		if errors.As(err, &fatal) {
			select {
			case fatalCh <- err:
			default:
			}
			cancel()
		}
	}()
	go sess.Run(ctx)

	pub := newPublisher(ctx, nil, serial.DefaultConfig(), ring, sess, nil, bootID, version.Version, logger, *mode == "ro")
	// A remote attachment must not be re-published as a bridge device: that
	// would turn a read-only attachment into a writable one and add a second
	// writer to the board.
	pub.Disable()
	defer pub.Close()

	if !*noAPI {
		backend := &clientBackend{sess: sess, logPath: logPath, pub: pub}
		srv := api.New(backend, sessionLabel, *profileName, src.PortName(), 0, logger)
		if err := srv.Start(); err != nil {
			logger.Warn("control api disabled", "err", err)
		} else {
			defer srv.Close()
			logger.Info("control api ready", "socket", srv.SocketPath())
		}
	}

	logger.Info("remote session started", "device_id", *device, "relay", *relayURL, "mode", *mode, "log", logPath)

	// Subscribe from the start of the ring: the remote replay may already have
	// landed before the API finished starting, and Subscribe(0) would skip it.
	sub := sess.SubscribeFrom(0)
	defer sess.Unsubscribe(sub)

	if useTUI {
		m := newTUIModel(sess, pub, sub, "remote:"+*device, 0)
		if err := runTUI(m); err != nil {
			fmt.Fprintf(stderr, "ttypal attach: tui: %v\n", err)
			return 1
		}
		select {
		case err := <-fatalCh:
			fmt.Fprintf(stderr, "ttypal attach: %v\n", err)
			return 1
		default:
		}
		return 0
	}

	if *raw {
		restore := makeRaw(stderr)
		defer restore()
		startRawInput(sess, cancel, logger)
	}

	if !*follow && !*raw {
		<-ctx.Done()
		select {
		case err := <-fatalCh:
			fmt.Fprintf(stderr, "ttypal attach: %v\n", err)
			return 1
		default:
		}
		return 0
	}

	// A fatal attach error cancels the context and closes the session, so both
	// channels become ready: every exit path has to report it.
	fatalExit := func() int {
		select {
		case err := <-fatalCh:
			fmt.Fprintf(stderr, "ttypal attach: %v\n", err)
			return 1
		default:
			return 0
		}
	}

	for {
		select {
		case <-ctx.Done():
			return fatalExit()
		case <-sub.Done():
			return fatalExit()
		case ev := <-sub.C:
			if ev.Gap > 0 {
				fmt.Fprintf(stdout, "\r\n[ttypal] gap: lost %d bytes\r\n", ev.Gap)
			}
			if _, err := stdout.Write(ev.Data); err != nil {
				return 0
			}
		}
	}
}
