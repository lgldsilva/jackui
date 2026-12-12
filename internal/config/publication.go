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
// publish torrent files (completed downloads, or straight from the swarm)
// to Drive destinations an admin set up and granted. Env-only and off by
// default; when on it requires auth and the fields below. Every node that
// enables it (primary or edge) needs its own NodeID.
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
	// CacheMB bounds the piece cache of one publication (0: the default).
	CacheMB int
	// SwarmPort is the base BitTorrent port of the direct (swarm) source:
	// simultaneous sources allocate from base..base+255 (firewall-friendly),
	// and 0 picks an ephemeral one (outbound connections only in practice).
	SwarmPort int
	// CryptPassword and CryptSalt are rclone crypt's password and password2
	// (plain, not `rclone obscure`d) for destinations marked encrypted; read
	// verbatim, never trimmed. Without a password this node refuses to upload
	// to an encrypted destination.
	CryptPassword string
	CryptSalt     string
	// Direct enables publishing straight from the swarm (nil: on).
	Direct *bool
	// RefusePrivate refuses direct publication of private torrents (nil:
	// refused on an edge, allowed on the primary).
	RefusePrivate *bool
}

const (
	defaultPublicationCacheMB = 512
	minPublicationCacheMB     = 64
)

// CacheBytes is the per-publication piece cache bound.
func (p PublicationConfig) CacheBytes() int64 {
	if p.CacheMB <= 0 {
		return defaultPublicationCacheMB << 20
	}
	return int64(p.CacheMB) << 20
}

// DirectEnabled reports whether swarm publication is on.
func (p PublicationConfig) DirectEnabled() bool { return p.Direct == nil || *p.Direct }

// RefusesPrivate reports whether this node refuses private torrents for
// direct publication.
func (p PublicationConfig) RefusesPrivate(node NodeConfig) bool {
	if p.RefusePrivate != nil {
		return *p.RefusePrivate
	}
	return node.Role == NodeRoleEdge
}

func applyPublicationEnv(cfg *Config) {
	p := &cfg.Publication
	if b, ok := envBool("JACKUI_PUBLICATION_ENABLED"); ok {
		p.Enabled = b
	}
	if b, ok := envBool("JACKUI_PUBLICATION_DIRECT"); ok {
		p.Direct = &b
	}
	if b, ok := envBool("JACKUI_PUBLICATION_REFUSE_PRIVATE"); ok {
		p.RefusePrivate = &b
	}
	for env, dst := range map[string]*int{"JACKUI_PUBLICATION_SWARM_PORT": &p.SwarmPort, "JACKUI_PUBLICATION_CACHE_MB": &p.CacheMB} {
		if n, err := strconv.Atoi(strings.TrimSpace(os.Getenv(env))); err == nil {
			*dst = n
		}
	}
	p.CryptPassword = os.Getenv("JACKUI_PUBLICATION_CRYPT_PASSWORD")
	p.CryptSalt = os.Getenv("JACKUI_PUBLICATION_CRYPT_SALT")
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
	case !nodelease.ValidNodeID(p.NodeID):
		return errors.New("JACKUI_PUBLICATION_NODE_ID must be lowercase letters, digits and '-' (at most 63)")
	case blank(p.DriveClientID) || blank(p.DriveClientSecret) || blank(p.DriveRefreshToken):
		return errors.New("JACKUI_PUBLICATION_DRIVE_CLIENT_ID, _CLIENT_SECRET and _REFRESH_TOKEN are required")
	case !filepath.IsAbs(p.CacheDir) || filepath.Clean(p.CacheDir) != p.CacheDir:
		return errors.New("JACKUI_PUBLICATION_CACHE_DIR must be an absolute, clean path")
	case p.SwarmPort < 0 || p.SwarmPort > 65535:
		return errors.New("JACKUI_PUBLICATION_SWARM_PORT must be a TCP port (0 for an ephemeral one)")
	case p.CacheMB != 0 && p.CacheMB < minPublicationCacheMB:
		return errors.New("JACKUI_PUBLICATION_CACHE_MB must be at least 64")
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

func envBool(name string) (bool, bool) {
	v, ok := os.LookupEnv(name)
	if !ok {
		return false, false
	}
	b, err := strconv.ParseBool(strings.TrimSpace(v))
	return b, err == nil
}
