package config

import (
	"encoding/base64"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/lgldsilva/jackui/internal/nodelease"
)

// PublicationConfig is the EXPERIMENTAL Drive publication pipeline: users
// publish completed torrent downloads to Drive destinations an admin set up
// and granted. Env-only and off by default; when on it requires auth, a
// primary node and every field below.
type PublicationConfig struct {
	Enabled bool
	// NodeID names this node in the node lease and on every intent it
	// creates (lowercase letters, digits, '-').
	NodeID string
	// Google OAuth client and the refresh token of the Drive account.
	DriveClientID     string
	DriveClientSecret string
	DriveRefreshToken string
	// StateKey is base64 of the 32-byte key encrypting resumable upload
	// sessions at rest.
	StateKey string
	// CacheDir is an absolute directory owned by the publication stager.
	CacheDir string
}

func applyPublicationEnv(cfg *Config) {
	p := &cfg.Publication
	if v, ok := os.LookupEnv("JACKUI_PUBLICATION_ENABLED"); ok {
		if b, err := strconv.ParseBool(strings.TrimSpace(v)); err == nil {
			p.Enabled = b
		}
	}
	for env, dst := range map[string]*string{
		"JACKUI_PUBLICATION_NODE_ID":             &p.NodeID,
		"JACKUI_PUBLICATION_DRIVE_CLIENT_ID":     &p.DriveClientID,
		"JACKUI_PUBLICATION_DRIVE_CLIENT_SECRET": &p.DriveClientSecret,
		"JACKUI_PUBLICATION_DRIVE_REFRESH_TOKEN": &p.DriveRefreshToken,
		"JACKUI_PUBLICATION_STATE_KEY":           &p.StateKey,
		"JACKUI_PUBLICATION_CACHE_DIR":           &p.CacheDir,
	} {
		if v := strings.TrimSpace(os.Getenv(env)); v != "" {
			*dst = v
		}
	}
}

// Validate refuses an enabled pipeline that cannot run safely. Errors name
// the variable, never its value.
func (p PublicationConfig) Validate(node NodeConfig, authEnabled bool) error {
	if !p.Enabled {
		return nil
	}
	switch {
	case !authEnabled:
		return errors.New("JACKUI_PUBLICATION_ENABLED requires auth (JACKUI_AUTH_ENABLED)")
	case node.Role == NodeRoleEdge:
		return errors.New("JACKUI_PUBLICATION_ENABLED is not supported on an edge node")
	case !nodelease.ValidNodeID(p.NodeID):
		return errors.New("JACKUI_PUBLICATION_NODE_ID must be lowercase letters, digits and '-' (at most 63)")
	case blank(p.DriveClientID) || blank(p.DriveClientSecret) || blank(p.DriveRefreshToken):
		return errors.New("JACKUI_PUBLICATION_DRIVE_CLIENT_ID, _CLIENT_SECRET and _REFRESH_TOKEN are required")
	case !filepath.IsAbs(p.CacheDir) || filepath.Clean(p.CacheDir) != p.CacheDir:
		return errors.New("JACKUI_PUBLICATION_CACHE_DIR must be an absolute, clean path")
	}
	_, err := p.Key()
	return err
}

// Key decodes StateKey.
func (p PublicationConfig) Key() ([]byte, error) {
	key, err := base64.StdEncoding.DecodeString(p.StateKey)
	if err != nil || len(key) != 32 {
		return nil, errors.New("JACKUI_PUBLICATION_STATE_KEY must be base64 of exactly 32 bytes")
	}
	return key, nil
}

func blank(s string) bool { return strings.TrimSpace(s) == "" }
