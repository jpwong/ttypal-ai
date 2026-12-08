package app

import (
	"context"
	"crypto/tls"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"os"
	"os/signal"
	"runtime"
	"strconv"
	"syscall"

	"github.com/jpwong/ttypal-ai/internal/protocol"
	"github.com/jpwong/ttypal-ai/internal/relay"
	"github.com/jpwong/ttypal-ai/internal/version"
)

// RunRelay implements `ttypal relay`. Only Linux is supported for this role.
func RunRelay(args []string, stdout, stderr io.Writer) int {
	if len(args) > 0 && args[0] == "invite" {
		return RunRelayInvite(args[1:], stdout, stderr)
	}
	fs := flag.NewFlagSet("ttypal relay", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() {
		fmt.Fprintln(stderr, "usage: ttypal relay [flags]")
		fmt.Fprintln(stderr, "       ttypal relay invite --credential NAME [flags]")
		fs.PrintDefaults()
	}

	var (
		showVersion = fs.Bool("version", false, "print version and exit")
		diagnose    = fs.Bool("diagnose", false, "print diagnostics and exit")
		configPath  = fs.String("config", "", "path to relay.toml")
		listenAddr  = fs.String("listen", "", "override listen host:port")
		tokensFile  = fs.String("tokens", "", "override tokens.toml path")
		certFile    = fs.String("cert", "", "override TLS certificate path")
		keyFile     = fs.String("key", "", "override TLS key path")
		logLevel    = fs.String("log-level", "", "override log level")
	)
	if err := fs.Parse(args); err != nil {
		return 2
	}

	if *showVersion {
		fmt.Fprintf(stdout, "ttypal relay %s (protocol %d)\n", version.Version, protocol.Version)
		return 0
	}

	cfg, err := relay.Load(*configPath)
	if err != nil {
		fmt.Fprintf(stderr, "ttypal relay: %v\n", err)
		return 1
	}
	if *listenAddr != "" {
		addr, err := relay.ParseAddr(*listenAddr)
		if err != nil {
			fmt.Fprintf(stderr, "ttypal relay: %v\n", err)
			return 1
		}
		host, port, _ := net.SplitHostPort(addr)
		cfg.Listen.Host = host
		if p, err := strconv.Atoi(port); err == nil {
			cfg.Listen.Port = p
		}
	}
	if *tokensFile != "" {
		cfg.Auth.TokensFile = *tokensFile
	}
	if *certFile != "" {
		cfg.Listen.TLSCert = *certFile
	}
	if *keyFile != "" {
		cfg.Listen.TLSKey = *keyFile
	}
	if *logLevel != "" {
		cfg.Log.Level = *logLevel
	}
	if err := cfg.Validate(); err != nil {
		fmt.Fprintf(stderr, "ttypal relay: %v\n", err)
		return 1
	}

	tokens, err := relay.LoadTokens(cfg.Auth.TokensFile)
	if err != nil {
		fmt.Fprintf(stderr, "ttypal relay: %v\n", err)
		return 1
	}

	if *diagnose {
		printRelayDiagnose(stdout, cfg, tokens)
		return 0
	}

	logger := newLogger(cfg.Log.Level, stderr)
	if runtime.GOOS != "linux" {
		logger.Warn("relay is only supported on Linux", "os", runtime.GOOS)
	}
	for _, w := range cfg.Warnings {
		logger.Warn("config warning", "detail", w)
	}
	if fi, err := os.Stat(cfg.Auth.TokensFile); err == nil && runtime.GOOS != "windows" {
		if fi.Mode().Perm()&0o077 != 0 {
			logger.Warn("tokens file is readable by group/other; it must be 0600",
				"path", cfg.Auth.TokensFile, "mode", fi.Mode().Perm().String())
		}
	}
	if cfg.Log.File != "" {
		f, err := os.OpenFile(cfg.Log.File, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
		if err != nil {
			logger.Error("open log file", "path", cfg.Log.File, "err", err)
			return 1
		}
		defer f.Close()
		logger = newLogger(cfg.Log.Level, io.MultiWriter(stderr, f))
	}
	if cfg.Log.Audit {
		logger.Info("audit logging enabled")
	}

	cert, err := tls.LoadX509KeyPair(cfg.Listen.TLSCert, cfg.Listen.TLSKey)
	if err != nil {
		logger.Error("load TLS key pair", "err", err)
		return 1
	}
	ln, err := net.Listen("tcp", cfg.Addr())
	if err != nil {
		logger.Error("listen", "addr", cfg.Addr(), "err", err)
		return 1
	}
	tlsLn := tls.NewListener(ln, &tls.Config{
		Certificates: []tls.Certificate{cert},
		MinVersion:   tls.VersionTLS12,
	})

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	srv := relay.New(cfg, tokens, logger)
	logger.Info("relay listening", "addr", cfg.Addr(), "credentials", len(tokens.Credentials))
	if err := srv.Serve(ctx, tlsLn); err != nil && !errors.Is(err, context.Canceled) {
		logger.Error("relay stopped", "err", err)
		return 1
	}
	return 0
}

func printRelayDiagnose(w io.Writer, cfg relay.Config, tokens relay.Tokens) {
	fmt.Fprintf(w, "ttypal relay %s\n", version.Version)
	fmt.Fprintf(w, "os/arch: %s/%s\n", runtime.GOOS, runtime.GOARCH)
	fmt.Fprintf(w, "listen: %s (tls cert=%s key=%s)\n", cfg.Addr(), cfg.Listen.TLSCert, cfg.Listen.TLSKey)
	fmt.Fprintf(w, "tokens: %s (credentials=%d)\n", cfg.Auth.TokensFile, len(tokens.Credentials))
	fmt.Fprintf(w, "limits: heartbeat=%ds timeout=%ds lease=%ds queue=%d max_frame=%d max_replay=%d max_connections=%d\n",
		cfg.Limits.HeartbeatS, cfg.Limits.HeartbeatTimeoutS, cfg.Limits.LeaseTTLS,
		cfg.Limits.ClientQueueBytes, cfg.Limits.MaxFrame, cfg.Limits.MaxReplayBytes, cfg.Limits.MaxConnections)
	fmt.Fprintf(w, "log: level=%s file=%q audit=%v\n", cfg.Log.Level, cfg.Log.File, cfg.Log.Audit)
	for _, warn := range cfg.Warnings {
		fmt.Fprintf(w, "warning: %s\n", warn)
	}
}
