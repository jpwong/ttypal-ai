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
	"strings"
	"syscall"

	"gitlab.gz.cvte.cn/lubo/system/ttypal/internal/protocol"
	"gitlab.gz.cvte.cn/lubo/system/ttypal/internal/relay"
	"gitlab.gz.cvte.cn/lubo/system/ttypal/internal/version"
)

// RunRelay implements `ttypal relay`. Only Linux is supported for this role.
func RunRelay(args []string, stdout, stderr io.Writer) int {
	if len(args) > 0 {
		switch args[0] {
		case "invite":
			return RunRelayInvite(args[1:], stdout, stderr)
		case "credential":
			return RunRelayCredential(args[1:], stdout, stderr)
		case "reload":
			return RunRelayReload(args[1:], stdout, stderr)
		}
	}
	fs := flag.NewFlagSet("ttypal relay", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() {
		fmt.Fprintln(stderr, "usage: ttypal relay [flags]")
		fmt.Fprintln(stderr, "       ttypal relay invite --credential NAME [flags]")
		fmt.Fprintln(stderr, "       ttypal relay credential add|list|revoke [flags]")
		fmt.Fprintln(stderr, "       ttypal relay reload [flags]")
		fs.PrintDefaults()
	}

	var (
		showVersion    = fs.Bool("version", false, "print version and exit")
		diagnose       = fs.Bool("diagnose", false, "print diagnostics and exit")
		configPath     = fs.String("config", "", "path to relay.toml")
		listenAddr     = fs.String("listen", "", "override listen host:port")
		tokensFile     = fs.String("tokens", "", "override tokens.toml path")
		credentialsDir = fs.String("credentials-dir", "", "override credentials directory")
		pidFile        = fs.String("pid-file", "", "override the pid file path")
		certFile       = fs.String("cert", "", "override TLS certificate path")
		keyFile        = fs.String("key", "", "override TLS key path")
		logLevel       = fs.String("log-level", "", "override log level")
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
	if *credentialsDir != "" {
		cfg.Auth.CredentialsDir = *credentialsDir
	}
	if *pidFile != "" {
		cfg.Server.PIDFile = *pidFile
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
	if dir := strings.TrimSpace(cfg.Auth.CredentialsDir); dir != "" && !*diagnose {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			fmt.Fprintf(stderr, "ttypal relay: create credentials dir %s: %v\n", dir, err)
			return 1
		}
	}

	tokens, warnings, err := relay.LoadAuth(cfg.Auth)
	if err != nil {
		fmt.Fprintf(stderr, "ttypal relay: %v\n", err)
		return 1
	}
	if len(tokens.Credentials) == 0 {
		fmt.Fprintln(stderr, "ttypal relay: the configured credential sources contain no credentials")
		return 1
	}

	if *diagnose {
		printRelayDiagnose(stdout, cfg, tokens)
		for _, w := range warnings {
			fmt.Fprintf(stdout, "warning: %s\n", w)
		}
		return 0
	}

	logger := newLogger(cfg.Log.Level, stderr)
	if runtime.GOOS != "linux" {
		logger.Warn("relay is only supported on Linux", "os", runtime.GOOS)
	}
	for _, w := range append(cfg.Warnings, warnings...) {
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

	if cleanup, err := writePIDFile(cfg.Server.PIDFile); err != nil {
		logger.Warn("write pid file", "path", cfg.Server.PIDFile, "err", err)
	} else {
		defer cleanup()
	}

	srv := relay.New(cfg, tokens, logger)

	hup := make(chan os.Signal, 1)
	signal.Notify(hup, syscall.SIGHUP)
	defer signal.Stop(hup)
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case <-hup:
				if err := srv.Reload(); err != nil {
					logger.Error("credential reload failed; keeping the previous table", "err", err)
				}
			}
		}
	}()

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
	tokensFile := cfg.Auth.TokensFile
	if tokensFile == "" {
		tokensFile = "(none)"
	}
	fmt.Fprintf(w, "tokens: %s (credentials=%d)\n", tokensFile, len(tokens.Credentials))
	if cfg.Auth.CredentialsDir != "" {
		fmt.Fprintf(w, "credentials_dir: %s\n", cfg.Auth.CredentialsDir)
	}
	if cfg.Server.PIDFile != "" {
		fmt.Fprintf(w, "pid_file: %s\n", cfg.Server.PIDFile)
	}
	fmt.Fprintf(w, "limits: heartbeat=%ds timeout=%ds lease=%ds queue=%d max_frame=%d max_replay=%d max_connections=%d\n",
		cfg.Limits.HeartbeatS, cfg.Limits.HeartbeatTimeoutS, cfg.Limits.LeaseTTLS,
		cfg.Limits.ClientQueueBytes, cfg.Limits.MaxFrame, cfg.Limits.MaxReplayBytes, cfg.Limits.MaxConnections)
	fmt.Fprintf(w, "log: level=%s file=%q audit=%v\n", cfg.Log.Level, cfg.Log.File, cfg.Log.Audit)
	for _, warn := range cfg.Warnings {
		fmt.Fprintf(w, "warning: %s\n", warn)
	}
}

// writePIDFile records the relay pid so `ttypal relay reload` and the
// credential commands can signal the process without systemd. An empty path
// disables the file. A write failure is a warning, not a fatal error.
func writePIDFile(path string) (func(), error) {
	if strings.TrimSpace(path) == "" {
		return func() {}, nil
	}
	if err := os.WriteFile(path, []byte(strconv.Itoa(os.Getpid())+"\n"), 0o644); err != nil {
		return func() {}, err
	}
	return func() { _ = os.Remove(path) }, nil
}
