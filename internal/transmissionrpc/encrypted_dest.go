package transmissionrpc

import (
	"github.com/lgldsilva/jackui/internal/config"
	"github.com/lgldsilva/jackui/internal/downloads"
)

// *arr clients (Sonarr/Radarr) import a finished download by reading,
// hardlinking or moving the files at the path the RPC reports. Inside an
// encrypted mount those are sealed containers under digest names, so the
// import would see ciphertext. Encryption and *arr import are mutually
// exclusive by design (spec FR-032): every RPC entry point that can steer a
// download into an encrypted mount refuses with a Transmission-style result
// string instead of accepting it.
const encryptedDestSuffix = " is on an encrypted mount; *arr clients cannot read encrypted media"

// Result strings, one per destination the client can steer.
const (
	errEncryptedDownloadDir = "download-dir" + encryptedDestSuffix
	errEncryptedLocation    = "location" + encryptedDestSuffix
	errEncryptedPromoteDir  = "auto-promote destination" + encryptedDestSuffix
)

// SetMounts wires the live external-mount list (config.MountsSnapshot) used to
// recognise encrypted destinations. nil (the default) means "no encrypted
// mounts known" — every destination is plaintext.
func (h *Handler) SetMounts(mounts func() []config.ExternalMount) {
	h.mounts = mounts
}

// onEncryptedMount reports whether path lies inside a mount configured with
// Encrypt=true (deepest, component-aware match — config.EncryptedMountForPath).
func (h *Handler) onEncryptedMount(path string) bool {
	if path == "" || h.mounts == nil {
		return false
	}
	_, ok := config.EncryptedMountForPath(h.mounts(), path)
	return ok
}

// promoteDirEncrypted reports whether an *arr download of this category would
// be auto-promoted into an encrypted mount (sharedDir/<category>).
func (h *Handler) promoteDirEncrypted(category string) bool {
	return h.autoPromoteOn() && h.onEncryptedMount(downloads.PromoteDir(h.sharedDir, category))
}

// refuseEncryptedAdd checks every destination a torrent-add can land in: the
// directory the client asked for (where it will look for the files), the
// auto-promote target when that feature is on, and otherwise the plain
// download directory. Returns the result string, or "" when all are plaintext.
func (h *Handler) refuseEncryptedAdd(ta torrentAddArgs) string {
	if h.onEncryptedMount(ta.downloadDir) {
		return errEncryptedDownloadDir
	}
	if h.autoPromoteOn() {
		if h.promoteDirEncrypted(h.resolveCategory(ta.downloadDir, ta.labels)) {
			return errEncryptedPromoteDir
		}
		return ""
	}
	if h.onEncryptedMount(h.downloadDir) {
		return errEncryptedDownloadDir
	}
	return ""
}

// refuseEncryptedLabels refuses a torrent-set whose new label (category) would
// move the auto-promote target into an encrypted mount.
func (h *Handler) refuseEncryptedLabels(raw interface{}) string {
	labels, ok := raw.([]interface{})
	if !ok || len(labels) == 0 {
		return ""
	}
	cat, ok := labels[0].(string)
	if !ok || !h.promoteDirEncrypted(cat) {
		return ""
	}
	return errEncryptedPromoteDir
}

// refuseEncryptedSessionDir refuses a session-set download-dir on an encrypted
// mount. A plaintext download-dir is accepted and ignored, as before: the
// destination is the server's configuration, not the client's.
func (h *Handler) refuseEncryptedSessionDir(args map[string]interface{}) string {
	if h.onEncryptedMount(argString(args, "download-dir")) {
		return errEncryptedDownloadDir
	}
	return ""
}
