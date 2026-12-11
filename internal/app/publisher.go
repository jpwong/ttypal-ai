package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"

	"gitlab.gz.cvte.cn/lubo/system/ttypal/internal/api"
	"gitlab.gz.cvte.cn/lubo/system/ttypal/internal/bridge"
	"gitlab.gz.cvte.cn/lubo/system/ttypal/internal/config"
	"gitlab.gz.cvte.cn/lubo/system/ttypal/internal/link"
	"gitlab.gz.cvte.cn/lubo/system/ttypal/internal/pump"
	"gitlab.gz.cvte.cn/lubo/system/ttypal/internal/ringbuf"
	"gitlab.gz.cvte.cn/lubo/system/ttypal/internal/serial"
	"gitlab.gz.cvte.cn/lubo/system/ttypal/internal/session"
)

// publisher owns the optional bridge connection for a client session and can
// start/stop it at runtime.
type publisher struct {
	mu         sync.Mutex
	configured bool
	disabled   bool
	cfg        config.Config
	serial     serial.Config
	ring       *ringbuf.Ring
	dev        session.Device
	dial       link.Dialer
	bootID     string
	version    string
	log        *slog.Logger
	base       context.Context

	gen        int
	cancel     context.CancelFunc
	rt         *bridge.Runtime
	lastErr    string
	shareRO    bool
	lastStatus *pump.Status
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

// Disable forbids configuring or starting the publisher. Attach sessions use it
// so a read-only remote attachment cannot be re-published as a writable bridge
// device (which would launder the relay ACL).
func (p *publisher) Disable() {
	p.mu.Lock()
	p.disabled = true
	p.mu.Unlock()
}

// OnSerialStatus records the latest serial status and forwards it to the running
// bridge runtime. The publisher is the only place that knows the runtime, so the
// pump reports here instead of directly to the runtime.
func (p *publisher) OnSerialStatus(st pump.Status) {
	p.mu.Lock()
	p.lastStatus = &st
	rt := p.rt
	p.mu.Unlock()
	if rt != nil {
		rt.OnSerialStatus(st)
	}
}

// Configure sets or replaces the relay settings at runtime. The bridge must be
// stopped while changing the configuration.
func (p *publisher) Configure(relayURL, platformID, endpointID, token, caFile string, insecure bool) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.disabled {
		return errors.New("re-sharing a remote attachment is not allowed")
	}
	if p.cancel != nil {
		return errors.New("stop the bridge before changing its configuration")
	}
	cfg := config.Default()
	cfg.Serial = p.serial
	cfg.Platform.ID = platformID
	cfg.Endpoint.ID = endpointID
	cfg.Relay.URL = relayURL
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
		if p.disabled {
			return errors.New("re-sharing a remote attachment is not allowed")
		}
		if !p.configured {
			return errors.New("bridge is not configured (missing --bridge-relay/--bridge-platform/--bridge-endpoint/--bridge-token)")
		}
		if p.cancel != nil {
			return nil
		}
		p.gen++
		gen := p.gen
		ctx, cancel := context.WithCancel(p.base)
		rt := bridge.New(p.cfg, p.ring, p.dev, p.dial, p.bootID, p.version, p.log)
		rt.SetShareReadOnly(p.shareRO)
		if p.lastStatus != nil {
			// Apply the state the pump already reported before the bridge existed.
			rt.OnSerialStatus(*p.lastStatus)
		}
		p.cancel = cancel
		p.rt = rt
		p.lastErr = ""
		if p.cfg.Relay.Insecure {
			p.log.Warn("relay TLS verification is disabled (insecure); do not use this in production")
		}
		p.log.Info("bridge publisher starting", "platform", p.cfg.Platform.ID, "endpoint", p.cfg.Endpoint.ID, "relay", p.cfg.Relay.URL)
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
		st.PlatformID = p.cfg.Platform.ID
		st.EndpointID = p.cfg.Endpoint.ID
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
