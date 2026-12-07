package app

import (
	"bytes"
	"context"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"syscall"

	"golang.org/x/term"

	"github.com/jpwong/ttypal-ai/internal/api"
	"github.com/jpwong/ttypal-ai/internal/bridge"
	"github.com/jpwong/ttypal-ai/internal/config"
	"github.com/jpwong/ttypal-ai/internal/link"
	"github.com/jpwong/ttypal-ai/internal/logging"
	"github.com/jpwong/ttypal-ai/internal/protocol"
	"github.com/jpwong/ttypal-ai/internal/pump"
	"github.com/jpwong/ttypal-ai/internal/ringbuf"
	"github.com/jpwong/ttypal-ai/internal/serial"
	"github.com/jpwong/ttypal-ai/internal/session"
	"github.com/jpwong/ttypal-ai/internal/version"
)

// quitByte is Ctrl-] in raw mode.
const quitByte = 0x1d

// RunClient implements `ttypal client`: a local serial session with follow,
// raw console, local log and an optional, runtime-toggleable bridge.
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
		follow      = fs.Bool("follow", true, "print RX bytes to stdout")
		raw         = fs.Bool("raw", false, "raw console: stdin -> serial, Ctrl-] quits")
		tuiFlag     = fs.Bool("tui", false, "force the full-screen TUI")
		noTUI       = fs.Bool("no-tui", false, "disable the TUI and use plain follow mode")
		duration    = fs.Duration("duration", 0, "exit after this duration (0=until Ctrl-C)")

		sessionName = fs.String("session", "", "session name for discovery (default: port)")
		profileName = fs.String("profile", "", "board profile for session discovery")
		share       = fs.String("share", "rw", "remote share mode: rw or ro")
		noAPI       = fs.Bool("no-api", false, "disable the local control socket")

		bridgeOn       = fs.Bool("bridge", false, "publish this session to a relay")
		bridgeRelay    = fs.String("bridge-relay", "", "relay URL for --bridge (tls://host:port)")
		bridgeDevice   = fs.String("bridge-device", "", "device id for --bridge")
		bridgeToken    = fs.String("bridge-token", "", "device token for --bridge (default: $TTYPAL_BRIDGE_TOKEN)")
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
	useTUI := decideTUI(*tuiFlag, *noTUI, *raw)
	if useTUI && !term.IsTerminal(int(os.Stdout.Fd())) {
		fmt.Fprintln(stderr, "ttypal client: --tui requires a terminal")
		return 1
	}
	if !useTUI {
		hintRaw(*raw, stderr)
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

	logWriter := io.Writer(stderr)
	if useTUI {
		// Never write slog output to the TUI screen.
		debugPath := strings.TrimSuffix(logPath, filepath.Ext(logPath)) + ".debug.log"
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

	go func() { _ = dev.Run(ctx) }()
	go sess.Run(ctx)

	bridgeTokenVal := *bridgeToken
	if bridgeTokenVal == "" {
		bridgeTokenVal = os.Getenv(config.TokenEnv)
	}
	bcfg, dial, err := bridgeConfigFromFlags(scfg, *bridgeRelay, *bridgeDevice, bridgeTokenVal, *bridgeCA, *bridgeInsecure)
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

	if !*noAPI {
		name := *sessionName
		if name == "" {
			name = sanitizeName(scfg.Port)
		}
		backend := &clientBackend{sess: sess, logPath: logPath, pub: pub}
		// Pass an empty port so the backend reports the resolved device name
		// instead of the literal "auto".
		srv := api.New(backend, name, *profileName, "", scfg.Baud, logger)
		if err := srv.Start(); err != nil {
			logger.Warn("control api disabled", "err", err)
		} else {
			defer srv.Close()
			logger.Info("control api ready", "socket", srv.SocketPath())
		}
	}

	logger.Info("session started", "port", scfg.Port, "baud", scfg.Baud, "log", logPath)

	sub := sess.Subscribe(*lastN)
	defer sess.Unsubscribe(sub)

	if useTUI {
		m := newTUIModel(sess, pub, sub, scfg.Port, scfg.Baud)
		if err := runTUI(m); err != nil {
			fmt.Fprintf(stderr, "ttypal client: tui: %v\n", err)
			return 1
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
		return 0
	}

	for {
		select {
		case <-ctx.Done():
			return 0
		case <-sub.Done():
			return 0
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

func bridgeConfigFromFlags(scfg serial.Config, relayURL, deviceID, token, caFile string, insecure bool) (*config.Config, link.Dialer, error) {
	if relayURL == "" && deviceID == "" && token == "" && caFile == "" {
		return nil, nil, nil
	}
	if relayURL == "" || deviceID == "" || token == "" {
		return nil, nil, fmt.Errorf("--bridge-relay, --bridge-device and --bridge-token must be used together")
	}
	cfg := config.Default()
	cfg.Serial = scfg
	cfg.Relay.URL = relayURL
	cfg.Relay.DeviceID = deviceID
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

func hintRaw(raw bool, stderr io.Writer) {
	if !raw && term.IsTerminal(int(os.Stdin.Fd())) {
		fmt.Fprintln(stderr, "hint: terminal detected; pass --raw to type into the device (Ctrl-] quits)")
	}
}

func makeRaw(stderr io.Writer) func() {
	if !term.IsTerminal(int(os.Stdin.Fd())) {
		return func() {}
	}
	oldState, err := term.MakeRaw(int(os.Stdin.Fd()))
	if err != nil {
		fmt.Fprintf(stderr, "raw mode: %v\n", err)
		return func() {}
	}
	fmt.Fprintf(stderr, "raw mode, Ctrl-] quits\r\n")
	return func() { _ = term.Restore(int(os.Stdin.Fd()), oldState) }
}

func startRawInput(sess *session.Session, cancel context.CancelFunc, logger *slog.Logger) {
	go func() {
		buf := make([]byte, 1024)
		for {
			n, err := os.Stdin.Read(buf)
			if n > 0 {
				chunk := buf[:n]
				quit := false
				if idx := bytes.IndexByte(chunk, quitByte); idx >= 0 {
					chunk = chunk[:idx]
					quit = true
				}
				if len(chunk) > 0 {
					// TX is never buffered or replayed: a command that cannot go
					// out now must fail, not arrive seconds later.
					if err := sess.Write(chunk); err != nil {
						logger.Error("serial write failed", "bytes", len(chunk), "err", err)
					}
				}
				if quit {
					cancel()
					return
				}
			}
			if err != nil {
				return
			}
		}
	}()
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

func sanitizeName(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_':
			b.WriteRune(r)
		default:
			b.WriteByte('_')
		}
	}
	if b.Len() == 0 {
		return "serial"
	}
	return b.String()
}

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
func (b *clientBackend) ConfigureBridge(relay, device, token, caFile string, insecure bool) error {
	return b.pub.Configure(relay, device, token, caFile, insecure)
}
func (b *clientBackend) ShareMode() string              { return b.pub.ShareMode() }
func (b *clientBackend) SetShareMode(mode string) error { return b.pub.SetShareMode(mode) }
