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
	"github.com/wailsapp/wails/v3/pkg/events"
)

// Manager owns the shell's view of the core: which sessions it started, which
// console windows are open, and how closing the list window behaves.
type Manager struct {
	app  *application.App
	core *Core
	// coreErr is non-nil when no usable core was found. The list window still
	// opens so the user can read an actionable message instead of a crash.
	coreErr error

	listWindow *application.WebviewWindow

	mu      sync.Mutex
	owned   map[string]bool
	windows map[string]*application.WebviewWindow
	urls    map[string]string

	quitting atomic.Bool
}

func NewManager(core *Core, coreErr error) *Manager {
	return &Manager{
		core:    core,
		coreErr: coreErr,
		owned:   map[string]bool{},
		windows: map[string]*application.WebviewWindow{},
		urls:    map[string]string{},
	}
}

func (m *Manager) attach(app *application.App, listWindow *application.WebviewWindow) {
	m.app = app
	m.listWindow = listWindow
}

func (m *Manager) coreError() error {
	if m.coreErr != nil {
		return fmt.Errorf("ttypal core is unavailable: %w", m.coreErr)
	}
	return errors.New("ttypal core is unavailable")
}

// Status is the shell's startup banner.
type Status struct {
	Ready        bool     `json:"ready"`
	Core         string   `json:"core"`
	Version      string   `json:"version"`
	Protocol     int      `json:"protocol"`
	Capabilities []string `json:"capabilities"`
	Error        string   `json:"error"`
}

func (m *Manager) status() Status {
	st := Status{Ready: m.core != nil}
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

// openConsole opens the session's browser console in a native window. Windows
// are remote-URL windows: the page keeps its own origin, WebSocket and cookie,
// exactly like a browser tab.
func (m *Manager) openConsole(name string) error {
	if m.core == nil {
		return m.coreError()
	}
	raw, err := m.core.consoleURL(name)
	if err != nil {
		return err
	}

	m.mu.Lock()
	if win := m.windows[name]; win != nil {
		stale := m.urls[name] != raw
		if stale {
			m.urls[name] = raw
		}
		m.mu.Unlock()
		// The token and port can change across restarts, and the old page may
		// have shown "session ended"; reload only when the address moved.
		if stale {
			win.SetURL(raw)
		}
		win.Show()
		win.Focus()
		return nil
	}
	m.mu.Unlock()

	win := m.app.Window.NewWithOptions(application.WebviewWindowOptions{
		Name:             "console-" + name,
		Title:            name + " — ttypal console",
		Width:            1100,
		Height:           720,
		MinWidth:         640,
		MinHeight:        400,
		URL:              raw,
		BackgroundColour: application.NewRGB(11, 15, 20),
	})
	win.OnWindowEvent(events.Common.WindowClosing, func(*application.WindowEvent) {
		m.mu.Lock()
		delete(m.windows, name)
		delete(m.urls, name)
		m.mu.Unlock()
	})

	m.mu.Lock()
	m.windows[name] = win
	m.urls[name] = raw
	m.mu.Unlock()
	return nil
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

// onListClosing always leaves the application: closing the window is the exit
// gesture. Running sessions started by the shell get an explicit three-way
// choice instead of being orphaned or killed silently.
func (m *Manager) onListClosing(ev *application.WindowEvent) {
	if m.quitting.Load() {
		return
	}
	live := m.ownedLive()
	if len(live) == 0 {
		m.quitting.Store(true)
		m.app.Quit()
		return
	}
	ev.Cancel()
	go m.confirmQuit(live)
}

func (m *Manager) confirmQuit(live []string) {
	message := fmt.Sprintf(
		"%d session(s) started by ttypal desktop are still running:\n\n%s\n\nKeep them running, or stop them before quitting?",
		len(live), strings.Join(live, ", "))

	dialog := m.app.Dialog.Question().
		SetTitle("Quit ttypal desktop").
		SetMessage(message)

	keep := dialog.AddButton("Keep sessions & quit").SetAsDefault()
	stop := dialog.AddButton("Stop sessions & quit")
	dialog.AddButton("Cancel").SetAsCancel()

	keep.OnClick(func() {
		m.quitting.Store(true)
		m.app.Quit()
	})
	stop.OnClick(func() {
		go func() {
			for _, name := range live {
				_ = m.stop(name)
			}
			m.quitting.Store(true)
			m.app.Quit()
		}()
	})
	dialog.AttachToWindow(m.listWindow).Show()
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

func (s *SessionService) Open(name string) error { return s.mgr.openConsole(name) }
