// Command ttypal is the unified remote serial client/bridge/relay binary.
//
//	ttypal bridge  --config bridge.toml
//	ttypal client  --relay tls://host:7443 --device tester-01/sv15
//	ttypal relay   --config relay.toml          (Linux only)
package main

import (
	"fmt"
	"os"

	"github.com/jpwong/ttypal-ai/go/internal/app"
	"github.com/jpwong/ttypal-ai/go/internal/protocol"
	"github.com/jpwong/ttypal-ai/go/internal/version"
)

func main() {
	if len(os.Args) < 2 {
		usage()
		os.Exit(2)
	}

	var code int
	switch os.Args[1] {
	case "bridge":
		code = app.RunBridge(os.Args[2:], os.Stdout, os.Stderr)
	case "client":
		code = app.RunClient(os.Args[2:], os.Stdout, os.Stderr)
	case "relay":
		code = app.RunRelay(os.Args[2:], os.Stdout, os.Stderr)
	case "version", "--version", "-v":
		fmt.Printf("ttypal %s (protocol %d)\n", version.Version, protocol.Version)
		return
	case "help", "--help", "-h":
		usage()
		return
	default:
		fmt.Fprintf(os.Stderr, "ttypal: unknown command %q\n\n", os.Args[1])
		usage()
		code = 2
	}
	os.Exit(code)
}

func usage() {
	fmt.Fprint(os.Stderr, `ttypal - remote serial bridge and client

Usage:
  ttypal bridge [flags]   expose a local serial port through a relay
  ttypal client [flags]   attach to a remote serial device
  ttypal relay [flags]    run the relay (Linux only)
  ttypal version          print version

Run "ttypal <command> -h" for command flags.
`)
}
