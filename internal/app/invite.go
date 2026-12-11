package app

import (
	"flag"
	"fmt"
	"io"
	"net"
	"os"
	"strings"

	"gitlab.gz.cvte.cn/lubo/system/ttypal/internal/connections"
	"gitlab.gz.cvte.cn/lubo/system/ttypal/internal/protocol"
	"gitlab.gz.cvte.cn/lubo/system/ttypal/internal/relay"
)

// RunRelayInvite implements `ttypal relay invite`: read the relay credential
// sources and print one ttypal://pair/... URL. It never modifies a credential
// file; use `ttypal relay credential add` to mint a new one.
func RunRelayInvite(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("ttypal relay invite", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var (
		configPath     = fs.String("config", "", "path to relay.toml")
		credential     = fs.String("credential", "", "credential name in tokens.toml or credentials.d")
		url            = fs.String("url", "", "public relay URL (tls://host:port)")
		tokensFile     = fs.String("tokens", "", "override tokens.toml path")
		credentialsDir = fs.String("credentials-dir", "", "override credentials directory")
		certFile       = fs.String("cert", "", "override TLS certificate path")
		caFile         = fs.String("ca", "", "CA bundle to embed (default: server.ca_file or TLS certificate)")
		platform       = fs.String("platform", "", "platform id to embed (default: the credential's only publish platform)")
		outPath        = fs.String("out", "", "write the invite to this file instead of stdout")
	)
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if strings.TrimSpace(*credential) == "" {
		fmt.Fprintln(stderr, "ttypal relay invite: --credential is required")
		return 2
	}
	if !protocol.ValidName(*credential) {
		fmt.Fprintf(stderr, "ttypal relay invite: invalid credential name %q\n", *credential)
		return 2
	}
	cfg, err := relay.Load(*configPath)
	if err != nil {
		fmt.Fprintf(stderr, "ttypal relay invite: %v\n", err)
		return 1
	}
	if *tokensFile != "" {
		cfg.Auth.TokensFile = *tokensFile
	}
	if *credentialsDir != "" {
		cfg.Auth.CredentialsDir = *credentialsDir
	}
	if *certFile != "" {
		cfg.Listen.TLSCert = *certFile
	}
	tokens, warnings, err := relay.LoadAuth(cfg.Auth)
	if err != nil {
		fmt.Fprintf(stderr, "ttypal relay invite: %v\n", err)
		return 1
	}
	for _, w := range warnings {
		fmt.Fprintf(stderr, "ttypal relay invite: warning: %s\n", w)
	}
	cred, ok := tokens.CredentialFor(*credential)
	if !ok {
		fmt.Fprintf(stderr, "ttypal relay invite: unknown credential %q\n", *credential)
		return 1
	}

	publicURL := strings.TrimSpace(*url)
	if publicURL == "" {
		publicURL = strings.TrimSpace(cfg.Server.PublicURL)
	}
	if publicURL == "" {
		host := strings.TrimSpace(cfg.Listen.Host)
		if host == "" || host == "0.0.0.0" || host == "::" {
			fmt.Fprintln(stderr, "ttypal relay invite: set [server].public_url or pass --url (listen.host is a wildcard address)")
			return 1
		}
		publicURL = "tls://" + net.JoinHostPort(host, fmt.Sprintf("%d", cfg.Listen.Port))
	}

	caPath := *caFile
	if caPath == "" {
		caPath = cfg.Server.CAFile
	}
	if caPath == "" {
		caPath = cfg.Listen.TLSCert
	}
	certPEM, err := os.ReadFile(caPath)
	if err != nil {
		fmt.Fprintf(stderr, "ttypal relay invite: read CA: %v\n", err)
		return 1
	}

	invite, err := connections.Invite{
		Version:  1,
		Name:     *credential,
		Relay:    publicURL,
		CAPEM:    string(certPEM),
		Token:    cred.Token,
		Platform: invitePlatform(*platform, cred),
	}.Encode()
	if err != nil {
		fmt.Fprintf(stderr, "ttypal relay invite: %v\n", err)
		return 1
	}
	if *outPath != "" {
		if err := os.WriteFile(*outPath, []byte(invite+"\n"), 0o600); err != nil {
			fmt.Fprintf(stderr, "ttypal relay invite: %v\n", err)
			return 1
		}
		fmt.Fprintf(stdout, "wrote %s\n", *outPath)
		return 0
	}
	fmt.Fprintln(stdout, invite)
	return 0
}

// invitePlatform picks the platform id embedded in an invite. An explicit
// --platform wins; otherwise a credential with exactly one publish platform
// implies it, which is how a per-machine tester credential pairs without the
// tester repeating the name.
func invitePlatform(flag string, cred relay.Credential) string {
	if value := strings.TrimSpace(flag); value != "" {
		return value
	}
	found := ""
	for _, scope := range cred.Publish {
		platform := strings.TrimSpace(scope.Platform)
		if platform == "" || platform == relay.WildcardPlatform {
			continue
		}
		if found != "" && found != platform {
			return ""
		}
		found = platform
	}
	return found
}
