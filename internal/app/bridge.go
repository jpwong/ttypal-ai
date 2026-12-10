// Package app contains the command entry points for the unified ttypal
// binary (bridge/client/relay).
package app

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"runtime"
	"strings"
	"syscall"

	"github.com/jpwong/ttypal-ai/internal/bridge"
	"github.com/jpwong/ttypal-ai/internal/config"
	"github.com/jpwong/ttypal-ai/internal/connections"
	"github.com/jpwong/ttypal-ai/internal/link"
	"github.com/jpwong/ttypal-ai/internal/logging"
	"github.com/jpwong/ttypal-ai/internal/platform"
	"github.com/jpwong/ttypal-ai/internal/protocol"
	"github.com/jpwong/ttypal-ai/internal/pump"
	"github.com/jpwong/ttypal-ai/internal/ringbuf"
	"github.com/jpwong/ttypal-ai/internal/serial"
	"github.com/jpwong/ttypal-ai/internal/version"
)

// RunBridge implements `ttypal bridge`.
func RunBridge(args []string, stdout, stderr io.Writer) int {
	args = reorderArgs(args, map[string]bool{
		"-config": true, "-connection": true, "-connections": true,
		"-port": true, "-baud": true, "-relay": true, "-token": true,
		"-ca": true, "-platform": true, "-endpoint": true,
		"-log-level": true, "-log-dir": true,
	})
	fs := flag.NewFlagSet("ttypal bridge", flag.ContinueOnError)
	fs.SetOutput(stderr)

	var (
		showVersion = fs.Bool("version", false, "print version and exit")
		diagnose    = fs.Bool("diagnose", false, "print diagnostics and exit")
		configPath  = fs.String("config", "", "path to the bridge TOML config")
		connection  = fs.String("connection", "", "connection profile from connections.toml")
		connPath    = fs.String("connections", "", "path to connections.toml")
		port        = fs.String("port", "", `serial port ("auto" or e.g. COM7)`)
		baud        = fs.Int("baud", 0, "override serial baud rate")
		relayURL    = fs.String("relay", "", "override relay URL (tls://host:port)")
		token       = fs.String("token", "", "override relay token")
		caFile      = fs.String("ca", "", "override CA bundle")
		platformID  = fs.String("platform", "", "override platform id")
		endpointID  = fs.String("endpoint", "", "override endpoint id")
		logLevel    = fs.String("log-level", "", "override log level (debug/info/warn/error)")
		logDir      = fs.String("log-dir", "", "override log directory")
		insecure    = fs.Bool("insecure", false, "skip relay certificate verification (testing only)")
	)
	if err := fs.Parse(args); err != nil {
		return 2
	}

	if *showVersion {
		fmt.Fprintf(stdout, "ttypal bridge %s (protocol %d)\n", version.Version, protocol.Version)
		return 0
	}

	cfg, cfgErr := config.Read(*configPath)
	if cfgErr == nil {
		config.ApplyEnv(&cfg)
		if *port != "" {
			cfg.Serial.Port = *port
		}
		if *baud > 0 {
			cfg.Serial.Baud = *baud
		}
		if *relayURL != "" {
			cfg.Relay.URL = *relayURL
		}
		if *token != "" {
			cfg.Relay.Token = *token
		}
		if *platformID != "" {
			cfg.Platform.ID = *platformID
		}
		if *endpointID != "" {
			cfg.Endpoint.ID = *endpointID
		}
		if *logLevel != "" {
			cfg.Log.Level = *logLevel
		}
		if *logDir != "" {
			cfg.Log.Dir = *logDir
		}
		if *insecure {
			cfg.Relay.Insecure = true
		}
		if *caFile != "" {
			cfg.Relay.CAFile = *caFile
		}

		connName := *connection
		if rest := fs.Args(); len(rest) > 0 {
			arg := strings.TrimSpace(rest[0])
			if platform, endpoint, ok := strings.Cut(arg, "/"); ok {
				if *platformID == "" {
					cfg.Platform.ID = platform
				}
				if *endpointID == "" {
					cfg.Endpoint.ID = endpoint
				}
				if connName == "" {
					connName = platform
				}
			} else {
				if connName == "" {
					connName = arg
				}
			}
		}
		connPlatform := ""
		if connName != "" && (*connection != "" || *relayURL == "") {
			doc, err := connections.Load(*connPath)
			if err != nil {
				cfgErr = err
			} else {
				res, err := doc.Resolve(connName, *token, *relayURL, *caFile, "", *insecure)
				if err != nil {
					cfgErr = err
				} else {
					connPlatform = res.Platform
					cfg.Relay.URL = res.URL
					if res.Token != "" {
						cfg.Relay.Token = res.Token
					}
					cfg.Relay.CAFile = res.CAFile
					cfg.Relay.CAPEM = res.CAPEM
					cfg.Relay.ServerName = res.ServerName
					cfg.Relay.Insecure = res.Insecure
				}
			}
		}
		if cfg.Platform.ID == "" {
			// The profile carries the platform from its invite. The connection
			// name is only a fallback for invites minted before that field
			// existed, or for profiles written by hand.
			if connPlatform != "" {
				cfg.Platform.ID = connPlatform
			} else if connName != "" {
				cfg.Platform.ID = connName
			}
		}
		if cfgErr == nil {
			cfgErr = cfg.Validate()
		}
	}

	if *diagnose {
		printDiagnose(stdout, cfg, cfgErr, *configPath)
		if cfgErr != nil {
			return 1
		}
		return 0
	}
	if cfgErr != nil {
		fmt.Fprintf(stderr, "ttypal bridge: %v\n", cfgErr)
		return 1
	}

	logOut := io.Writer(stderr)
	if cfg.Log.Dir != "" {
		// The bridge stays headless on a tester PC, so keep a rotated file in
		// addition to stderr. slog supplies its own timestamps, so the writer
		// stays in raw mode.
		lw, err := logging.Open(logging.Config{
			Dir:         cfg.Log.Dir,
			Prefix:      "bridge",
			Name:        cfg.Platform.ID + "_" + cfg.Endpoint.ID,
			RotateBytes: int64(cfg.Log.MaxSizeMB) << 20,
			MaxFiles:    cfg.Log.MaxFiles,
		})
		if err != nil {
			fmt.Fprintf(stderr, "ttypal bridge: %v\n", err)
			return 1
		}
		defer func() { _ = lw.Close() }()
		logOut = io.MultiWriter(stderr, lw)
	}
	logger := newLogger(cfg.Log.Level, logOut)
	for _, w := range cfg.Warnings {
		logger.Warn("config warning", "detail", w)
	}
	if cfg.Relay.Insecure {
		logger.Warn("relay TLS verification is disabled (insecure); do not use this in production")
	}
	if restore, err := platform.SetTimerResolution(1); err != nil {
		logger.Warn("could not raise timer resolution", "err", err)
	} else {
		defer restore()
	}

	dial, err := link.NewTLSDialer(link.TLSConfig{
		URL:        cfg.Relay.URL,
		CAFile:     cfg.Relay.CAFile,
		CAPEM:      cfg.Relay.CAPEM,
		ServerName: cfg.Relay.ServerName,
		Insecure:   cfg.Relay.Insecure,
	})
	if err != nil {
		logger.Error("relay configuration invalid", "err", err)
		return 1
	}

	bootID := bridge.NewBootID()
	ring := ringbuf.New(cfg.Buffer.HistoryBytes, bootID)

	var rt *bridge.Runtime
	dev := pump.New(
		func() (pump.Port, string, error) { return serial.OpenNamed(cfg.Serial) },
		ring,
		pump.DefaultConfig(),
		logger,
		func(st pump.Status) {
			if rt != nil {
				rt.OnSerialStatus(st)
			}
		},
	)
	rt = bridge.New(cfg, ring, dev, dial, bootID, version.Version, logger)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	logger.Info("bridge starting",
		"platform", cfg.Platform.ID,
		"endpoint", cfg.Endpoint.ID,
		"relay", cfg.Relay.URL,
		"port", cfg.Serial.Port,
		"baud", cfg.Serial.Baud,
		"history_bytes", cfg.Buffer.HistoryBytes,
	)

	pumpErr := make(chan error, 1)
	go func() {
		err := dev.Run(ctx)
		if err != nil && !errors.Is(err, context.Canceled) {
			// The pump exhausted its reopen attempts: stop the relay side and
			// let the process exit instead of holding a dead serial port.
			pumpErr <- err
			stop()
		}
	}()
	if err := rt.Run(ctx); err != nil && !errors.Is(err, context.Canceled) {
		logger.Error("bridge stopped", "err", err)
		return 1
	}
	select {
	case err := <-pumpErr:
		logger.Error("serial port unavailable", "err", err)
		return 1
	default:
	}
	return 0
}

func newLogger(level string, w io.Writer) *slog.Logger {
	var lvl slog.Level
	switch strings.ToLower(strings.TrimSpace(level)) {
	case "debug":
		lvl = slog.LevelDebug
	case "warn", "warning":
		lvl = slog.LevelWarn
	case "error":
		lvl = slog.LevelError
	default:
		lvl = slog.LevelInfo
	}
	return slog.New(slog.NewTextHandler(w, &slog.HandlerOptions{Level: lvl}))
}

func printDiagnose(w io.Writer, cfg config.Config, cfgErr error, configPath string) {
	fmt.Fprintf(w, "ttypal bridge %s\n", version.Version)
	fmt.Fprintf(w, "protocol: %d (max frame %d bytes)\n", protocol.Version, protocol.MaxFrameSize())
	fmt.Fprintf(w, "os/arch: %s/%s\n", runtime.GOOS, runtime.GOARCH)

	// Report the path that was actually used, not the default lookup result.
	effective := configPath
	if effective == "" {
		effective = config.DefaultPath()
	}
	state := "missing"
	if _, err := os.Stat(effective); err == nil {
		state = "found"
	}
	fmt.Fprintf(w, "config: %s (%s)\n", effective, state)
	if cfgErr != nil {
		fmt.Fprintf(w, "config error: %v\n", cfgErr)
	}
	tokenState := "unset"
	if strings.TrimSpace(cfg.Relay.Token) != "" {
		tokenState = "set"
	}
	fmt.Fprintf(w, "relay: %s (platform=%s endpoint=%s ca=%s server_name=%s insecure=%v token=%s)\n",
		cfg.Relay.URL, cfg.Platform.ID, cfg.Endpoint.ID, cfg.Relay.CAFile, cfg.Relay.ServerName, cfg.Relay.Insecure, tokenState)
	fmt.Fprintf(w, "serial: port=%s baud=%d %d%s%d flow=%s dtr=%v rts=%v\n",
		cfg.Serial.Port, cfg.Serial.Baud, cfg.Serial.DataBits,
		strings.ToUpper(cfg.Serial.Parity), cfg.Serial.StopBits, cfg.Serial.Flow,
		cfg.Serial.DTR, cfg.Serial.RTS)
	fmt.Fprintf(w, "buffer: history=%d bytes max_data=%d max_replay=%d\n",
		cfg.Buffer.HistoryBytes, cfg.Buffer.MaxDataBytes, cfg.Buffer.MaxReplayBytes)
	for _, warn := range cfg.Warnings {
		fmt.Fprintf(w, "warning: %s\n", warn)
	}

	infos, err := serial.List()
	if err != nil {
		fmt.Fprintf(w, "ports: enumerate failed: %v\n", err)
		return
	}
	if len(infos) == 0 {
		fmt.Fprintln(w, "ports: none detected")
	} else {
		fmt.Fprintln(w, "ports:")
		for _, in := range infos {
			usb := "no"
			if in.IsUSB {
				usb = "yes"
			}
			fmt.Fprintf(w, "  %-8s usb=%s vid=%s pid=%s sn=%s product=%q\n",
				in.Name, usb, in.VID, in.PID, in.SerialNumber, in.Product)
		}
	}
	if name, err := serial.Select(infos, cfg.Serial); err != nil {
		fmt.Fprintf(w, "select: no port (%v)\n", err)
	} else {
		fmt.Fprintf(w, "select: %s\n", name)
	}
}
