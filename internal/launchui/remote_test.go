package launchui

import (
	"testing"

	"github.com/rivo/tview"

	"gitlab.gz.cvte.cn/lubo/system/ttypal/internal/protocol"
)

func TestApplyRemoteTargetsFiltersAndSelects(t *testing.T) {
	u := &UI{
		status:          tview.NewTextView(),
		remoteEndpoints: map[string][]string{},
	}
	u.w.attachPlatform = tview.NewDropDown()
	u.w.attachEndpoint = tview.NewDropDown()

	u.applyRemoteTargets(protocol.ListResponse{
		Platforms: []protocol.PlatformInfo{
			{
				PlatformID: "tester-01",
				Endpoints: []protocol.EndpointInfo{
					{EndpointID: "ps25", Online: true, Busy: false},
					{EndpointID: "ps26", Online: true, Busy: true},
					{EndpointID: "ps27", Online: false},
				},
			},
		},
	})

	if got := dropDownValue(u.w.attachPlatform); got != "tester-01" {
		t.Fatalf("platform = %q", got)
	}
	if got := dropDownValue(u.w.attachEndpoint); got != "ps25" {
		t.Fatalf("endpoint = %q", got)
	}
	if len(u.remoteEndpoints["tester-01"]) != 1 {
		t.Fatalf("endpoints = %v", u.remoteEndpoints["tester-01"])
	}
}

func TestApplyRemoteTargetsEmpty(t *testing.T) {
	u := &UI{
		status:          tview.NewTextView(),
		remoteEndpoints: map[string][]string{},
	}
	u.w.attachPlatform = tview.NewDropDown()
	u.w.attachEndpoint = tview.NewDropDown()

	u.applyRemoteTargets(protocol.ListResponse{})
	if got := dropDownValue(u.w.attachPlatform); got != "" {
		t.Fatalf("platform = %q, want empty", got)
	}
	if got := dropDownValue(u.w.attachEndpoint); got != "" {
		t.Fatalf("endpoint = %q, want empty", got)
	}
}

func TestApplyBridgeTargets(t *testing.T) {
	u := &UI{
		status:          tview.NewTextView(),
		bridgeEndpoints: map[string][]string{},
	}
	u.w.bridgePlatform = tview.NewDropDown()
	u.w.bridgeEndpoint = tview.NewInputField()

	u.applyBridgeTargets(protocol.ListResponse{
		Publish: []protocol.Scope{
			{Platform: "tester-01", Endpoints: []string{"ps25"}},
		},
	})
	if got := dropDownValue(u.w.bridgePlatform); got != "tester-01" {
		t.Fatalf("platform = %q", got)
	}
	if got := u.w.bridgeEndpoint.GetText(); got != "ps25" {
		t.Fatalf("endpoint = %q", got)
	}
}

func TestApplyBridgeTargetsWildcardDoesNotFillEndpoint(t *testing.T) {
	u := &UI{
		status:          tview.NewTextView(),
		bridgeEndpoints: map[string][]string{},
	}
	u.w.bridgePlatform = tview.NewDropDown()
	u.w.bridgeEndpoint = tview.NewInputField()

	u.applyBridgeTargets(protocol.ListResponse{
		Publish: []protocol.Scope{
			{Platform: "tester-01", Endpoints: []string{"*"}},
		},
	})
	if got := u.w.bridgeEndpoint.GetText(); got != "" {
		t.Fatalf("endpoint = %q, want empty", got)
	}
	if got := dropDownValue(u.w.bridgePlatform); got != "tester-01" {
		t.Fatalf("platform = %q", got)
	}
}
