package config

import (
	"strings"
	"testing"
)

func TestCastEnv(t *testing.T) {
	cfg := &Config{}
	applyCastEnv(cfg)
	if cfg.Cast != (CastConfig{}) {
		t.Fatalf("off by default: %+v", cfg.Cast)
	}
	t.Setenv("JACKUI_CAST_ENABLED", "1")
	t.Setenv("JACKUI_CAST_MEDIA_URL", " http://192.168.1.10:8990/ ")
	t.Setenv("JACKUI_CAST_SUBNET", "192.168.1.77/24")
	applyCastEnv(cfg)
	n, err := cfg.Cast.Network()
	if err != nil || !cfg.Cast.Enabled || n.MediaURL != "http://192.168.1.10:8990" || n.Listen != ":8990" ||
		n.Self.String() != "192.168.1.10" || n.Subnet.String() != "192.168.1.0/24" {
		t.Fatalf("%+v %v", n, err)
	}
	t.Setenv("JACKUI_CAST_MEDIA_ADDR", "127.0.0.1:9000")
	applyCastEnv(cfg)
	if n, err = cfg.Cast.Network(); err != nil || n.Listen != "127.0.0.1:9000" {
		t.Fatalf("%+v %v", n, err)
	}
}

func TestCastNetworkRefusals(t *testing.T) {
	good := CastConfig{MediaURL: "http://127.0.0.1:8990", Subnet: "127.0.0.0/24"}
	if _, err := good.Network(); err != nil {
		t.Fatalf("loopback is for trying it out: %v", err)
	}
	for _, url := range []string{"", "192.168.1.10:8990", "https://192.168.1.10:8990", "http://192.168.1.10", "http://192.168.1.10:0",
		"http://tv.local:8990", "http://8.8.8.8:8990", "http://[fd00::1]:8990", "http://u@192.168.1.10:8990", "http://192.168.1.10:8990/x", "http://192.168.1.10:8990?a=b"} {
		c := good
		c.MediaURL = url
		if _, err := c.Network(); err == nil || !strings.Contains(err.Error(), "JACKUI_CAST_MEDIA_URL") {
			t.Errorf("%q: %v", url, err)
		}
	}
	for _, subnet := range []string{"", "192.168.1.0", "0.0.0.0/0", "10.0.0.0/8", "8.8.8.0/24", "fd00::/64"} {
		c := good
		c.Subnet = subnet
		if _, err := c.Network(); err == nil || !strings.Contains(err.Error(), "JACKUI_CAST_SUBNET") {
			t.Errorf("%q: %v", subnet, err)
		}
	}
	good.MediaAddr = "8990"
	if _, err := good.Network(); err == nil || !strings.Contains(err.Error(), "JACKUI_CAST_MEDIA_ADDR") {
		t.Errorf("addr: %v", err)
	}
}
