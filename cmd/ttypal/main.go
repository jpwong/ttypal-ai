// Command ttypal is the serial console client, control API and remote serial
// bridge/relay binary.
//
//	ttypal bridge  --config bridge.toml
//	ttypal attach  lab-pc/sv15
//	ttypal relay   --config relay.toml          (Linux only)
package main

import (
	"fmt"
	"os"
	"strings"

	"gitlab.gz.cvte.cn/lubo/system/ttypal/internal/app"
)

func main() {
	if len(os.Args) < 2 {
		usage()
		os.Exit(2)
	}

	arg := os.Args[1]
	if arg == "version" || arg == "--version" || arg == "-v" {
		os.Exit(app.RunVersion(os.Args[2:], os.Stdout, os.Stderr))
	}
	if arg == "help" || arg == "--help" || arg == "-h" {
		usage()
		return
	}
	// Client-first: `ttypal --port COM5 ...` is shorthand for `ttypal client ...`.
	if strings.HasPrefix(arg, "-") {
		os.Exit(app.RunClient(os.Args[1:], os.Stdout, os.Stderr))
	}

	var code int
	switch arg {
	case "bridge":
		code = app.RunBridge(os.Args[2:], os.Stdout, os.Stderr)
	case "client":
		code = app.RunClient(os.Args[2:], os.Stdout, os.Stderr)
	case "attach":
		code = app.RunAttach(os.Args[2:], os.Stdout, os.Stderr)
	case "pair":
		code = app.RunPair(os.Args[2:], os.Stdout, os.Stderr)
	case "relay":
		code = app.RunRelay(os.Args[2:], os.Stdout, os.Stderr)
	case "launch":
		code = app.RunLauncher(os.Args[2:], os.Stdout, os.Stderr)
	case "send":
		code = app.RunSend(os.Args[2:], os.Stdout, os.Stderr)
	case "tail":
		code = app.RunTail(os.Args[2:], os.Stdout, os.Stderr)
	case "status":
		code = app.RunStatus(os.Args[2:], os.Stdout, os.Stderr)
	case "ls":
		code = app.RunList(os.Args[2:], os.Stdout, os.Stderr)
	case "ports":
		code = app.RunPorts(os.Args[2:], os.Stdout, os.Stderr)
	case "defaults":
		code = app.RunDefaults(os.Args[2:], os.Stdout, os.Stderr)
	case "connections":
		code = app.RunConnections(os.Args[2:], os.Stdout, os.Stderr)
	case "endpoints":
		code = app.RunEndpoints(os.Args[2:], os.Stdout, os.Stderr)
	case "stop":
		code = app.RunStop(os.Args[2:], os.Stdout, os.Stderr)
	case "ctl":
		code = app.RunCtl(os.Args[2:], os.Stdout, os.Stderr)
	case "web":
		code = app.RunWebDirectory(os.Args[2:], os.Stdout, os.Stderr)
	case "web-url":
		code = app.RunWebURL(os.Args[2:], os.Stdout, os.Stderr)
	case "skill":
		code = app.RunSkill(os.Args[2:], os.Stdout, os.Stderr)
	default:
		fmt.Fprintf(os.Stderr, "ttypal: unknown command %q\n\n", arg)
		usage()
		code = 2
	}
	os.Exit(code)
}

func usage() {
	fmt.Fprint(os.Stderr, `ttypal - serial console tool for humans and AI agents

Usage:
  ttypal client [flags]   open a local serial session (follow/raw/log/bridge)
  ttypal attach [flags]   attach to a remote endpoint through a relay
  ttypal bridge [flags]   expose a local serial port through a relay
  ttypal pair [flags]     import a ttypal://pair/... invite
  ttypal relay [flags]    run the relay (Linux only); "relay invite" mints a pairing URL
  ttypal relay credential add|list|revoke   manage credentials without a restart
  ttypal relay reload     re-read credentials (SIGHUP) without dropping sessions
  ttypal launch [flags]   open the local launcher UI
  ttypal send [flags] CMD send a command to a running session
  ttypal tail [flags]     follow a running session's log
  ttypal status [flags]   show session/bridge status
  ttypal ls [flags]       list every live session (foreground and headless)
  ttypal ports [flags]    list detected serial ports
  ttypal defaults [flags] print runtime defaults (log directory)
  ttypal connections      list relay connection profiles
  ttypal endpoints        list relay platforms/endpoints for a profile
  ttypal stop [flags]     stop a running session
  ttypal ctl [flags] ...  control bridge/share on a running session
  ttypal web [flags]      serve a directory of running sessions' consoles
  ttypal web-url [flags]  print a running session's browser console URL
  ttypal skill            install the AI agent skill (status|install|uninstall)
  ttypal version          print version (--json adds capabilities)

Run "ttypal <command> -h" for command flags.
`)
}
