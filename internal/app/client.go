package app

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"sync/atomic"
	"syscall"
	"time"

	"gitlab.gz.cvte.cn/lubo/system/ttypal/internal/api"
	"gitlab.gz.cvte.cn/lubo/system/ttypal/internal/bridge"
	"gitlab.gz.cvte.cn/lubo/system/ttypal/internal/config"
	"gitlab.gz.cvte.cn/lubo/system/ttypal/internal/connections"
	"gitlab.gz.cvte.cn/lubo/system/ttypal/internal/launcher"
	"gitlab.gz.cvte.cn/lubo/system/ttypal/internal/link"
	"gitlab.gz.cvte.cn/lubo/system/ttypal/internal/logging"
	"gitlab.gz.cvte.cn/lubo/system/ttypal/internal/protocol"
	"gitlab.gz.cvte.cn/lubo/system/ttypal/internal/pump"
	"gitlab.gz.cvte.cn/lubo/system/ttypal/internal/ringbuf"
	"gitlab.gz.cvte.cn/lubo/system/ttypal/internal/serial"
	"gitlab.gz.cvte.cn/lubo/system/ttypal/internal/session"
	"gitlab.gz.cvte.cn/lubo/system/ttypal/internal/version"
)

// RunClient implements `ttypal client`: a local serial session with a raw
// console, follow mode, local log and an optional, runtime-toggleable bridge.
func RunClient(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("ttypal client", flag.ContinueOnError)
	fs.SetOutput(stderr)

	var (
		showVersion = fs.Bool("version", false, "print version and exit")
		port        = fs.String("port", "auto", `serial port ("auto" or e.g. COM5)`)
		baud        = fs.Int("baud", 1500000, "baud rate")
		vid         = fs.String("vid", "", "USB VID filter for auto selection")
		pid         = fs.String("pid", "", "USB PID filter for auto selection")
		serialNum   = fs.String("serial", "", "USB serial number filter for auto selection")
		logDir      = fs.String("log-dir", "", "log directory (default: platform log dir)")
		logRotateMB = fs.Int("log-rotate-mb", 10, "rotate the console log at this size in MiB (0=never)")
		logKeep     = fs.Int("log-keep", logging.DefaultMaxFiles, "number of rotated logs to keep (0=all)")
		logStamps   = fs.Bool("log-timestamps", true, "prefix each log line with a timestamp")
		logTimeFmt  = fs.String("log-time-format", logging.DefaultTimeFormat, "timestamp layout for log lines")
		lastN       = fs.Uint64("last-n", 0, "replay this many history bytes on start (0=live only)")
		raw         = fs.Bool("raw", false, "force the raw console (default when stdin and stdout are terminals)")
		headless    = fs.Bool("headless", false, "detach and keep the session running in the background (ttypal stop ends it)")
		duration    = fs.Duration("duration", 0, "exit after this duration (0=until Ctrl-C)")

		sessionName = fs.String("session", "", "session name for discovery (default: port)")
		share       = fs.String("share", "rw", "remote share mode: rw or ro")
		noAPI       = fs.Bool("no-api", false, "disable the local control socket")

		webAddr    = fs.String("web", "", "serve a read-only browser console on this address (e.g. 127.0.0.1:7681, 0 = any free port)")
		webToken   = fs.String("web-token", "", "fixed browser console token (default: random per run)")
		webReadyFD = fs.Int("web-ready-fd", -1, "write the console URL and token as one JSON line to this descriptor (POSIX)")
		webWrite   = fs.Bool("web-write", false, "allow typing from the browser console (default: read-only)")

		bridgeOn       = fs.Bool("bridge", false, "publish this session to a relay")
		bridgeRelay    = fs.String("bridge-relay", "", "relay URL for --bridge (tls://host:port)")
		bridgePlatform = fs.String("bridge-platform", "", "platform id for --bridge")
		bridgeEndpoint = fs.String("bridge-endpoint", "", "endpoint id for --bridge")
		bridgeToken    = fs.String("bridge-token", "", "relay token for --bridge (default: $TTYPAL_BRIDGE_TOKEN)")
		bridgeConn     = fs.String("bridge-connection", "", "connection profile for --bridge")
		connPath       = fs.String("connections", "", "path to connections.toml")
		bridgeCA       = fs.String("bridge-ca", "", "CA bundle for --bridge")
		bridgeInsecure = fs.Bool("bridge-insecure", false, "skip relay certificate verification (testing only)")
	)
	if err := fs.Parse(args); err != nil {
		return 2
	}

	if *showVersion {
		fmt.Fprintf(stdout, "ttypal client %s (protocol %d)\n", version.Version, protocol.Version)
		return 0
	}
	if *share != "rw" && *share != "ro" {
		fmt.Fprintln(stderr, "ttypal client: --share must be rw or ro")
		return 2
	}
	if headlessChild() {
		// A detached child does not inherit the parent's extra descriptors, so
		// writing the ready line there would fail or, worse, hit an unrelated
		// inherited file. The parent reports the URL from the status file.
		if *webReadyFD >= 0 {
			fmt.Fprintln(stderr, "ttypal client: --web-ready-fd ignored in a headless child; use the parent's web= line")
		}
		*webReadyFD = -1
	}

	scfg := serial.DefaultConfig()
	scfg.Port = *port
	scfg.Baud = *baud
	scfg.VID = *vid
	scfg.PID = *pid
	scfg.SerialNumber = *serialNum

	sessionLabel := *sessionName
	if sessionLabel == "" {
		sessionLabel = scfg.Port
	}
	apiName := *sessionName
	if apiName == "" {
		apiName = sanitizeName(scfg.Port)
	}
	if info, live := api.LiveSession(apiName); live && info.PID != os.Getpid() {
		fmt.Fprintf(stderr, "ttypal client: session %q is already running (pid %d, port %s); choose another --session\n",
			apiName, info.PID, info.Port)
		return 1
	}
	if *headless && !headlessChild() {
		return startHeadless("client", args, sessionLabel, *logDir, stdout, stderr)
	}
	useRaw := *raw || (!*headless && interactiveTTY())

	logTimeFormat := *logTimeFmt
	if !*logStamps {
		logTimeFormat = ""
	}
	logPath, logFile, err := openLog(logging.Config{
		Dir:             *logDir,
		Prefix:          "client",
		Name:            sessionLabel,
		TimestampFormat: logTimeFormat,
		RotateBytes:     int64(*logRotateMB) << 20,
		MaxFiles:        *logKeep,
	})
	if err != nil {
		fmt.Fprintf(stderr, "ttypal client: %v\n", err)
		return 1
	}
	defer logFile.Close()

	logger := newLogger("info", stderr)

	bootID := bridge.NewBootID()
	ring := ringbuf.New(8<<20, bootID)
	// The pump is created before the publisher exists, so status callbacks go
	// through an atomic pointer to the publisher that forwards them to the
	// bridge runtime (and remembers the latest state for a later start).
	var pubRef atomic.Pointer[publisher]
	dev := pump.New(
		func() (pump.Port, string, error) { return serial.OpenNamed(scfg) },
		ring,
		pump.DefaultConfig(),
		logger,
		func(st pump.Status) {
			if p := pubRef.Load(); p != nil {
				p.OnSerialStatus(st)
			}
		},
	)
	sess := session.New(ring, dev, session.Options{
		LogWriter: logFile,
		Logger:    logger,
	})

	baseCtx, stopSignals := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stopSignals()
	ctx, cancel := context.WithCancel(baseCtx)
	defer cancel()
	if *duration > 0 {
		var stop context.CancelFunc
		ctx, stop = context.WithTimeout(ctx, *duration)
		defer stop()
	}

	// The pump gives up after a bounded number of reopen attempts. Carry that
	// fatal error into the session loop so the process exits instead of
	// lingering with a dead serial port.
	pumpErr := make(chan error, 1)
	go func() {
		err := dev.Run(ctx)
		if err != nil && !errors.Is(err, context.Canceled) {
			pumpErr <- err
			cancel()
		}
	}()
	go sess.Run(ctx)

	bridgeTokenVal := *bridgeToken
	if bridgeTokenVal == "" {
		bridgeTokenVal = os.Getenv(config.TokenEnv)
	}
	if *bridgeConn != "" {
		if *bridgePlatform == "" {
			*bridgePlatform = *bridgeConn
		}
		doc, err := connections.Load(*connPath)
		if err != nil {
			fmt.Fprintf(stderr, "ttypal client: %v\n", err)
			return 1
		}
		res, err := doc.Resolve(*bridgeConn, bridgeTokenVal, *bridgeRelay, *bridgeCA, "", *bridgeInsecure)
		if err != nil {
			fmt.Fprintf(stderr, "ttypal client: %v\n", err)
			return 1
		}
		*bridgeRelay = res.URL
		bridgeTokenVal = res.Token
		*bridgeCA = res.CAFile
		*bridgeInsecure = res.Insecure
	}
	bcfg, dial, err := bridgeConfigFromFlags(scfg, *bridgeRelay, *bridgePlatform, *bridgeEndpoint, bridgeTokenVal, *bridgeCA, *bridgeInsecure)
	if err != nil {
		fmt.Fprintf(stderr, "ttypal client: %v\n", err)
		return 1
	}
	pub := newPublisher(ctx, bcfg, scfg, ring, sess, dial, bootID, version.Version, logger, *share == "ro")
	pubRef.Store(pub)
	defer pub.Close()

	if *bridgeOn {
		if err := pub.SetEnabled(true); err != nil {
			fmt.Fprintf(stderr, "ttypal client: %v\n", err)
			return 1
		}
	}

	sessionLabel = apiName
	backend := &clientBackend{sess: sess, logPath: logPath, pub: pub}

	// The browser console is a subscriber like the raw console and tail: it
	// reads the session hub directly, so it works with --no-api as well. Start
	// it before the control API so the discovery file records its address in
	// one write instead of rewriting the file later.
	var webURL, webBase, webCred string
	if *webAddr != "" {
		wsrv, err := startWebGateway(backend, *webAddr, *webToken, sessionLabel, scfg.Baud, *webReadyFD, *webWrite, logger)
		if err != nil {
			fmt.Fprintf(stderr, "ttypal client: %v\n", err)
			return 1
		}
		defer wsrv.Close()
		webBase, webCred = wsrv.URL(), wsrv.Token()
		webURL = wsrv.URLWithToken()
	}

	var socketPath string
	apiReady := false
	if !*noAPI {
		// Pass an empty port so the backend reports the resolved device name
		// instead of the literal "auto".
		srv := api.New(backend, sessionLabel, "", scfg.Baud, logger)
		if webBase != "" {
			if err := srv.SetWeb(webBase, webCred); err != nil {
				fmt.Fprintf(stderr, "ttypal client: %v\n", err)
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

	logger.Info("session started", "port", scfg.Port, "baud", scfg.Baud, "log", logPath)

	sub := sess.Subscribe(*lastN)
	defer sess.Unsubscribe(sub)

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
		// Fail fast instead of leaving a detached process that retries a busy or
		// missing port forever.
		deadline := time.Now().Add(5 * time.Second)
		for dev.PortName() == "" && time.Now().Before(deadline) {
			time.Sleep(50 * time.Millisecond)
		}
		if dev.PortName() == "" {
			writeHeadlessStatus(headlessStatus{
				OK:      false,
				Session: sessionLabel,
				Error:   "serial port " + scfg.Port + " did not open (busy or missing)",
				Log:     logPath,
			})
			return 1
		}
		writeHeadlessStatus(headlessStatus{
			OK:      true,
			Session: sessionLabel,
			Port:    dev.PortName(),
			Socket:  socketPath,
			Log:     logPath,
			Web:     webURL,
		})
		<-ctx.Done()
	} else if useRaw {
		runRawConsole(ctx, cancel, sess, sub, stdout, stderr, logger)
	} else {
	follow:
		for {
			select {
			case <-ctx.Done():
				break follow
			case <-sub.Done():
				break follow
			case ev := <-sub.C:
				if ev.Gap > 0 {
					fmt.Fprintf(stdout, "\r\n[ttypal] gap: lost %d bytes\r\n", ev.Gap)
				}
				if _, err := stdout.Write(ev.Data); err != nil {
					break follow
				}
			}
		}
	}

	select {
	case err := <-pumpErr:
		fmt.Fprintf(stderr, "ttypal client: %v\n", err)
		return 1
	default:
		return 0
	}
}

func bridgeConfigFromFlags(scfg serial.Config, relayURL, platformID, endpointID, token, caFile string, insecure bool) (*config.Config, link.Dialer, error) {
	if relayURL == "" && platformID == "" && endpointID == "" && token == "" && caFile == "" {
		return nil, nil, nil
	}
	if relayURL == "" || platformID == "" || endpointID == "" || token == "" {
		return nil, nil, fmt.Errorf("--bridge-relay, --bridge-platform, --bridge-endpoint and --bridge-token must be used together")
	}
	cfg := config.Default()
	cfg.Serial = scfg
	cfg.Platform.ID = platformID
	cfg.Endpoint.ID = endpointID
	cfg.Relay.URL = relayURL
	cfg.Relay.Token = token
	cfg.Relay.CAFile = caFile
	cfg.Relay.Insecure = insecure
	if err := cfg.Validate(); err != nil {
		return nil, nil, err
	}
	dial, err := link.NewTLSDialer(link.TLSConfig{
		URL:      cfg.Relay.URL,
		CAFile:   cfg.Relay.CAFile,
		Insecure: cfg.Relay.Insecure,
	})
	if err != nil {
		return nil, nil, err
	}
	return &cfg, dial, nil
}

func openLog(cfg logging.Config) (string, *logging.Writer, error) {
	if cfg.Dir == "" {
		cfg.Dir = defaultLogDir()
	}
	cfg.Name = sanitizeName(cfg.Name)
	w, err := logging.Open(cfg)
	if err != nil {
		return "", nil, err
	}
	return w.Path(), w, nil
}

func defaultLogDir() string {
	switch runtime.GOOS {
	case "windows":
		if d := os.Getenv("LOCALAPPDATA"); d != "" {
			return filepath.Join(d, "ttypal", "logs")
		}
	case "darwin":
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, "Library", "Logs", "ttypal")
		}
	default:
		if d := os.Getenv("XDG_STATE_HOME"); d != "" {
			return filepath.Join(d, "ttypal", "logs")
		}
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, ".local", "state", "ttypal", "logs")
		}
	}
	return "ttypal-logs"
}

func sanitizeName(s string) string { return launcher.SanitizeName(s) }

// clientBackend adapts a session and publisher to the local API.
type clientBackend struct {
	sess    *session.Session
	logPath string
	pub     *publisher
}

// Write forwards TX once. Retrying would deliver a command seconds after the
// user typed it, which the design explicitly rejects.
func (b *clientBackend) Write(p []byte) error { return b.sess.Write(p) }

func (b *clientBackend) Stats() ringbuf.Stats { return b.sess.Stats() }
func (b *clientBackend) PortName() string     { return b.sess.PortName() }
func (b *clientBackend) LogPath() string      { return b.logPath }

func (b *clientBackend) SubscribeFrom(seq uint64) *session.Subscriber {
	return b.sess.SubscribeFrom(seq)
}

func (b *clientBackend) Unsubscribe(sub *session.Subscriber) { b.sess.Unsubscribe(sub) }

func (b *clientBackend) BridgeStatus() api.BridgeStatus { return b.pub.Status() }
func (b *clientBackend) SetBridge(on bool) error        { return b.pub.SetEnabled(on) }
func (b *clientBackend) ConfigureBridge(relay, platform, endpoint, token, caFile string, insecure bool) error {
	return b.pub.Configure(relay, platform, endpoint, token, caFile, insecure)
}
func (b *clientBackend) ShareMode() string              { return b.pub.ShareMode() }
func (b *clientBackend) SetShareMode(mode string) error { return b.pub.SetShareMode(mode) }
