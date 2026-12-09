package app

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/jpwong/ttypal-ai/internal/api"
)

type controlFlags struct {
	session  string
	socket   string
	apiToken string
	timeout  time.Duration
}

func (c *controlFlags) add(fs *flag.FlagSet) {
	fs.StringVar(&c.session, "session", "", "session name")
	fs.StringVar(&c.session, "S", "", "session name (shorthand)")
	fs.StringVar(&c.socket, "socket", "", "explicit API endpoint (unix path or tcp://host:port)")
	fs.StringVar(&c.apiToken, "api-token", "", "API token for a loopback TCP endpoint (default: from the session file)")
	fs.DurationVar(&c.timeout, "timeout", 10*time.Second, "request timeout")
}

func (c *controlFlags) client() (*api.Client, error) {
	endpoint := c.socket
	token := c.apiToken
	if endpoint == "" {
		info, err := api.LookupInfo(c.session)
		if err != nil {
			return nil, err
		}
		endpoint = info.Socket
		if token == "" {
			token = info.Token
		}
	}
	return api.NewClientWithToken(endpoint, token, c.timeout), nil
}

// RunStatus implements `ttypal status`.
func RunStatus(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("ttypal status", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var flags controlFlags
	asJSON := fs.Bool("json", false, "print the raw JSON response")
	flags.add(fs)
	if err := fs.Parse(args); err != nil {
		return 2
	}

	client, err := flags.client()
	if err != nil {
		fmt.Fprintf(stderr, "ttypal status: %v\n", err)
		return 1
	}
	resp, err := client.Request(map[string]any{"cmd": "status"})
	if err != nil {
		fmt.Fprintf(stderr, "ttypal status: %v\n", err)
		return 1
	}
	if resp["status"] != "ok" {
		fmt.Fprintf(stderr, "ttypal status: %v\n", resp["message"])
		return 1
	}
	if *asJSON {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(resp["data"])
		return 0
	}
	data, _ := resp["data"].(map[string]any)
	baud, _ := data["baud"].(float64)
	rxSeq, _ := data["rx_seq"].(float64)
	fmt.Fprintf(stdout, "session=%v port=%v baud=%.0f rx_seq=%.0f share=%v\n",
		data["session"], data["port"], baud, rxSeq, data["share"])
	if br, ok := data["bridge"].(map[string]any); ok {
		parts := []string{
			fmt.Sprintf("enabled=%v", br["enabled"]),
			fmt.Sprintf("state=%v", br["state"]),
		}
		if v, ok := br["platform_id"].(string); ok && v != "" {
			parts = append(parts, "platform="+v)
		}
		if v, ok := br["endpoint_id"].(string); ok && v != "" {
			parts = append(parts, "endpoint="+v)
		}
		if v, ok := br["relay"].(string); ok && v != "" {
			parts = append(parts, "relay="+v)
		}
		if v, ok := br["error"].(string); ok && v != "" {
			parts = append(parts, "error="+v)
		}
		fmt.Fprintln(stdout, "bridge "+strings.Join(parts, " "))
	}
	fmt.Fprintf(stdout, "log=%v\nsocket=%v\n", data["log"], data["socket"])
	return 0
}

// RunSend implements `ttypal send`.
func RunSend(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("ttypal send", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var flags controlFlags
	flags.add(fs)
	wait := fs.Bool("wait", false, "wait for a prompt after sending")
	prompt := fs.String("prompt", "# ", "prompt to wait for")
	expect := fs.String("expect", "", "wait for this text before sending (expect_send)")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	command := strings.Join(fs.Args(), " ")
	if command == "" {
		fmt.Fprintln(stderr, "ttypal send: missing command")
		return 2
	}
	if len(command) > api.MaxSendBytes {
		fmt.Fprintf(stderr, "ttypal send: command is %d bytes, over the %d-byte limit (CRLF is appended automatically); split it into shorter sends\n", len(command), api.MaxSendBytes)
		return 2
	}

	client, err := flags.client()
	if err != nil {
		fmt.Fprintf(stderr, "ttypal send: %v\n", err)
		return 1
	}
	req := map[string]any{"cmd": "send", "data": command}
	switch {
	case *expect != "" && *wait:
		req["cmd"] = "expect_send_wait"
		req["expect"] = *expect
		req["prompt"] = *prompt
		req["timeout"] = flags.timeout.Seconds()
	case *expect != "":
		req["cmd"] = "expect_send"
		req["expect"] = *expect
		req["timeout"] = flags.timeout.Seconds()
	case *wait:
		req["cmd"] = "send_wait"
		req["prompt"] = *prompt
		req["timeout"] = flags.timeout.Seconds()
	}
	resp, err := client.Request(req)
	if err != nil {
		fmt.Fprintf(stderr, "ttypal send: %v\n", err)
		return 1
	}
	if out, ok := resp["output"].(string); ok && out != "" {
		fmt.Fprint(stdout, out)
	}
	if resp["status"] != "ok" {
		fmt.Fprintf(stderr, "ttypal send: %v\n", resp["message"])
		return 1
	}
	return 0
}

// reorderCtlArgs lets flags appear after the subcommand:
//
//	ttypal ctl -S COM5 bridge on --relay ... --platform lab-pc --endpoint sv15 ...
func reorderCtlArgs(args []string) []string {
	valueFlags := map[string]bool{
		"-S": true, "--session": true,
		"--socket": true, "--timeout": true, "--api-token": true,
		"--relay": true, "--platform": true, "--endpoint": true, "--token": true, "--ca": true,
	}
	var flags, positional []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "-" || !strings.HasPrefix(a, "-") {
			positional = append(positional, a)
			continue
		}
		flags = append(flags, a)
		name := a
		if idx := strings.IndexByte(a, '='); idx >= 0 {
			name = a[:idx]
		}
		if !strings.Contains(a, "=") && valueFlags[name] && i+1 < len(args) {
			flags = append(flags, args[i+1])
			i++
		}
	}
	return append(flags, positional...)
}

// RunCtl implements `ttypal ctl` for bridge/share/log/status controls.
func RunCtl(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("ttypal ctl", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var flags controlFlags
	flags.add(fs)
	relay := fs.String("relay", "", "relay URL for bridge on")
	platform := fs.String("platform", "", "platform id for bridge on")
	endpoint := fs.String("endpoint", "", "endpoint id for bridge on")
	token := fs.String("token", "", "relay token for bridge on")
	caFile := fs.String("ca", "", "CA bundle for bridge on")
	insecure := fs.Bool("insecure", false, "skip relay certificate verification (testing only)")
	if err := fs.Parse(reorderCtlArgs(args)); err != nil {
		return 2
	}
	rest := fs.Args()
	if len(rest) == 0 {
		fmt.Fprintln(stderr, "usage: ttypal ctl status|probe|bridge on|off|status|share rw|ro|log")
		return 2
	}

	var req map[string]any
	switch rest[0] {
	case "status":
		req = map[string]any{"cmd": "status"}
	case "probe":
		req = map[string]any{"cmd": "probe"}
	case "bridge":
		action := "status"
		if len(rest) > 1 {
			action = rest[1]
		}
		req = map[string]any{"cmd": "bridge", "action": action}
		if action == "on" {
			if *relay != "" {
				req["relay"] = *relay
			}
			if *platform != "" {
				req["platform_id"] = *platform
			}
			if *endpoint != "" {
				req["endpoint_id"] = *endpoint
			}
			if *token != "" {
				req["token"] = *token
			}
			if *caFile != "" {
				req["ca_file"] = *caFile
			}
			if *insecure {
				req["insecure"] = true
			}
		}
	case "share":
		if len(rest) < 2 {
			req = map[string]any{"cmd": "share"}
		} else {
			req = map[string]any{"cmd": "share", "mode": rest[1]}
		}
	case "log":
		req = map[string]any{"cmd": "log"}
	default:
		fmt.Fprintf(stderr, "ttypal ctl: unknown command %q\n", rest[0])
		return 2
	}

	client, err := flags.client()
	if err != nil {
		fmt.Fprintf(stderr, "ttypal ctl: %v\n", err)
		return 1
	}
	resp, err := client.Request(req)
	if err != nil {
		fmt.Fprintf(stderr, "ttypal ctl: %v\n", err)
		return 1
	}
	// probe is a "read the console now" command: print the console text, not
	// the JSON envelope.
	if rest[0] == "probe" && resp["status"] == "ok" {
		if out, ok := resp["output"].(string); ok {
			fmt.Fprint(stdout, out)
			if out != "" && !strings.HasSuffix(out, "\n") {
				fmt.Fprintln(stdout)
			}
			return 0
		}
	}
	enc := json.NewEncoder(stdout)
	_ = enc.Encode(resp)
	if resp["status"] != "ok" {
		return 1
	}
	return 0
}

// RunTail implements `ttypal tail` by following the session log file.
func RunTail(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("ttypal tail", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var flags controlFlags
	flags.add(fs)
	last := fs.Int64("last", 4096, "show the last N bytes on start")
	follow := fs.Bool("follow", true, "keep following new output")
	if err := fs.Parse(args); err != nil {
		return 2
	}

	client, err := flags.client()
	if err != nil {
		fmt.Fprintf(stderr, "ttypal tail: %v\n", err)
		return 1
	}
	resp, err := client.Request(map[string]any{"cmd": "status"})
	if err != nil {
		fmt.Fprintf(stderr, "ttypal tail: %v\n", err)
		return 1
	}
	data, _ := resp["data"].(map[string]any)
	logPath, _ := data["log"].(string)
	if logPath == "" {
		fmt.Fprintln(stderr, "ttypal tail: session has no log path")
		return 1
	}
	f, err := os.Open(logPath)
	if err != nil {
		fmt.Fprintf(stderr, "ttypal tail: %v\n", err)
		return 1
	}
	defer func() { _ = f.Close() }()

	info, _ := f.Stat()
	if *last > 0 {
		if info != nil {
			offset := info.Size() - *last
			if offset < 0 {
				offset = 0
			}
			_, _ = f.Seek(offset, io.SeekStart)
		}
	}
	buf := make([]byte, 64<<10)
	for {
		// Drain to EOF on every pass: one 4 KiB read per poll cannot keep up
		// with a 1.5 Mbaud session (~150 KB/s).
		for {
			n, err := f.Read(buf)
			if n > 0 {
				if _, werr := stdout.Write(buf[:n]); werr != nil {
					return 0
				}
			}
			if err == io.EOF {
				break
			}
			if err != nil {
				fmt.Fprintf(stderr, "ttypal tail: %v\n", err)
				return 1
			}
		}
		if !*follow {
			return 0
		}
		// The writer rotates by renaming the active file. Follow the new
		// inode instead of staying on the archived one.
		if st, err := os.Stat(logPath); err == nil {
			if info == nil || !os.SameFile(info, st) {
				nf, err := os.Open(logPath)
				if err == nil {
					_ = f.Close()
					f, info = nf, st
					continue
				}
			}
		}
		time.Sleep(tailPollInterval)
	}
}

// tailPollInterval is how often `ttypal tail` checks the log for new bytes.
const tailPollInterval = 50 * time.Millisecond
