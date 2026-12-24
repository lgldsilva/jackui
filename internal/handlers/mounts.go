package handlers

import (
	"net/http"
	"slices"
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

// MountsUpdate handles PUT /api/mounts (admin) — replaces the mount list,
// persists it to the config file, and applies it live to the browser (no restart).
// changed, when given, runs after a successful save.
func MountsUpdate(cfg *config.Config, configPath string, browser *local.Browser, changed ...func()) gin.HandlerFunc {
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
		// Snapshot → mutate → Save. On a Save failure the in-memory config is
		// ROLLED BACK so GET /api/mounts keeps reporting what is actually
		// persisted (and the browser is never updated with unsaved state).
		defer config.LockSettings()()
		err := cfg.UpdateAndSave(configPath, func(c *config.Config) func(*config.Config) {
			old := c.External.Mounts
			keepEdgeFields(mounts, old)
			c.External.Mounts = mounts
			return func(c *config.Config) { c.External.Mounts = old }
		})
		if err != nil {
			httpshared.RespondErrorMessage(c, http.StatusInternalServerError, "failed to save config: "+err.Error()+
				" — nothing was changed; config.yaml must be writable by the container uid (fix owner/permissions on the host)")
			return
		}
		if browser != nil {
			browser.SetMounts(mounts)
		}
		for _, fn := range changed {
			fn()
		}
		c.JSON(http.StatusOK, gin.H{"message": "mounts saved"})
	}
}

// keepEdgeFields carries over the two settings the API never shows: losing them
// on a save would silently send an edge's Drive traffic back through the
// primary. A renamed mount is recognized by its path.
func keepEdgeFields(mounts, old []config.ExternalMount) {
	for i := range mounts {
		for _, same := range []func(config.ExternalMount) bool{
			func(o config.ExternalMount) bool { return o.Name == mounts[i].Name },
			func(o config.ExternalMount) bool { return o.Path == mounts[i].Path },
		} {
			if j := slices.IndexFunc(old, same); j >= 0 {
				mounts[i].PlaybackLibraryID, mounts[i].PlaybackPoints = old[j].PlaybackLibraryID, old[j].PlaybackPoints
				break
			}
		}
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
		if m.Restricted && !m.HasRecipients() {
			// An explicit audience with nobody in it would read as "public" to
			// older servers and clients: refuse it instead of saving it.
			return "restricted mount \"" + name + "\" needs at least one user"
		}
	}
	return ""
}
