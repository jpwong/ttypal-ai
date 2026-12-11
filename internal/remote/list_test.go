package remote

import (
	"net"
	"testing"
	"time"

	"gitlab.gz.cvte.cn/lubo/system/ttypal/internal/protocol"
)

func TestListOnConn(t *testing.T) {
	client, server := net.Pipe()
	defer client.Close()
	defer server.Close()

	go func() {
		_ = server.SetDeadline(time.Now().Add(2 * time.Second))
		f, err := protocol.ReadFrame(server)
		if err != nil {
			return
		}
		var req struct {
			Protocol int    `json:"protocol"`
			Token    string `json:"token"`
		}
		_ = f.DecodeJSON(&req)
		if f.Type != protocol.ListReq || req.Token != "token" || req.Protocol != protocol.Version {
			return
		}
		resp, _ := protocol.NewJSONFrame(protocol.ListResp, protocol.ListResponse{
			Credential: "client",
			Consume:    []protocol.Scope{{Platform: "tester-01", Endpoints: []string{"*"}, Mode: "rw"}},
			Platforms: []protocol.PlatformInfo{{
				PlatformID: "tester-01",
				Endpoints:  []protocol.EndpointInfo{{EndpointID: "ps25", Online: true, SerialOK: true}},
			}},
		})
		_ = protocol.WriteFrame(server, resp)
	}()

	resp, err := listOnConn(client, "token")
	if err != nil {
		t.Fatal(err)
	}
	if resp.Credential != "client" || len(resp.Consume) != 1 {
		t.Fatalf("response = %+v", resp)
	}
	if len(resp.Platforms) != 1 || resp.Platforms[0].Endpoints[0].EndpointID != "ps25" {
		t.Fatalf("platforms = %+v", resp.Platforms)
	}
}

func TestListOnConnError(t *testing.T) {
	client, server := net.Pipe()
	defer client.Close()
	defer server.Close()

	go func() {
		_ = server.SetDeadline(time.Now().Add(2 * time.Second))
		if _, err := protocol.ReadFrame(server); err != nil {
			return
		}
		resp, _ := protocol.NewJSONFrame(protocol.Error, map[string]any{"code": "auth", "message": "bad token"})
		_ = protocol.WriteFrame(server, resp)
	}()

	if _, err := listOnConn(client, "bad"); err == nil {
		t.Fatal("want auth error")
	}
}
