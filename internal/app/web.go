package app

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"os"

	"gitlab.gz.cvte.cn/lubo/system/ttypal/internal/web"
)

// startWebGateway serves the read-only browser console for a running session.
//
// readyFD, when >= 0, receives one JSON line with the URL and token so a
// desktop shell can open the page without parsing logs or guessing the port.
func startWebGateway(src web.Source, addr, token, session string, baud, readyFD int, write bool, logger *slog.Logger) (*web.Server, error) {
	srv := web.New(src, web.Options{
		Session: session,
		Baud:    baud,
		Token:   token,
		Write:   write,
		Logger:  logger,
	})
	if err := srv.Start(addr); err != nil {
		return nil, err
	}
	if readyFD >= 0 {
		if err := writeWebReady(readyFD, srv.URL(), srv.Token()); err != nil {
			_ = srv.Close()
			return nil, err
		}
	}
	return srv, nil
}

// writeWebReady publishes the gateway coordinates on an inherited descriptor.
// Standard streams are refused: closing the descriptor afterwards must never
// take the process's own stdout or stderr with it.
func writeWebReady(fd int, url, token string) error {
	if fd <= 2 {
		return fmt.Errorf("web: --web-ready-fd must be an inherited descriptor (3 or higher), got %d", fd)
	}
	f := os.NewFile(uintptr(fd), "ttypal-web-ready")
	if f == nil {
		return fmt.Errorf("web: file descriptor %d is not usable", fd)
	}
	defer f.Close()
	return json.NewEncoder(f).Encode(map[string]string{
		"url":   url,
		"token": token,
	})
}
