// Command ttypal-bridge is the Windows-side remote serial bridge. It opens a
// COM port, keeps a bounded RX history and connects outbound to a relay.
//
// This is the M0 scaffold: protocol encoding, the history ring and serial
// discovery/open are implemented; the relay runtime lands in the next
// milestones. See docs/remote-serial-design.md.
package main

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/jpwong/ttypal-ai/bridge-go/internal/protocol"
	"github.com/jpwong/ttypal-ai/bridge-go/internal/serial"
)

// version is overridden at build time with -ldflags "-X main.version=...".
var version = "0.1.0-dev"

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func run(args []string, stdout, stderr *os.File) int {
	fs := flag.NewFlagSet("ttypal-bridge", flag.ContinueOnError)
	fs.SetOutput(stderr)

	cfg := serial.DefaultConfig()
	var (
		showVersion = fs.Bool("version", false, "print version and exit")
		diagnose    = fs.Bool("diagnose", false, "print diagnostics and exit")
		configPath  = fs.String("config", "", "path to the bridge TOML config")
	)
	fs.StringVar(&cfg.Port, "port", cfg.Port, `serial port ("auto" or e.g. COM7)`)
	fs.IntVar(&cfg.Baud, "baud", cfg.Baud, "baud rate")
	fs.StringVar(&cfg.VID, "vid", "", "USB VID filter for auto selection")
	fs.StringVar(&cfg.PID, "pid", "", "USB PID filter for auto selection")
	fs.StringVar(&cfg.SerialNumber, "serial", "", "USB serial number filter for auto selection")

	if err := fs.Parse(args); err != nil {
		return 2
	}

	switch {
	case *showVersion:
		fmt.Fprintf(stdout, "ttypal-bridge %s (protocol %d)\n", version, protocol.Version)
		return 0
	case *diagnose:
		printDiagnose(stdout, cfg, *configPath)
		return 0
	}

	fmt.Fprintln(stderr, "ttypal-bridge: runtime not implemented yet (M0 scaffold)")
	fmt.Fprintln(stderr, "implemented: protocol, history ring, serial discovery/open; pending: relay loop")
	return 1
}

func printDiagnose(w *os.File, cfg serial.Config, configPath string) {
	fmt.Fprintf(w, "ttypal-bridge %s\n", version)
	fmt.Fprintf(w, "protocol: %d (max frame %d bytes)\n", protocol.Version, protocol.MaxFrameSize())
	fmt.Fprintf(w, "os/arch: %s/%s\n", runtime.GOOS, runtime.GOARCH)
	fmt.Fprintf(w, "config: %s\n", resolveConfigPath(configPath))
	fmt.Fprintf(w, "serial: port=%s baud=%d %d%s%d flow=%s dtr=%v rts=%v\n",
		cfg.Port, cfg.Baud, cfg.DataBits, strings.ToUpper(cfg.Parity), cfg.StopBits, cfg.Flow, cfg.DTR, cfg.RTS)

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
	if name, err := serial.Select(infos, cfg); err != nil {
		fmt.Fprintf(w, "select: no port (%v)\n", err)
	} else {
		fmt.Fprintf(w, "select: %s\n", name)
	}
}

// resolveConfigPath mirrors the lookup order in the design: explicit flag,
// then the executable directory, then %PROGRAMDATA%\ttypal.
func resolveConfigPath(flagValue string) string {
	if flagValue != "" {
		return flagValue
	}
	if exe, err := os.Executable(); err == nil {
		candidate := filepath.Join(filepath.Dir(exe), "ttypal-bridge.toml")
		if _, err := os.Stat(candidate); err == nil {
			return candidate
		}
	}
	if programData := os.Getenv("ProgramData"); programData != "" {
		return filepath.Join(programData, "ttypal", "bridge.toml")
	}
	return "ttypal-bridge.toml"
}
