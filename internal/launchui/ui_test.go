package launchui

import (
	"testing"

	"gitlab.gz.cvte.cn/lubo/system/ttypal/internal/connections"
	"gitlab.gz.cvte.cn/lubo/system/ttypal/internal/launcher"
)

func TestNewUIWithSavedRemoteMode(t *testing.T) {
	st := launcher.DefaultSettings()
	st.Mode = "attach"
	st.AttachConnection = "client"
	conns := connections.File{
		Relays: map[string]connections.Relay{"client": {URL: "tls://relay:7443"}},
		Connections: map[string]connections.Connection{
			"client": {Relay: "client", Token: "t"},
		},
	}
	u := newUI(st, nil, conns, "/tmp/connections.toml")
	if u.activePage != pageRemote {
		t.Fatalf("active page = %q", u.activePage)
	}
}

func TestNewUIWithSavedBridgeMode(t *testing.T) {
	st := launcher.DefaultSettings()
	st.Bridge = true
	st.BridgeConnection = "tester"
	conns := connections.File{
		Relays: map[string]connections.Relay{"tester": {URL: "tls://relay:7443"}},
		Connections: map[string]connections.Connection{
			"tester": {Relay: "tester", Token: "t"},
		},
	}
	u := newUI(st, nil, conns, "/tmp/connections.toml")
	if u.activePage != pageBridge {
		t.Fatalf("active page = %q", u.activePage)
	}
}
