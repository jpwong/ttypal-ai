package main

import (
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/wailsapp/wails/v3/pkg/application"
)

// Manager owns the shell's view of the core: which sessions it started and how
// closing the main window behaves. Tabs live in the page; the manager only
// hands out validated console URLs.
type Manager struct {
	app  *application.App
	core *Core
	// coreErr is non-nil when no usable core was found. The main window still
	// opens so the user can read an actionable message instead of a crash.
	coreErr error
	// setup is a one-line install warning shown in the launcher banner.
	setup string

	mainWindow *application.WebviewWindow

	mu    sync.Mutex
	owned map[string]bool

	quitting   atomic.Bool
	confirming atomic.Bool
}

func NewManager(core *Core, coreErr error) *Manager {
	return &Manager{
		core:    core,
		coreErr: coreErr,
		owned:   map[string]bool{},
	}
}

func (m *Manager) attach(app *application.App, mainWindow *application.WebviewWindow) {
	m.app = app
	m.mainWindow = mainWindow
}

// setSetup records the one-time install warning shown in the window.
func (m *Manager) setSetup(text string) {
	m.setup = strings.TrimSpace(text)
}

// setTitle mirrors the active tab name in the native window title.
func (m *Manager) setTitle(title string) {
	if m.mainWindow == nil {
		return
	}
	title = strings.TrimSpace(title)
	if title == "" {
		title = "ttypal desktop"
	}
	m.mainWindow.SetTitle(title)
}

func (m *Manager) coreError() error {
	if m.coreErr != nil {
		return fmt.Errorf("ttypal core is unavailable: %w", m.coreErr)
	}
	return errors.New("ttypal core is unavailable")
}

// Status is the core state shown in the window chrome and launcher.
type Status struct {
	Ready        bool     `json:"ready"`
	Core         string   `json:"core"`
	Version      string   `json:"version"`
	Protocol     int      `json:"protocol"`
	Capabilities []string `json:"capabilities"`
	Error        string   `json:"error"`
	Setup        string   `json:"setup,omitempty"`
}

func (m *Manager) status() Status {
	st := Status{Ready: m.core != nil, Setup: m.setup}
	if m.coreErr != nil {
		st.Error = m.coreErr.Error()
	}
	if m.core == nil {
		return st
	}
	st.Core = m.core.Path
	st.Version = m.core.Version
	st.Protocol = m.core.Protocol
	st.Capabilities = make([]string, 0, len(m.core.Capabilities))
	for cap := range m.core.Capabilities {
		st.Capabilities = append(st.Capabilities, cap)
	}
	sort.Strings(st.Capabilities)
	return st
}

func (m *Manager) list() ([]Session, error) {
	if m.core == nil {
		return nil, m.coreError()
	}
	rows, err := m.core.list(4 * time.Second)
	if err != nil {
		return nil, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	live := rows[:0]
	for _, row := range rows {
		if !row.Live {
			continue
		}
		row.Owned = m.owned[row.Name]
		live = append(live, row)
	}
	return live, nil
}

func (m *Manager) start(req StartRequest) (StartResult, error) {
	if m.core == nil {
		return StartResult{}, m.coreError()
	}
	res, err := m.core.start(req)
	if err != nil {
		return StartResult{}, err
	}
	m.mu.Lock()
	m.owned[res.Session] = true
	m.mu.Unlock()
	return res, nil
}

// ports returns the serial ports reported by the core. The frontend hides the
// dropdown and falls back to free text when the capability is missing.
func (m *Manager) ports() ([]SerialPort, error) {
	if m.core == nil {
		return nil, m.coreError()
	}
	if !m.core.Has("ports-json") {
		return nil, errors.New("this ttypal core does not support `ports --json`")
	}
	return m.core.ports(3 * time.Second)
}

// defaults returns the paths the core uses when a flag is empty.
func (m *Manager) defaults() (Defaults, error) {
	if m.core == nil {
		return Defaults{}, m.coreError()
	}
	if !m.core.Has("defaults-json") {
		return Defaults{}, errors.New("this ttypal core does not support `defaults --json`")
	}
	return m.core.defaults(3 * time.Second)
}

// connections lists the relay profiles imported by `ttypal pair`.
func (m *Manager) connections() (Connections, error) {
	if m.core == nil {
		return Connections{}, m.coreError()
	}
	if !m.core.Has("connections-json") {
		return Connections{}, errors.New("this ttypal core does not support `connections --json`")
	}
	return m.core.connections(5 * time.Second)
}

// endpoints asks the relay which platforms and endpoints a profile may use.
func (m *Manager) endpoints(connection string) (Endpoints, error) {
	if m.core == nil {
		return Endpoints{}, m.coreError()
	}
	if !m.core.Has("endpoints-json") {
		return Endpoints{}, errors.New("this ttypal core does not support `endpoints --json`")
	}
	return m.core.endpoints(connection, 15*time.Second)
}

// pair imports a ttypal://pair invite into the user's connections.toml.
func (m *Manager) pair(req PairRequest) (PairResult, error) {
	if m.core == nil {
		return PairResult{}, m.coreError()
	}
	if !m.core.Has("pair-json") {
		return PairResult{}, errors.New("this ttypal core does not support `pair --json`")
	}
	return m.core.pair(req, 20*time.Second)
}

func (m *Manager) stop(name string) error {
	if m.core == nil {
		return m.coreError()
	}
	if err := m.core.stop(name); err != nil {
		return err
	}
	m.mu.Lock()
	delete(m.owned, name)
	m.mu.Unlock()
	return nil
}

// consoleURL validates the session's console address before the page embeds it
// in a tab: the core supplies the token, the manager insists on loopback.
func (m *Manager) consoleURL(name string) (string, error) {
	if m.core == nil {
		return "", m.coreError()
	}
	return m.core.consoleURL(name)
}

// ownedLive returns the sessions this shell started that are still running.
// When the core cannot be listed, every owned name is treated as live so the
// exit dialog errs on the side of not orphaning anything silently.
func (m *Manager) ownedLive() []string {
	m.mu.Lock()
	names := make([]string, 0, len(m.owned))
	for name := range m.owned {
		names = append(names, name)
	}
	m.mu.Unlock()
	if len(names) == 0 {
		return nil
	}
	sort.Strings(names)
	if m.core == nil {
		return names
	}
	rows, err := m.core.list(2 * time.Second)
	if err != nil {
		return names
	}
	live := map[string]bool{}
	for _, row := range rows {
		if row.Live {
			live[row.Name] = true
		}
	}
	kept := names[:0]
	for _, name := range names {
		if live[name] {
			kept = append(kept, name)
		}
	}
	return kept
}

// onMainClosing always leaves the application: closing the window is the exit
// gesture. Every live session, including ones started outside this window, is
// listed in an explicit choice instead of being orphaned or killed silently.
func (m *Manager) onMainClosing(ev *application.WindowEvent) {
	if m.quitting.Load() {
		return
	}
	if !m.confirming.CompareAndSwap(false, true) {
		ev.Cancel() // a dialog is already open
		return
	}
	// The session list comes from the core and can take a moment; keep the
	// window open while it is read instead of blocking the close event.
	ev.Cancel()
	go func() {
		live, err := m.list()
		if err != nil || len(live) == 0 {
			m.quitting.Store(true)
			m.app.Quit()
			return
		}
		m.confirmQuit(live)
	}()
}

// quitMessage lists every live session with the details that identify it.
func quitMessage(live []Session) string {
	lines := make([]string, 0, len(live))
	for _, s := range live {
		detail := s.Port
		if detail == "" {
			detail = "unknown port"
		}
		if s.Baud > 0 {
			detail += fmt.Sprintf(" @ %d", s.Baud)
		}
		if s.PID > 0 {
			detail += fmt.Sprintf(" (pid %d)", s.PID)
		}
		if !s.Owned {
			detail += " · started outside this window"
		}
		lines = append(lines, fmt.Sprintf("  • %s — %s", s.Name, detail))
	}
	return fmt.Sprintf("%d session(s) still running:\n\n%s\n\nStop all of them before quitting?",
		len(live), strings.Join(lines, "\n"))
}

func (m *Manager) confirmQuit(live []Session) {
	dialog := m.app.Dialog.Question().
		SetTitle("Quit ttypal desktop").
		SetMessage(quitMessage(live))

	keep := dialog.AddButton("Keep running & quit").SetAsDefault()
	stop := dialog.AddButton("Stop all & quit")
	cancel := dialog.AddButton("Cancel").SetAsCancel()

	cancel.OnClick(func() {
		m.confirming.Store(false)
	})
	keep.OnClick(func() {
		m.quitting.Store(true)
		m.app.Quit()
	})
	stop.OnClick(func() {
		go m.stopAllAndQuit(live)
	})
	dialog.AttachToWindow(m.mainWindow).Show()
}

// stopAllAndQuit stops every listed session. A session that refuses to stop
// keeps the window open, with the failures shown, instead of quitting while
// the process is still there.
func (m *Manager) stopAllAndQuit(live []Session) {
	var failed []string
	for _, s := range live {
		if err := m.stop(s.Name); err != nil {
			failed = append(failed, fmt.Sprintf("%s: %v", s.Name, err))
		}
	}
	if len(failed) > 0 {
		m.confirming.Store(false)
		m.showStopFailure(failed)
		return
	}
	m.quitting.Store(true)
	m.app.Quit()
}

func (m *Manager) showStopFailure(failed []string) {
	dialog := m.app.Dialog.Error().
		SetTitle("Could not stop sessions").
		SetMessage("These sessions are still running:\n\n  " + strings.Join(failed, "\n  ") +
			"\n\nThe window stays open so you can retry or quit with them running.")
	dialog.AddButton("OK").SetAsDefault()
	dialog.AttachToWindow(m.mainWindow).Show()
}

// SessionService is the JS-facing API. Methods are called by name from
// frontend/app.js, so the type and package names are part of the contract.
type SessionService struct {
	mgr *Manager
}

func (s *SessionService) Status() Status { return s.mgr.status() }

func (s *SessionService) List() ([]Session, error) { return s.mgr.list() }

func (s *SessionService) Start(req StartRequest) (StartResult, error) {
	return s.mgr.start(req)
}

func (s *SessionService) Stop(name string) error { return s.mgr.stop(name) }

// Ports lists the serial ports detected by the core.
func (s *SessionService) Ports() ([]SerialPort, error) { return s.mgr.ports() }

// Defaults returns the runtime defaults (currently the log directory).
func (s *SessionService) Defaults() (Defaults, error) { return s.mgr.defaults() }

// Connections lists the relay profiles imported by `ttypal pair`.
func (s *SessionService) Connections() (Connections, error) { return s.mgr.connections() }

// Endpoints lists the relay catalog for one connection profile.
func (s *SessionService) Endpoints(connection string) (Endpoints, error) {
	return s.mgr.endpoints(connection)
}

// Pair imports one invite and returns the created profile.
func (s *SessionService) Pair(req PairRequest) (PairResult, error) { return s.mgr.pair(req) }

// Console returns the tokenized browser console URL embedded by a session tab.
func (s *SessionService) Console(name string) (string, error) { return s.mgr.consoleURL(name) }

// SetTitle updates the native window title from the active tab.
func (s *SessionService) SetTitle(title string) { s.mgr.setTitle(title) }
