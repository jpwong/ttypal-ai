// Package serial wraps COM port enumeration and opening for the bridge.
//
// It implements the M0 behaviour from docs/remote-serial-design.md section
// 8.2: "auto" resolves exactly one USB serial port (optionally filtered by
// VID/PID/serial number), DTR/RTS are driven low for three-wire UARTs, and
// stale input is flushed on open.
package serial

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"go.bug.st/serial"
)

// Sentinel errors for auto port selection.
var (
	ErrNoPort        = errors.New("serial: no matching port")
	ErrMultiplePorts = errors.New("serial: multiple matching ports")
)

// Info describes one serial port reported by the OS.
type Info struct {
	Name         string
	IsUSB        bool
	VID          string
	PID          string
	SerialNumber string
	Product      string
}

// Config is the serial portion of the bridge configuration.
type Config struct {
	Port         string `toml:"port"`
	VID          string `toml:"vid"`
	PID          string `toml:"pid"`
	SerialNumber string `toml:"serial_number"`
	Baud         int    `toml:"baud"`
	DataBits     int    `toml:"data_bits"`
	Parity       string `toml:"parity"`
	StopBits     int    `toml:"stop_bits"`
	Flow         string `toml:"flow"`
	DTR          bool   `toml:"dtr"`
	RTS          bool   `toml:"rts"`
}

// DefaultConfig matches the SV15 three-wire UART defaults in the design.
func DefaultConfig() Config {
	return Config{
		Port:     "auto",
		Baud:     1500000,
		DataBits: 8,
		Parity:   "none",
		StopBits: 1,
		Flow:     "none",
	}
}

// List enumerates the serial ports known to the OS, sorted by name. The
// implementation is platform specific: see list_enumerator.go (Linux/Windows,
// with USB metadata) and list_darwin.go (device names only).
func List() ([]Info, error) { return listPorts() }

// Select resolves the configured port name. An explicit name (anything other
// than "" or "auto") is returned unchanged. "auto" requires exactly one
// matching USB port.
func Select(infos []Info, cfg Config) (string, error) {
	port := strings.TrimSpace(cfg.Port)
	if port != "" && !strings.EqualFold(port, "auto") {
		return port, nil
	}

	matches := make([]Info, 0, 1)
	for _, in := range infos {
		if matchesFilter(in, cfg) {
			matches = append(matches, in)
		}
	}
	switch len(matches) {
	case 0:
		return "", fmt.Errorf("%w (vid=%q pid=%q serial=%q)",
			ErrNoPort, cfg.VID, cfg.PID, cfg.SerialNumber)
	case 1:
		return matches[0].Name, nil
	default:
		return "", fmt.Errorf("%w: %s", ErrMultiplePorts, describe(matches))
	}
}

func matchesFilter(in Info, cfg Config) bool {
	if !in.IsUSB {
		return false
	}
	if cfg.VID != "" && !strings.EqualFold(in.VID, cfg.VID) {
		return false
	}
	if cfg.PID != "" && !strings.EqualFold(in.PID, cfg.PID) {
		return false
	}
	if cfg.SerialNumber != "" && in.SerialNumber != cfg.SerialNumber {
		return false
	}
	return true
}

func describe(infos []Info) string {
	parts := make([]string, 0, len(infos))
	for _, in := range infos {
		parts = append(parts, fmt.Sprintf("%s(%s:%s sn=%s)", in.Name, in.VID, in.PID, in.SerialNumber))
	}
	return strings.Join(parts, ", ")
}

// Open resolves, configures and opens the port. The caller owns the port and
// must Close it.
func Open(cfg Config) (serial.Port, error) {
	port, _, err := OpenNamed(cfg)
	return port, err
}

// OpenNamed is Open plus the resolved port name, for diagnostics and STATUS.
func OpenNamed(cfg Config) (serial.Port, string, error) {
	if cfg.Flow != "" && !strings.EqualFold(cfg.Flow, "none") {
		return nil, "", fmt.Errorf("serial: flow control %q is not supported (MVP is none)", cfg.Flow)
	}
	if err := ValidateFraming(cfg); err != nil {
		return nil, "", err
	}

	// An explicitly configured port must not depend on enumeration: a transient
	// SetupAPI/registry failure must not stop us from opening a known-good port.
	requested := strings.TrimSpace(cfg.Port)
	name := requested
	if requested == "" || strings.EqualFold(requested, "auto") {
		infos, err := List()
		if err != nil {
			return nil, "", err
		}
		if name, err = Select(infos, cfg); err != nil {
			return nil, "", err
		}
	}

	mode := &serial.Mode{
		BaudRate:          cfg.Baud,
		DataBits:          cfg.DataBits,
		Parity:            parity(cfg.Parity),
		StopBits:          stopBits(cfg.StopBits),
		InitialStatusBits: &serial.ModemOutputBits{DTR: cfg.DTR, RTS: cfg.RTS},
	}
	port, err := serial.Open(name, mode)
	if err != nil {
		return nil, name, fmt.Errorf("serial: open %s: %w", name, err)
	}
	if err := port.SetReadTimeout(100 * time.Millisecond); err != nil {
		_ = port.Close()
		return nil, name, fmt.Errorf("serial: set read timeout on %s: %w", name, err)
	}
	// Drop stale bytes left in the driver buffer before streaming.
	if err := port.ResetInputBuffer(); err != nil {
		_ = port.Close()
		return nil, name, fmt.Errorf("serial: reset input buffer on %s: %w", name, err)
	}
	return port, name, nil
}

// ValidateFraming rejects framing values that would otherwise be silently
// coerced into a different (wrong) wire format.
func ValidateFraming(cfg Config) error {
	switch strings.ToLower(strings.TrimSpace(cfg.Parity)) {
	case "", "none", "even", "odd", "mark", "space":
	default:
		return fmt.Errorf("serial: unknown parity %q (want none, even, odd, mark or space)", cfg.Parity)
	}
	switch cfg.StopBits {
	case 0, 1, 2:
	default:
		return fmt.Errorf("serial: stop_bits must be 1 or 2, got %d", cfg.StopBits)
	}
	return nil
}

func parity(s string) serial.Parity {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "even":
		return serial.EvenParity
	case "odd":
		return serial.OddParity
	case "mark":
		return serial.MarkParity
	case "space":
		return serial.SpaceParity
	default:
		return serial.NoParity
	}
}

func stopBits(n int) serial.StopBits {
	if n == 2 {
		return serial.TwoStopBits
	}
	return serial.OneStopBit
}
