package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"

	"github.com/jpwong/ttypal-ai/go/internal/api"
	"github.com/jpwong/ttypal-ai/go/internal/bridge"
	"github.com/jpwong/ttypal-ai/go/internal/config"
	"github.com/jpwong/ttypal-ai/go/internal/link"
	"github.com/jpwong/ttypal-ai/go/internal/ringbuf"
	"github.com/jpwong/ttypal-ai/go/internal/serial"
	"github.com/jpwong/ttypal-ai/go/internal/session"
)

// publisher owns the optional bridge connection for a client session and can
// start/stop it at runtime.
type publisher struct {
	mu         sync.Mutex
	configured bool
	cfg        config.Config
	serial     serial.Config
	ring       *ringbuf.Ring
	dev        session.Device
	dial       link.Dialer
	bootID     string
	version    string
	log        *slog.Logger
	base       context.Context

	gen     int
	cancel  context.CancelFunc
	rt      *bridge.Runtime
	lastErr string
	shareRO bool
}

func newPublisher(base context.Context, cfg *config.Config, serialCfg serial.Config, ring *ringbuf.Ring, dev session.Device, dial link.Dialer, bootID, version string, logger *slog.Logger, shareRO bool) *publisher {
	p := &publisher{
		ring:    ring,
		dev:     dev,
		serial:  serialCfg,
		bootID:  bootID,
		version: version,
		log:     logger,
		base:    base,
		shareRO: shareRO,
	}
	if cfg != nil {
		p.configured = true
		p.cfg = *cfg
		p.dial = dial
	}
	return p
}

// Configure sets or replaces the relay settings at runtime. The bridge must be
// stopped while changing the configuration.
func (p *publisher) Configure(relayURL, deviceID, token, caFile string, insecure bool) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.cancel != nil {
		return errors.New("stop the bridge before changing its configuration")
	}
	cfg := config.Default()
	cfg.Serial = p.serial
	cfg.Relay.URL = relayURL
	cfg.Relay.DeviceID = deviceID
	cfg.Relay.Token = token
	cfg.Relay.CAFile = caFile
	cfg.Relay.Insecure = insecure
	if err := cfg.Validate(); err != nil {
		return err
	}
	dial, err := link.NewTLSDialer(link.TLSConfig{
		URL:      cfg.Relay.URL,
		CAFile:   cfg.Relay.CAFile,
		Insecure: cfg.Relay.Insecure,
	})
	if err != nil {
		return err
	}
	p.cfg = cfg
	p.dial = dial
	p.configured = true
	p.lastErr = ""
	return nil
}

// SetEnabled starts or stops the bridge publisher.
func (p *publisher) SetEnabled(on bool) error {
	p.mu.Lock()
	defer p.mu.Unlock()

	if on {
		if !p.configured {
			return errors.New("bridge is not configured (missing --bridge-relay/--bridge-device/--bridge-token)")
		}
		if p.cancel != nil {
			return nil
		}
		p.gen++
		gen := p.gen
		ctx, cancel := context.WithCancel(p.base)
		rt := bridge.New(p.cfg, p.ring, p.dev, p.dial, p.bootID, p.version, p.log)
		rt.SetShareReadOnly(p.shareRO)
		p.cancel = cancel
		p.rt = rt
		p.lastErr = ""
		p.log.Info("bridge publisher starting", "device_id", p.cfg.Relay.DeviceID, "relay", p.cfg.Relay.URL)
		go func() {
			err := rt.Run(ctx)
			p.mu.Lock()
			if p.gen == gen {
				p.cancel = nil
				p.rt = nil
				if err != nil && ctx.Err() == nil {
					p.lastErr = err.Error()
					p.log.Error("bridge publisher stopped", "err", err)
				}
			}
			p.mu.Unlock()
		}()
		return nil
	}

	if p.cancel != nil {
		p.cancel()
		p.cancel = nil
	}
	p.rt = nil
	return nil
}

// Status reports the current publisher state.
func (p *publisher) Status() api.BridgeStatus {
	p.mu.Lock()
	defer p.mu.Unlock()
	st := api.BridgeStatus{
		Enabled: p.cancel != nil,
		State:   "off",
		Error:   p.lastErr,
	}
	if st.Enabled {
		st.State = "running"
	}
	if p.configured {
		st.DeviceID = p.cfg.Relay.DeviceID
		st.Relay = p.cfg.Relay.URL
	}
	return st
}

// ShareMode returns "rw" or "ro".
func (p *publisher) ShareMode() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.shareRO {
		return "ro"
	}
	return "rw"
}

// SetShareMode switches between rw and ro at runtime.
func (p *publisher) SetShareMode(mode string) error {
	if mode != "rw" && mode != "ro" {
		return fmt.Errorf("share mode must be rw or ro")
	}
	p.mu.Lock()
	p.shareRO = mode == "ro"
	rt := p.rt
	p.mu.Unlock()
	if rt != nil {
		rt.SetShareReadOnly(mode == "ro")
	}
	return nil
}

// Close stops the publisher.
func (p *publisher) Close() {
	p.mu.Lock()
	cancel := p.cancel
	p.cancel = nil
	p.rt = nil
	p.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}
