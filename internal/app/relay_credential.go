package app

import (
	"bytes"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"syscall"

	"github.com/BurntSushi/toml"

	"gitlab.gz.cvte.cn/lubo/system/ttypal/internal/protocol"
	"gitlab.gz.cvte.cn/lubo/system/ttypal/internal/relay"
)

// defaultRelayPIDFile is where the packaged unit writes the relay pid.
const defaultRelayPIDFile = "/run/ttypal/relay.pid"

// credentialStdin and reloadSignal are swapped in tests so a credential
// command never reads the test runner's stdin or signals the test process.
var (
	credentialStdin io.Reader = os.Stdin
	reloadSignal              = func(pid int) error {
		p, err := os.FindProcess(pid)
		if err != nil {
			return err
		}
		return p.Signal(syscall.SIGHUP)
	}
)

// RunRelayCredential implements `ttypal relay credential add|list|revoke`.
// Credential files live in auth.credentials_dir, one file per credential.
func RunRelayCredential(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprintln(stderr, "usage: ttypal relay credential add|list|revoke [flags]")
		return 2
	}
	switch args[0] {
	case "add":
		return runCredentialAdd(args[1:], stdout, stderr)
	case "list", "ls":
		return runCredentialList(args[1:], stdout, stderr)
	case "revoke", "rm":
		return runCredentialRevoke(args[1:], stdout, stderr)
	default:
		fmt.Fprintf(stderr, "ttypal relay credential: unknown subcommand %q\n", args[0])
		return 2
	}
}

type credentialOptions struct {
	config   string
	dir      string
	pidFile  string
	json     bool
	noReload bool
}

func (o *credentialOptions) register(fs *flag.FlagSet) {
	fs.StringVar(&o.config, "config", "", "path to relay.toml")
	fs.StringVar(&o.dir, "dir", "", "override auth.credentials_dir")
	fs.StringVar(&o.pidFile, "pid-file", "", "override [server].pid_file")
	fs.BoolVar(&o.json, "json", false, "print JSON")
	fs.BoolVar(&o.noReload, "no-reload", false, "update the file without reloading the running relay")
}

// resolve loads the relay config (when given) and requires a credentials
// directory: adding or revoking a single file only makes sense there.
func (o *credentialOptions) resolve() (relay.Auth, error) {
	if o.config == "" && o.dir == "" {
		return relay.Auth{}, fmt.Errorf("pass --config or --dir")
	}
	auth := relay.Auth{}
	if o.config != "" {
		cfg, err := relay.Load(o.config)
		if err != nil {
			return relay.Auth{}, err
		}
		auth = cfg.Auth
		if o.pidFile == "" {
			o.pidFile = cfg.Server.PIDFile
		}
	}
	if o.dir != "" {
		auth.CredentialsDir = o.dir
	}
	if strings.TrimSpace(auth.CredentialsDir) == "" {
		return relay.Auth{}, fmt.Errorf("auth.credentials_dir is not configured; pass --dir")
	}
	return auth, nil
}

// reload sends SIGHUP to the running relay. A failure leaves the file in place
// so a later reload or a restart still applies it; the caller reports it.
func (o *credentialOptions) reload() error {
	if o.noReload {
		return nil
	}
	pidFile := o.pidFile
	if pidFile == "" {
		pidFile = defaultRelayPIDFile
	}
	data, err := os.ReadFile(pidFile)
	if err != nil {
		return fmt.Errorf("read pid file %s: %w (set [server].pid_file, pass --pid-file, or use --no-reload)", pidFile, err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil || pid <= 0 {
		return fmt.Errorf("invalid pid file %s", pidFile)
	}
	if err := reloadSignal(pid); err != nil {
		return fmt.Errorf("signal relay pid %d: %w", pid, err)
	}
	return nil
}

func runCredentialAdd(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("ttypal relay credential add", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var opts credentialOptions
	opts.register(fs)
	name := fs.String("name", "", "credential name")
	var publish, consume stringList
	fs.Var(&publish, "publish", "publish scope as platform/endpoint[,endpoint] (repeatable)")
	fs.Var(&consume, "consume", "consume scope as platform/endpoint[,endpoint][@rw|@ro] (repeatable, default ro)")
	readStdin := fs.Bool("token-stdin", false, "read the token from stdin instead of generating one")
	force := fs.Bool("force", false, "overwrite an existing credential file")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if *name == "" {
		fmt.Fprintln(stderr, "ttypal relay credential add: --name is required")
		return 2
	}
	if !protocol.ValidName(*name) {
		fmt.Fprintf(stderr, "ttypal relay credential add: invalid credential name %q\n", *name)
		return 2
	}
	auth, err := opts.resolve()
	if err != nil {
		fmt.Fprintf(stderr, "ttypal relay credential add: %v\n", err)
		return 1
	}
	if err := os.MkdirAll(auth.CredentialsDir, 0o700); err != nil {
		fmt.Fprintf(stderr, "ttypal relay credential add: %v\n", err)
		return 1
	}

	cred := relay.Credential{}
	for _, raw := range publish {
		scope, err := parsePublishScope(raw)
		if err != nil {
			fmt.Fprintf(stderr, "ttypal relay credential add: %v\n", err)
			return 2
		}
		cred.Publish = append(cred.Publish, scope)
	}
	for _, raw := range consume {
		scope, err := parseConsumeScope(raw)
		if err != nil {
			fmt.Fprintf(stderr, "ttypal relay credential add: %v\n", err)
			return 2
		}
		cred.Consume = append(cred.Consume, scope)
	}
	if len(cred.Publish)+len(cred.Consume) == 0 {
		fmt.Fprintln(stderr, "ttypal relay credential add: at least one --publish or --consume scope is required")
		return 2
	}

	generated := false
	if *readStdin {
		data, err := io.ReadAll(io.LimitReader(credentialStdin, 4096))
		if err != nil {
			fmt.Fprintf(stderr, "ttypal relay credential add: read stdin: %v\n", err)
			return 1
		}
		cred.Token = strings.TrimSpace(string(data))
	} else {
		cred.Token, err = generateCredentialToken()
		if err != nil {
			fmt.Fprintf(stderr, "ttypal relay credential add: generate token: %v\n", err)
			return 1
		}
		generated = true
	}
	if strings.TrimSpace(cred.Token) == "" {
		fmt.Fprintln(stderr, "ttypal relay credential add: token must not be empty")
		return 1
	}
	if strings.HasPrefix(cred.Token, "REPLACE") {
		fmt.Fprintln(stderr, "ttypal relay credential add: token must not use the REPLACE* placeholder")
		return 1
	}

	path := filepath.Join(auth.CredentialsDir, *name+".toml")
	_, statErr := os.Lstat(path)
	ownFile := statErr == nil
	if statErr != nil && !os.IsNotExist(statErr) {
		fmt.Fprintf(stderr, "ttypal relay credential add: %v\n", statErr)
		return 1
	}
	if ownFile && !*force {
		fmt.Fprintf(stderr, "ttypal relay credential add: %s already exists; pass --force to replace it\n", path)
		return 1
	}
	// Refuse to add on top of an invalid table: the next restart would fail.
	existing, _, err := relay.LoadAuth(auth)
	if err != nil {
		fmt.Fprintf(stderr, "ttypal relay credential add: refusing to modify credentials while a source is invalid: %v\n", err)
		return 1
	}
	if _, ok := existing.Credentials[*name]; ok && !(ownFile && *force) {
		fmt.Fprintf(stderr, "ttypal relay credential add: credential %q is already defined in another source\n", *name)
		return 1
	}
	if owner, _, ok := existing.Auth(cred.Token); ok && !(ownFile && *force && owner == *name) {
		fmt.Fprintf(stderr, "ttypal relay credential add: token is already used by credential %q\n", owner)
		return 1
	}
	if err := writeCredentialFile(auth.CredentialsDir, *name, cred); err != nil {
		fmt.Fprintf(stderr, "ttypal relay credential add: %v\n", err)
		return 1
	}

	reloadErr := opts.reload()
	reloaded := reloadErr == nil && !opts.noReload

	if opts.json {
		out := struct {
			Name     string `json:"name"`
			File     string `json:"file"`
			Token    string `json:"token,omitempty"`
			Reloaded bool   `json:"reloaded"`
		}{Name: *name, File: path, Reloaded: reloaded}
		if generated {
			out.Token = cred.Token
		}
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		if err := enc.Encode(out); err != nil {
			fmt.Fprintf(stderr, "ttypal relay credential add: %v\n", err)
			return 1
		}
	} else {
		if generated {
			fmt.Fprintln(stdout, cred.Token)
		}
		fmt.Fprintf(stderr, "wrote %s\n", path)
	}
	if reloadErr != nil {
		fmt.Fprintf(stderr, "ttypal relay credential add: warning: %v\n", reloadErr)
		fmt.Fprintln(stderr, "the file is written; apply it with \"ttypal relay reload\" or \"systemctl reload ttypal-relay\"")
		return 1
	}
	return 0
}

func runCredentialList(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("ttypal relay credential list", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var opts credentialOptions
	opts.register(fs)
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if opts.config == "" && opts.dir == "" {
		fmt.Fprintln(stderr, "ttypal relay credential list: pass --config or --dir")
		return 2
	}
	auth := relay.Auth{}
	if opts.config != "" {
		cfg, err := relay.Load(opts.config)
		if err != nil {
			fmt.Fprintf(stderr, "ttypal relay credential list: %v\n", err)
			return 1
		}
		auth = cfg.Auth
	}
	if opts.dir != "" {
		auth.CredentialsDir = opts.dir
	}
	tokens, warnings, err := relay.LoadAuth(auth)
	if err != nil {
		fmt.Fprintf(stderr, "ttypal relay credential list: %v\n", err)
		return 1
	}
	for _, w := range warnings {
		fmt.Fprintf(stderr, "ttypal relay credential list: warning: %s\n", w)
	}
	names := make([]string, 0, len(tokens.Credentials))
	for name := range tokens.Credentials {
		names = append(names, name)
	}
	sort.Strings(names)

	if opts.json {
		type view struct {
			Name    string           `json:"name"`
			Publish []protocol.Scope `json:"publish,omitempty"`
			Consume []protocol.Scope `json:"consume,omitempty"`
		}
		out := make([]view, 0, len(names))
		for _, name := range names {
			c := tokens.Credentials[name]
			out = append(out, view{Name: name, Publish: c.Publish, Consume: c.Consume})
		}
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		if err := enc.Encode(struct {
			Credentials []view `json:"credentials"`
		}{Credentials: out}); err != nil {
			fmt.Fprintf(stderr, "ttypal relay credential list: %v\n", err)
			return 1
		}
		return 0
	}

	fmt.Fprintf(stdout, "%-24s %-32s %s\n", "NAME", "PUBLISH", "CONSUME")
	for _, name := range names {
		c := tokens.Credentials[name]
		fmt.Fprintf(stdout, "%-24s %-32s %s\n", name, formatScopes(c.Publish, false), formatScopes(c.Consume, true))
	}
	return 0
}

func runCredentialRevoke(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("ttypal relay credential revoke", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var opts credentialOptions
	opts.register(fs)
	name := fs.String("name", "", "credential name")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if *name == "" {
		fmt.Fprintln(stderr, "ttypal relay credential revoke: --name is required")
		return 2
	}
	if !protocol.ValidName(*name) {
		fmt.Fprintf(stderr, "ttypal relay credential revoke: invalid credential name %q\n", *name)
		return 2
	}
	auth, err := opts.resolve()
	if err != nil {
		fmt.Fprintf(stderr, "ttypal relay credential revoke: %v\n", err)
		return 1
	}

	path := filepath.Join(auth.CredentialsDir, *name+".toml")
	info, err := os.Lstat(path)
	if err != nil {
		if os.IsNotExist(err) {
			fmt.Fprintf(stderr, "ttypal relay credential revoke: %s not found\n", path)
			fmt.Fprintln(stderr, "only <name>.toml files in auth.credentials_dir are managed here; edit auth.tokens_file or other files manually")
			return 1
		}
		fmt.Fprintf(stderr, "ttypal relay credential revoke: %v\n", err)
		return 1
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		fmt.Fprintf(stderr, "ttypal relay credential revoke: %s is not a regular file\n", path)
		return 1
	}
	t, err := relay.LoadTokens(path)
	if err != nil {
		fmt.Fprintf(stderr, "ttypal relay credential revoke: %v\n", err)
		return 1
	}
	if len(t.Credentials) != 1 {
		fmt.Fprintf(stderr, "ttypal relay credential revoke: %s defines %d credentials; refusing to delete it\n", path, len(t.Credentials))
		return 1
	}
	if _, ok := t.Credentials[*name]; !ok {
		fmt.Fprintf(stderr, "ttypal relay credential revoke: %s does not define %q\n", path, *name)
		return 1
	}
	if err := os.Remove(path); err != nil {
		fmt.Fprintf(stderr, "ttypal relay credential revoke: %v\n", err)
		return 1
	}
	syncDir(auth.CredentialsDir)

	reloadErr := opts.reload()
	reloaded := reloadErr == nil && !opts.noReload
	if opts.json {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		if err := enc.Encode(struct {
			Name     string `json:"name"`
			File     string `json:"file"`
			Reloaded bool   `json:"reloaded"`
		}{Name: *name, File: path, Reloaded: reloaded}); err != nil {
			fmt.Fprintf(stderr, "ttypal relay credential revoke: %v\n", err)
			return 1
		}
	} else {
		fmt.Fprintf(stderr, "removed %s\n", path)
	}
	if reloadErr != nil {
		fmt.Fprintf(stderr, "ttypal relay credential revoke: warning: %v\n", reloadErr)
		fmt.Fprintln(stderr, "the file is removed; apply it with \"ttypal relay reload\" or \"systemctl reload ttypal-relay\"")
		return 1
	}
	return 0
}

// RunRelayReload implements `ttypal relay reload`: SIGHUP the running relay so
// it re-reads every credential source without dropping connections.
func RunRelayReload(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("ttypal relay reload", flag.ContinueOnError)
	fs.SetOutput(stderr)
	configPath := fs.String("config", "", "path to relay.toml")
	pidFile := fs.String("pid-file", "", "pid file written by the relay")
	jsonOut := fs.Bool("json", false, "print JSON")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if *pidFile == "" && *configPath != "" {
		cfg, err := relay.Load(*configPath)
		if err != nil {
			fmt.Fprintf(stderr, "ttypal relay reload: %v\n", err)
			return 1
		}
		*pidFile = cfg.Server.PIDFile
	}
	if *pidFile == "" {
		*pidFile = defaultRelayPIDFile
	}
	data, err := os.ReadFile(*pidFile)
	if err != nil {
		fmt.Fprintf(stderr, "ttypal relay reload: read pid file %s: %v\n", *pidFile, err)
		fmt.Fprintln(stderr, "set [server].pid_file in relay.toml, or use \"systemctl reload ttypal-relay\"")
		return 1
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil || pid <= 0 {
		fmt.Fprintf(stderr, "ttypal relay reload: invalid pid file %s\n", *pidFile)
		return 1
	}
	if err := reloadSignal(pid); err != nil {
		fmt.Fprintf(stderr, "ttypal relay reload: signal pid %d: %v\n", pid, err)
		return 1
	}
	if *jsonOut {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		if err := enc.Encode(struct {
			PID int `json:"pid"`
		}{PID: pid}); err != nil {
			fmt.Fprintf(stderr, "ttypal relay reload: %v\n", err)
			return 1
		}
	} else {
		fmt.Fprintf(stdout, "reloaded relay pid %d\n", pid)
	}
	return 0
}

func parsePublishScope(raw string) (protocol.Scope, error) {
	scope, err := parseScope("--publish", raw)
	if err != nil {
		return protocol.Scope{}, err
	}
	if scope.Mode != "" {
		return protocol.Scope{}, fmt.Errorf("--publish %q must not set a mode", raw)
	}
	return scope, nil
}

func parseConsumeScope(raw string) (protocol.Scope, error) {
	scope, err := parseScope("--consume", raw)
	if err != nil {
		return protocol.Scope{}, err
	}
	if scope.Mode == "" {
		scope.Mode = "ro"
	}
	if scope.Mode != "rw" && scope.Mode != "ro" {
		return protocol.Scope{}, fmt.Errorf("--consume %q: mode must be rw or ro", raw)
	}
	return scope, nil
}

// parseScope reads "platform/endpoint[,endpoint][@mode]". Platform and
// endpoint names cannot contain '/', so the first slash is unambiguous. A
// trailing @rw or @ro is reserved for the consume mode.
func parseScope(flagName, raw string) (protocol.Scope, error) {
	platform, rest, ok := strings.Cut(raw, "/")
	if !ok || platform == "" || rest == "" {
		return protocol.Scope{}, fmt.Errorf("%s %q must be platform/endpoint[,endpoint][@rw|@ro]", flagName, raw)
	}
	mode := ""
	if value, suffix, found := strings.Cut(rest, "@"); found {
		rest, mode = value, suffix
	}
	if !protocol.ValidName(platform) {
		return protocol.Scope{}, fmt.Errorf("%s %q: invalid platform name", flagName, raw)
	}
	parts := strings.Split(rest, ",")
	endpoints := make([]string, 0, len(parts))
	for _, part := range parts {
		part = strings.TrimSpace(part)
		if part == "" {
			return protocol.Scope{}, fmt.Errorf("%s %q: empty endpoint pattern", flagName, raw)
		}
		if strings.ContainsRune(part, '/') {
			return protocol.Scope{}, fmt.Errorf("%s %q: endpoint pattern must not contain '/'", flagName, raw)
		}
		endpoints = append(endpoints, part)
	}
	return protocol.Scope{Platform: platform, Endpoints: endpoints, Mode: mode}, nil
}

func generateCredentialToken() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return "ttypal_" + base64.RawURLEncoding.EncodeToString(b), nil
}

func writeCredentialFile(dir, name string, cred relay.Credential) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	path := filepath.Join(dir, name+".toml")
	if info, err := os.Lstat(path); err == nil && info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("%s is a symlink", path)
	}

	var buf bytes.Buffer
	buf.WriteString("# managed by `ttypal relay credential`; manual edits are overwritten\n")
	if err := toml.NewEncoder(&buf).Encode(relay.Tokens{
		Credentials: map[string]relay.Credential{name: cred},
	}); err != nil {
		return err
	}

	tmp, err := os.CreateTemp(dir, "."+name+".*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(buf.Bytes()); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		return err
	}
	syncDir(dir)
	return nil
}

func syncDir(dir string) {
	if d, err := os.Open(dir); err == nil {
		_ = d.Sync()
		_ = d.Close()
	}
}

func formatScopes(scopes []protocol.Scope, consume bool) string {
	if len(scopes) == 0 {
		return "-"
	}
	parts := make([]string, 0, len(scopes))
	for _, s := range scopes {
		value := s.Platform + "/" + strings.Join(s.Endpoints, ",")
		if consume && s.Mode != "" {
			value += "@" + s.Mode
		}
		parts = append(parts, value)
	}
	return strings.Join(parts, " ")
}

// stringList implements flag.Value for repeatable flags.
type stringList []string

func (s *stringList) String() string { return strings.Join(*s, ",") }

func (s *stringList) Set(v string) error {
	*s = append(*s, v)
	return nil
}
