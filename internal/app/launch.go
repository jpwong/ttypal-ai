package app

import (
	"context"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"sync/atomic"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/jpwong/ttypal-ai/internal/api"
	"github.com/jpwong/ttypal-ai/internal/bridge"
	"github.com/jpwong/ttypal-ai/internal/config"
	"github.com/jpwong/ttypal-ai/internal/launcher"
	"github.com/jpwong/ttypal-ai/internal/link"
	"github.com/jpwong/ttypal-ai/internal/logging"
	"github.com/jpwong/ttypal-ai/internal/protocol"
	"github.com/jpwong/ttypal-ai/internal/pump"
	"github.com/jpwong/ttypal-ai/internal/ringbuf"
	"github.com/jpwong/ttypal-ai/internal/serial"
	"github.com/jpwong/ttypal-ai/internal/session"
	"github.com/jpwong/ttypal-ai/internal/version"
)

// RunLaunch implements `ttypal launch`: a terminal settings form that becomes
// the client TUI in the same window.
func RunLaunch(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("ttypal launch", flag.ContinueOnError)
	fs.SetOutput(stderr)
	showVersion := fs.Bool("version", false, "print version and exit")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if *showVersion {
		fmt.Fprintf(stdout, "ttypal launcher %s (protocol %d)\n", version.Version, protocol.Version)
		return 0
	}

	logWriter := io.Writer(stderr)
	if dir, err := os.UserConfigDir(); err == nil {
		logPath := filepath.Join(dir, "ttypal", "launcher.log")
		if err := os.MkdirAll(filepath.Dir(logPath), 0o700); err == nil {
			if f, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600); err == nil {
				defer f.Close()
				// The launcher always ends up in a full-screen TUI, so nothing may
				// be written to stderr while the program runs.
				logWriter = f
			}
		}
	}
	logger := newLogger("info", logWriter)

	root := &launchRoot{form: launcher.NewForm(), logger: logger}
	defer root.cleanup()

	if _, err := tea.NewProgram(root, tea.WithAltScreen(), tea.WithMouseCellMotion()).Run(); err != nil {
		fmt.Fprintf(stderr, "ttypal launcher: %v\n", err)
		return 1
	}
	return 0
}

type launchRoot struct {
	form   *launcher.Form
	tui    *tuiModel
	rt     *clientRuntime
	logger *slog.Logger
	width  int
	height int
}

func (m *launchRoot) Init() tea.Cmd { return nil }

func (m *launchRoot) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	if size, ok := msg.(tea.WindowSizeMsg); ok {
		m.width, m.height = size.Width, size.Height
	}
	if m.tui != nil {
		return m.tui.Update(msg)
	}
	if sm, ok := msg.(launcher.StartMsg); ok {
		rt, err := startLauncherSession(sm.Settings, m.logger)
		if err != nil {
			m.form.SetError(err.Error())
			return m, nil
		}
		m.rt = rt
		m.tui = newTUIModel(rt.sess, rt.pub, rt.sub, rt.port, rt.baud)
		if m.width == 0 || m.height == 0 {
			m.width, m.height = m.form.Size()
		}
		m.tui.width, m.tui.height = m.width, m.height
		return m, m.tui.Init()
	}
	model, cmd := m.form.Update(msg)
	if f, ok := model.(*launcher.Form); ok {
		m.form = f
	}
	return m, cmd
}

func (m *launchRoot) View() string {
	if m.tui != nil {
		return m.tui.View()
	}
	return m.form.View()
}

func (m *launchRoot) cleanup() {
	if m.rt != nil {
		m.rt.Close()
	}
}

type clientRuntime struct {
	sess    *session.Session
	pub     *publisher
	sub     *session.Subscriber
	api     *api.Server
	logFile *logging.Writer
	cancel  context.CancelFunc
	port    string
	baud    int
}

func (r *clientRuntime) Close() {
	if r.cancel != nil {
		r.cancel()
	}
	if r.api != nil {
		r.api.Close()
	}
	if r.logFile != nil {
		_ = r.logFile.Close()
	}
}

func startLauncherSession(st launcher.Settings, logger *slog.Logger) (*clientRuntime, error) {
	if err := st.Validate(); err != nil {
		return nil, err
	}
	logName := st.Session
	if logName == "" {
		logName = st.Port
	}
	logPath, logFile, err := openLog(logging.Config{
		Prefix:          "client",
		Name:            logName,
		TimestampFormat: logging.DefaultTimeFormat,
		RotateBytes:     logging.DefaultRotateBytes,
		MaxFiles:        logging.DefaultMaxFiles,
	})
	if err != nil {
		return nil, err
	}

	ctx, cancel := context.WithCancel(context.Background())
	rt := &clientRuntime{logFile: logFile, cancel: cancel, baud: st.Baud}

	bootID := bridge.NewBootID()
	ring := ringbuf.New(8<<20, bootID)
	scfg := serial.DefaultConfig()
	scfg.Port = st.Port
	scfg.Baud = st.Baud
	if infos, err := serial.List(); err == nil {
		if _, err := serial.Select(infos, scfg); err != nil {
			rt.Close()
			return nil, err
		}
	}
	var pubRef atomic.Pointer[publisher]
	dev := pump.New(
		func() (pump.Port, string, error) { return serial.OpenNamed(scfg) },
		ring,
		pump.DefaultConfig(),
		logger,
		func(status pump.Status) {
			if p := pubRef.Load(); p != nil {
				p.OnSerialStatus(status)
			}
		},
	)
	sess := session.New(ring, dev, session.Options{LogWriter: logFile, Logger: logger})
	rt.sess = sess
	rt.port = st.Port

	go func() { _ = dev.Run(ctx) }()
	go sess.Run(ctx)

	// Wait briefly so a missing/busy port is reported in the form instead of
	// silently opening an empty TUI.
	deadline := time.Now().Add(3 * time.Second)
	for dev.PortName() == "" && time.Now().Before(deadline) {
		time.Sleep(50 * time.Millisecond)
	}
	if dev.PortName() == "" {
		rt.Close()
		return nil, fmt.Errorf("无法打开串口 %s（被占用或不存在）", st.Port)
	}
	rt.port = dev.PortName()

	var pubCfg *config.Config
	var dial link.Dialer
	if st.Bridge {
		c := config.Default()
		c.Serial = scfg
		c.Relay.URL = st.Relay
		c.Relay.DeviceID = st.Device
		c.Relay.Token = st.Token
		c.Relay.CAFile = st.CAFile
		c.Relay.Insecure = st.Insecure
		if err := c.Validate(); err != nil {
			rt.Close()
			return nil, err
		}
		d, err := link.NewTLSDialer(link.TLSConfig{
			URL:      c.Relay.URL,
			CAFile:   c.Relay.CAFile,
			Insecure: c.Relay.Insecure,
		})
		if err != nil {
			rt.Close()
			return nil, err
		}
		pubCfg, dial = &c, d
	}

	rt.pub = newPublisher(ctx, pubCfg, scfg, ring, sess, dial, bootID, version.Version, logger, st.Share == "ro")
	pubRef.Store(rt.pub)
	if st.Bridge && st.BridgeOnStart {
		if err := rt.pub.SetEnabled(true); err != nil {
			rt.Close()
			return nil, err
		}
	}

	if !st.Bridge && st.Session == "" {
		// keep the default session name from the port
	}
	name := st.Session
	if name == "" {
		name = sanitizeName(rt.port)
	}
	backend := &clientBackend{sess: sess, logPath: logPath, pub: rt.pub}
	srv := api.New(backend, name, "", rt.port, st.Baud, logger)
	if err := srv.Start(); err != nil {
		logger.Warn("control api disabled", "err", err)
	} else {
		rt.api = srv
	}

	rt.sub = sess.Subscribe(0)
	logger.Info("launcher session started", "port", rt.port, "baud", st.Baud, "log", logPath)
	return rt, nil
}
