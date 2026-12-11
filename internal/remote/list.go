package remote

import (
	"context"
	"fmt"
	"net"
	"time"

	"gitlab.gz.cvte.cn/lubo/system/ttypal/internal/link"
	"gitlab.gz.cvte.cn/lubo/system/ttypal/internal/protocol"
)

// ListOptions describes one relay LIST_REQ.
type ListOptions struct {
	URL        string
	CAFile     string
	CAPEM      string
	ServerName string
	Insecure   bool
	Token      string
	Timeout    time.Duration
}

// List asks the relay which endpoints the credential may see. The relay already
// filters the response by the credential's publish/consume scopes, so the
// caller can show the result directly.
func List(ctx context.Context, opts ListOptions) (protocol.ListResponse, error) {
	var out protocol.ListResponse
	dial, err := link.NewTLSDialer(link.TLSConfig{
		URL:        opts.URL,
		CAFile:     opts.CAFile,
		CAPEM:      opts.CAPEM,
		ServerName: opts.ServerName,
		Insecure:   opts.Insecure,
	})
	if err != nil {
		return out, err
	}
	timeout := opts.Timeout
	if timeout <= 0 {
		timeout = 5 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	conn, err := dial(ctx)
	if err != nil {
		return out, err
	}
	defer conn.Close()
	return listOnConn(conn, opts.Token)
}

func listOnConn(conn net.Conn, token string) (protocol.ListResponse, error) {
	var out protocol.ListResponse
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	f, err := protocol.NewJSONFrame(protocol.ListReq, map[string]any{
		"protocol": protocol.Version,
		"token":    token,
	})
	if err != nil {
		return out, err
	}
	if err := protocol.WriteFrame(conn, f); err != nil {
		return out, fmt.Errorf("list: write: %w", err)
	}
	resp, err := protocol.ReadFrameLimit(conn, protocol.MaxPayload)
	if err != nil {
		return out, fmt.Errorf("list: read: %w", err)
	}
	if resp.Type == protocol.Error {
		var e struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		}
		_ = resp.DecodeJSON(&e)
		if e.Code == "" {
			e.Code = "error"
		}
		return out, fmt.Errorf("list: %s: %s", e.Code, e.Message)
	}
	if resp.Type != protocol.ListResp {
		return out, fmt.Errorf("list: unexpected frame %s", resp.Type)
	}
	if err := resp.DecodeJSON(&out); err != nil {
		return out, fmt.Errorf("list: decode: %w", err)
	}
	return out, nil
}
