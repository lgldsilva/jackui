package handlers

import (
	"errors"
	"net/http"
	"path/filepath"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/lgldsilva/jackui/internal/config"
	"github.com/lgldsilva/jackui/internal/handlers/httpshared"
	"github.com/lgldsilva/jackui/internal/local"
)

// MountsGet handles GET /api/mounts (admin) — the full mount config, including
// AllowedUsers (which the public /local/mounts endpoint deliberately omits).
func MountsGet(cfg *config.Config) gin.HandlerFunc {
	return func(c *gin.Context) {
		mounts := cfg.MountsSnapshot()
		if mounts == nil {
			mounts = []config.ExternalMount{}
		}
		c.JSON(http.StatusOK, mounts)
	}
}

// Error codes for the mount encryption toggle (contracts/api.md, "Mount
// setting"). Clients branch on these, never on the prose.
const (
	codeEncryptRequiresMasterKey = "encrypt_requires_master_key"
	codeEncryptDisableBlocked    = "encrypt_disable_blocked"
)

// MountsUpdate handles PUT /api/mounts (admin) — replaces the mount list,
// persists it to the config file, and applies it live to the browser (no restart).
func MountsUpdate(cfg *config.Config, configPath string, browser *local.Browser) gin.HandlerFunc {
	return mountsUpdate(cfg, configPath, browser, browserCanEncrypt(browser))
}

// browserCanEncrypt is the production "this node can encrypt" predicate: the
// key store is wired into the browser only when the master key is configured
// on the primary (cmd/server/init_stores.go). No browser ⇒ cannot.
func browserCanEncrypt(browser *local.Browser) func() bool {
	return func() bool { return browser != nil && browser.CanWriteEncrypted() }
}

func mountsUpdate(cfg *config.Config, configPath string, browser *local.Browser, canEncrypt func() bool) gin.HandlerFunc {
	return func(c *gin.Context) {
		var mounts []config.ExternalMount
		if err := c.ShouldBindJSON(&mounts); err != nil {
			httpshared.RespondErrorMessage(c, http.StatusBadRequest, "invalid request body")
			return
		}
		if msg := validateMounts(mounts); msg != "" {
			httpshared.RespondErrorMessage(c, http.StatusBadRequest, msg)
			return
		}
		// Enabling encryption live on a node without a key store would make
		// the browser fail closed on every read of that mount, hiding its
		// legacy plaintext files. Refuse before touching the config.
		if name := newlyEncryptedMount(cfg.MountsSnapshot(), mounts); name != "" && !canEncrypt() {
			httpshared.RespondErrorMessageFields(c, http.StatusBadRequest,
				"mount \""+name+"\" cannot be encrypted: JACKUI_ATREST_MASTER_KEY is not configured on this node",
				gin.H{httpshared.CodeField: codeEncryptRequiresMasterKey})
			return
		}
		if !saveMounts(c, cfg, configPath, mounts) {
			return
		}
		if browser != nil {
			browser.SetMounts(mounts)
		}
		c.JSON(http.StatusOK, gin.H{"message": "mounts saved"})
	}
}

// saveMounts swaps the mount list in and persists it, writing the error
// response itself and reporting false on failure. Snapshot → mutate → Save:
// on a Save failure the in-memory config is ROLLED BACK so GET /api/mounts
// keeps reporting what is actually persisted (and the browser is never
// updated with unsaved state).
func saveMounts(c *gin.Context, cfg *config.Config, configPath string, mounts []config.ExternalMount) bool {
	var old []config.ExternalMount
	cfg.Update(func(c *config.Config) {
		old = c.External.Mounts
		c.External.Mounts = mounts
	})
	err := cfg.Save(configPath)
	if err == nil {
		return true
	}
	cfg.Update(func(c *config.Config) { c.External.Mounts = old })
	if errors.Is(err, config.ErrEncryptionDisable) {
		httpshared.RespondErrorMessageFields(c, http.StatusConflict, err.Error(),
			gin.H{httpshared.CodeField: codeEncryptDisableBlocked})
		return false
	}
	httpshared.RespondErrorMessage(c, http.StatusInternalServerError, "failed to save config: "+err.Error()+
		" — nothing was changed; config.yaml must be writable by the container uid (fix owner/permissions on the host)")
	return false
}

// newlyEncryptedMount returns the name of the first mount in next that turns
// encryption on while its counterpart in cur (same name, or same path — a
// rename keeps its identity through the path) was not encrypted. "" if none.
func newlyEncryptedMount(cur, next []config.ExternalMount) string {
	for _, m := range next {
		if m.Encrypt && !wasEncrypted(cur, m) {
			return strings.TrimSpace(m.Name)
		}
	}
	return ""
}

func wasEncrypted(cur []config.ExternalMount, m config.ExternalMount) bool {
	name, path := strings.TrimSpace(m.Name), filepath.Clean(strings.TrimSpace(m.Path))
	for _, o := range cur {
		same := strings.TrimSpace(o.Name) == name || filepath.Clean(strings.TrimSpace(o.Path)) == path
		if same && o.Encrypt {
			return true
		}
	}
	return false
}

// EncMountStatus is one mount's entry in GET /api/enc/status.
type EncMountStatus struct {
	Name      string `json:"name"`
	Encrypted bool   `json:"encrypted"`
}

// EncStatus handles GET /api/enc/status (admin). masterKeyConfigured means
// "this node can encrypt" (key store wired) — the same predicate PUT
// /api/mounts uses to refuse a new encrypted mount. Never carries key material.
func EncStatus(cfg *config.Config, browser *local.Browser) gin.HandlerFunc {
	return encStatus(cfg, browserCanEncrypt(browser))
}

func encStatus(cfg *config.Config, canEncrypt func() bool) gin.HandlerFunc {
	return func(c *gin.Context) {
		mounts := cfg.MountsSnapshot()
		out := make([]EncMountStatus, 0, len(mounts))
		for _, m := range mounts {
			out = append(out, EncMountStatus{Name: m.Name, Encrypted: m.Encrypt})
		}
		c.JSON(http.StatusOK, gin.H{"masterKeyConfigured": canEncrypt(), "mounts": out})
	}
}

func validateMounts(mounts []config.ExternalMount) string {
	seen := make(map[string]bool, len(mounts))
	for _, m := range mounts {
		name := strings.TrimSpace(m.Name)
		if name == "" {
			return "every mount needs a name"
		}
		if strings.TrimSpace(m.Path) == "" {
			return "mount \"" + name + "\" needs a path"
		}
		if seen[name] {
			return "duplicate mount name: " + name
		}
		seen[name] = true
	}
	return ""
}
