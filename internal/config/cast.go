package config

import (
	"errors"
	"net"
	"net/netip"
	"net/url"
	"os"
	"strings"
)

// CastConfig is "play on a TV" (docs/TV_CAST.md): the server commands DLNA
// TVs of one local network, which fetch the video from a media-only port.
// Env-only and off by default; it runs on the primary only.
type CastConfig struct {
	Enabled bool
	// MediaURL is how the TV reaches the media port: http://<IPv4>:<port>.
	MediaURL string
	// MediaAddr is where the media port listens ("" = every interface, on
	// MediaURL's port).
	MediaAddr string
	// Subnet is the only network the server may command.
	Subnet string
}

// CastNetwork is a validated CastConfig.
type CastNetwork struct {
	MediaURL string
	Listen   string
	Self     netip.Addr
	Subnet   netip.Prefix
}

func applyCastEnv(cfg *Config) {
	c := &cfg.Cast
	if b, ok := envBool("JACKUI_CAST_ENABLED"); ok {
		c.Enabled = b
	}
	for env, dst := range map[string]*string{
		"JACKUI_CAST_MEDIA_URL":  &c.MediaURL,
		"JACKUI_CAST_MEDIA_ADDR": &c.MediaAddr,
		"JACKUI_CAST_SUBNET":     &c.Subnet,
	} {
		if v := strings.TrimSpace(os.Getenv(env)); v != "" {
			*dst = v
		}
	}
}

// minCastSubnetBits keeps the reachable network to a home-sized one.
const minCastSubnetBits = 16

// Network validates the settings. Errors name the variable, never a value.
func (c CastConfig) Network() (CastNetwork, error) {
	var n CastNetwork
	u, err := url.Parse(c.MediaURL)
	if err != nil || u.Scheme != "http" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || strings.Trim(u.Path, "/") != "" {
		return n, errors.New("JACKUI_CAST_MEDIA_URL must be http://<IPv4>:<port>")
	}
	self, err := netip.ParseAddrPort(u.Host)
	if err != nil || !self.Addr().Is4() || !localNetwork(self.Addr()) || self.Port() == 0 {
		return n, errors.New("JACKUI_CAST_MEDIA_URL must be http://<local IPv4>:<port>")
	}
	subnet, err := netip.ParsePrefix(c.Subnet)
	if err != nil || !subnet.Addr().Is4() || !localNetwork(subnet.Addr()) || subnet.Bits() < minCastSubnetBits {
		return n, errors.New("JACKUI_CAST_SUBNET must be a private IPv4 network, /16 or smaller")
	}
	listen := c.MediaAddr
	if listen == "" {
		_, port, _ := net.SplitHostPort(u.Host)
		listen = ":" + port
	}
	if _, _, err := net.SplitHostPort(listen); err != nil {
		return n, errors.New("JACKUI_CAST_MEDIA_ADDR must be [host]:port")
	}
	mediaURL := "http://" + u.Host // NOSONAR: go:S5332 — DLNA TVs refuse a private HTTPS server; see docs/TV_CAST.md
	return CastNetwork{MediaURL: mediaURL, Listen: listen, Self: self.Addr(), Subnet: subnet.Masked()}, nil
}

// localNetwork admits private networks, and loopback for trying it out against
// a simulated TV on the same machine.
func localNetwork(a netip.Addr) bool { return a.IsPrivate() || a.IsLoopback() }
