package config

import (
	"log"
	"os"
	"strings"
)

// WebConfig tunes the browser-facing protections (internal/middleware). It is
// env-only: persisted by a Settings save, a loosened value would outlive the
// variable that set it.
type WebConfig struct {
	AllowedOrigins []string
	AllowedHosts   []string
	FrameAncestors []string
	OriginCheckOff bool
}

func applyWebEnv(cfg *Config) {
	cfg.Web.AllowedOrigins = splitCSV(os.Getenv("JACKUI_ALLOWED_ORIGINS"))
	cfg.Web.AllowedHosts = splitCSV(os.Getenv("JACKUI_ALLOWED_HOSTS"))
	cfg.Web.FrameAncestors = splitCSV(os.Getenv("JACKUI_FRAME_ANCESTORS"))
	switch v := strings.ToLower(strings.TrimSpace(os.Getenv("JACKUI_ORIGIN_CHECK"))); v {
	case "off", "0", "false", "no":
		cfg.Web.OriginCheckOff = true
	case "", "on", "1", "true", "yes":
		cfg.Web.OriginCheckOff = false
	default:
		log.Printf("WARNING: JACKUI_ORIGIN_CHECK=%q is neither on nor off, keeping it on", v)
		cfg.Web.OriginCheckOff = false
	}
}
