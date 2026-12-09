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

	"github.com/jpwong/ttypal-ai/internal/api"
	"github.com/jpwong/ttypal-ai/internal/bridge"
	"github.com/jpwong/ttypal-ai/internal/connections"
	"github.com/jpwong/ttypal-ai/internal/link"
	"github.com/jpwong/ttypal-ai/internal/logging"
	"github.com/jpwong/ttypal-ai/internal/remote"
	"github.com/jpwong/ttypal-ai/internal/ringbuf"
	"github.com/jpwong/ttypal-ai/internal/serial"
	"github.com/jpwong/ttypal-ai/internal/session"
	"github.com/jpwong/ttypal-ai/internal/version"
)

// RunAttach implements `ttypal attach`: a remote endpoint as a normal session
// (raw console, follow mode and local API).
func RunAttach(args []string, stdout, stderr io.Writer) int {
	args = reorderArgs(args, map[string]bool{
		"-relay": true, "-platform": true, "-endpoint": true, "-token": true,
		"-connection": true, "-connections": true,
		"-ca": true, "-ca-pem": true, "-server-name": true,
		"-mode": true, "-last-n": true, "-duration": true,
		"-session": true, "-log-dir": true,
		"-log-rotate-mb": true, "-log-keep": true, "-log-time-format": true,
		"-web": true, "-web-token": true, "-web-ready-fd": true, "-web-write": true,
	})
	fs := flag.NewFlagSet("ttypal attach", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var (
		relayURL   = fs.String("relay", "", "relay URL (tls://host:port)")
		platform   = fs.String("platform", "", "platform id")
		endpoint   = fs.String("endpoint", "", "endpoint id")
		token      = fs.String("token", "", "relay token")
		connection = fs.String("connection", "", "connection profile from connections.toml")
		connPath   = fs.String("connections", "", "path to connections.toml")
		caFile     = fs.String("ca", "", "CA bundle for the relay")
		caPEM      = fs.String("ca-pem", "", "inline CA PEM for the relay")
		serverName = fs.String("server-name", "", "TLS server name override")
		insecure   = fs.Bool("insecure", false, "skip relay certificate verification (testing only)")
		mode       = fs.String("mode", "rw", "attach mode: rw or ro")
		lastN      = fs.Uint64("last-n", 1<<20, "replay this many history bytes on first attach")
		raw        = fs.Bool("raw", false, "force the raw console (default when stdin and stdout are terminals)")
		headless   = fs.Bool("headless", false, "detach and keep the attachment running in the background (ttypal stop ends it)")
		duration   = fs.Duration("duration", 0, "exit after this duration (0=until Ctrl-C)")

		sessionName = fs.String("session", "", "session name for discovery (default: platform_endpoint)")
		noAPI       = fs.Bool("no-api", false, "disable the local control socket")
		webAddr     = fs.String("web", "", "serve a read-only browser console on this address (e.g. 127.0.0.1:7681, 0 = any free port)")
		webToken    = fs.String("web-token", "", "fixed browser console token (default: random per run)")
		webReadyFD  = fs.Int("web-ready-fd", -1, "write the console URL and token as one JSON line to this descriptor (POSIX)")
		webWrite    = fs.Bool("web-write", false, "allow typing from the browser console (default: read-only)")
		logDir      = fs.String("log-dir", "", "log directory")
		logRotateMB = fs.Int("log-rotate-mb", 10, "rotate the console log at this size in MiB (0=never)")
		logKeep     = fs.Int("log-keep", logging.DefaultMaxFiles, "number of rotated logs to keep (0=all)")
		logStamps   = fs.Bool("log-timestamps", true, "prefix each log line with a timestamp")
		logTimeFmt  = fs.String("log-time-format", logging.DefaultTimeFormat, "timestamp layout for log lines")
	)
	if err := fs.Parse(args); err != nil {
		return 2
	}

	connName := *connection
	if rest := fs.Args(); len(rest) > 0 {
		arg := strings.TrimSpace(rest[0])
		if p, e, ok := strings.Cut(arg, "/"); ok {
			if *platform == "" {
				*platform = p
			}
			if *endpoint == "" {
				*endpoint = e
			}
			if connName == "" {
				connName = p
			}
		} else {
			if connName == "" {
				connName = arg
			}
			if *platform == "" {
				*platform = arg
			}
		}
	}
	if *platform == "" && *connection != "" {
		*platform = *connection
	}
	if connName != "" && (*connection != "" || *relayURL == "") {
		doc, err := connections.Load(*connPath)
		if err != nil {
			fmt.Fprintf(stderr, "ttypal attach: %v\n", err)
			return 1
		}
		res, err := doc.Resolve(connName, *token, *relayURL, *caFile, "", *insecure)
		if err != nil {
			fmt.Fprintf(stderr, "ttypal attach: %v\n", err)
			return 1
		}
		*relayURL = res.URL
		*token = res.Token
		*caFile = res.CAFile
		if res.CAPEM != "" {
			*caPEM = res.CAPEM
		}
		if res.ServerName != "" {
			*serverName = res.ServerName
		}
		*insecure = res.Insecure
	}
	if *token == "" {
		// Keep the token out of the process table and shell history.
		*token = os.Getenv("TTYPAL_REMOTE_TOKEN")
	}
	if *relayURL == "" || *platform == "" || *endpoint == "" || *token == "" {
		fmt.Fprintln(stderr, "ttypal attach: --relay, --platform, --endpoint and --token (or $TTYPAL_REMOTE_TOKEN) are required")
		return 2
	}
	if *mode != "rw" && *mode != "ro" {
		fmt.Fprintln(stderr, "ttypal attach: --mode must be rw or ro")
		return 2
	}

	sessionLabel := *sessionName
	if sessionLabel == "" {
		sessionLabel = sanitizeName(*platform + "_" + *endpoint)
	}
	if info, live := api.LiveSession(sessionLabel); live && info.PID != os.Getpid() {
		fmt.Fprintf(stderr, "ttypal attach: session %q is already running (pid %d, endpoint %s); choose another --session\n",
			sessionLabel, info.PID, info.Port)
		return 1
	}
	if *headless && !headlessChild() {
		return startHeadless("attach", args, sessionLabel, *logDir, stdout, stderr)
	}
	if headlessChild() {
		// See RunClient: a detached child has no inherited ready descriptor.
		if *webReadyFD >= 0 {
			fmt.Fprintln(stderr, "ttypal attach: --web-ready-fd ignored in a headless child; use the parent's web= line")
		}
		*webReadyFD = -1
	}

	useRaw := *raw || (!*headless && interactiveTTY())

	dial, err := link.NewTLSDialer(link.TLSConfig{
		URL:        *relayURL,
		CAFile:     *caFile,
		CAPEM:      *caPEM,
		ServerName: *serverName,
		Insecure:   *insecure,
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

	logger := newLogger("info", stderr)

	bootID := bridge.NewBootID()
	ring := ringbuf.New(8<<20, bootID)
	rcfg := remote.DefaultConfig()
	rcfg.PlatformID = *platform
	rcfg.EndpointID = *endpoint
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

	backend := &clientBackend{sess: sess, logPath: logPath, pub: pub}

	// A remote attachment is read-only from the browser as well; the gateway
	// reads the same session hub the console and tail use. It starts before the
	// control API so the discovery file records its address in one write.
	var webURL, webBase, webCred string
	if *webAddr != "" {
		wsrv, err := startWebGateway(backend, *webAddr, *webToken, sessionLabel, 0, *webReadyFD, *webWrite, logger)
		if err != nil {
			fmt.Fprintf(stderr, "ttypal attach: %v\n", err)
			return 1
		}
		defer wsrv.Close()
		webBase, webCred = wsrv.URL(), wsrv.Token()
		webURL = wsrv.URLWithToken()
	}

	var socketPath string
	apiReady := false
	if !*noAPI {
		srv := api.New(backend, sessionLabel, src.PortName(), 0, logger)
		if webBase != "" {
			if err := srv.SetWeb(webBase, webCred); err != nil {
				fmt.Fprintf(stderr, "ttypal attach: %v\n", err)
				return 1
			}
		}
		if err := srv.Start(); err != nil {
			logger.Warn("control api disabled", "err", err)
		} else {
			defer srv.Close()
			socketPath = srv.SocketPath()
			apiReady = true
			logger.Info("control api ready", "socket", socketPath)
		}
	}

	logger.Info("remote session started", "platform", *platform, "endpoint", *endpoint, "relay", *relayURL, "mode", *mode, "log", logPath)

	// Subscribe from the start of the ring: the remote replay may already have
	// landed before the API finished starting, and Subscribe(0) would skip it.
	sub := sess.SubscribeFrom(0)
	defer sess.Unsubscribe(sub)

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

	if *headless {
		if !*noAPI && !apiReady {
			writeHeadlessStatus(headlessStatus{
				OK:      false,
				Session: sessionLabel,
				Error:   "control api did not start; see the daemon log",
				Log:     logPath,
			})
			return 1
		}
		writeHeadlessStatus(headlessStatus{
			OK:      true,
			Session: sessionLabel,
			Port:    src.PortName(),
			Socket:  socketPath,
			Log:     logPath,
			Web:     webURL,
		})
		<-ctx.Done()
		return fatalExit()
	}

	if useRaw {
		runRawConsole(ctx, cancel, sess, sub, stdout, stderr, logger)
		return fatalExit()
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
