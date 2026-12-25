package handlers

import (
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"

	"github.com/gin-gonic/gin"

	"github.com/lgldsilva/jackui/internal/auth"
	"github.com/lgldsilva/jackui/internal/config"
	"github.com/lgldsilva/jackui/internal/handlers/httpshared"
	"github.com/lgldsilva/jackui/internal/privateroots"
)

// DownloadDestination is a writable target a user may pick for a download (#16):
// a configured external mount they're allowed to see (UserSubpath mounts already
// resolved to mount/<username>) or a promote destination.
type DownloadDestination struct {
	Name        string `json:"name"`
	Path        string `json:"path"`
	UserSubpath bool   `json:"userSubpath,omitempty"`
}

// DestinationService resolves and validates the destinations a user may pick for
// a download. It composes the configured external mounts (filtered by
// AllowedUsers; UserSubpath resolved per-user) with the promote destinations
// (sharedDir + promote_dirs). A nil service disables destination selection
// (handlers then ignore any destBase the client sent).
type DestinationService struct {
	Mounts      []config.ExternalMount
	Promote     []httpshared.PromoteDest
	SharedDir   string
	ResolveUser func(userID int) string
	// LiveMounts returns the mounts as configured right now (they are edited
	// while the server runs); nil keeps the Mounts given at start.
	LiveMounts func() []config.ExternalMount
	// Allowed asks the access policy the downloads worker's own question, so
	// the picker never offers — and a request never queues — a destination
	// the worker would refuse later. nil allows everything; an error means the
	// policy could not answer, which is not a refusal.
	Allowed func(userID int, base, subdir string) (bool, error)
	// DefaultDir is where a download without a chosen destination lands
	// (<DefaultDir>/<username>); "" when no download dir is configured.
	DefaultDir string
}

var (
	// ErrDestinationRefused: the destination exists, but the access policy
	// does not let this account download into it.
	ErrDestinationRefused = errors.New("download destination not permitted")
	// ErrDestinationUnavailable: the access policy could not be asked. The
	// destination may be perfectly fine; try again.
	ErrDestinationUnavailable = errors.New("download destination could not be checked")
)

func (ds *DestinationService) mounts() []config.ExternalMount {
	if ds.LiveMounts != nil {
		return ds.LiveMounts()
	}
	return ds.Mounts
}

// permit is nil when the account may download into base/subdir.
func (ds *DestinationService) permit(userID int, base, subdir string) error {
	if private, err := privateroots.Default.Reaches(filepath.Join(base, subdir)); err != nil {
		return fmt.Errorf("%w: %w", ErrDestinationUnavailable, err)
	} else if private {
		return ErrDestinationRefused
	}
	return ds.policy(userID, base, subdir)
}

// policy is permit without looking at the disk: enough to offer a destination.
func (ds *DestinationService) policy(userID int, base, subdir string) error {
	if privateroots.Default.Holds(filepath.Join(base, subdir)) {
		return ErrDestinationRefused
	}
	if ds.Allowed == nil {
		return nil
	}
	ok, err := ds.Allowed(userID, base, subdir)
	switch {
	case err != nil:
		return fmt.Errorf("%w: %w", ErrDestinationUnavailable, err)
	case !ok:
		return ErrDestinationRefused
	}
	return nil
}

func (ds *DestinationService) username(userID int) string {
	if ds == nil || ds.ResolveUser == nil {
		return ""
	}
	return ds.ResolveUser(userID)
}

// For returns the destinations the user may pick, in display order (mounts
// first, then promote destinations). One the policy could not be asked about
// is not offered.
func (ds *DestinationService) For(userID int) []DownloadDestination {
	out := []DownloadDestination{}
	for _, d := range ds.candidates(userID) {
		if ds.policy(userID, d.Path, "") == nil {
			out = append(out, d)
		}
	}
	return out
}

// candidates are the destinations visible to the user before the access
// policy has its say.
func (ds *DestinationService) candidates(userID int) []DownloadDestination {
	out := []DownloadDestination{}
	if ds == nil {
		return out
	}
	user := ds.username(userID)
	for _, m := range ds.mounts() {
		if !mountVisibleTo(m, user) {
			continue
		}
		p := m.Path
		if m.UserSubpath && user != "" {
			p = filepath.Join(p, user)
		}
		out = append(out, DownloadDestination{Name: m.Name, Path: p, UserSubpath: m.UserSubpath})
	}
	for _, d := range BuildPromoteDests(ds.SharedDir, ds.Promote) {
		out = append(out, DownloadDestination{Name: d.Name, Path: d.Path})
	}
	return out
}

// Resolve validates a chosen (base, subdir) against the user's destinations and
// returns the canonical base + cleaned subdir to persist. An empty base is valid
// and means "use the default download dir" (returns "","",nil). A base that
// isn't one of the user's destinations is rejected — defense against a client
// pointing a download at an arbitrary path.
func (ds *DestinationService) Resolve(userID int, base, subdir string) (string, string, error) {
	if base == "" {
		return "", "", ds.defaultAllowed(userID)
	}
	for _, d := range ds.candidates(userID) {
		if d.Path == base {
			sub, err := httpshared.SanitizeSubdir(subdir)
			if err != nil {
				return "", "", err
			}
			if err := ds.permit(userID, d.Path, sub); err != nil {
				return "", "", err
			}
			return d.Path, sub, nil
		}
	}
	return "", "", errors.New("invalid destination: " + base)
}

// defaultAllowed judges the default destination the way the worker resolves
// it: the user's own folder under the download dir.
func (ds *DestinationService) defaultAllowed(userID int) error {
	if ds == nil || ds.DefaultDir == "" {
		return nil
	}
	return ds.permit(userID, filepath.Join(ds.DefaultDir, ds.username(userID)), "")
}

// respondDestinationError answers a failed Resolve: 403 when the policy
// refused a real destination, 503 when it could not be asked, 400 for
// anything malformed.
func respondDestinationError(c *gin.Context, err error) {
	switch {
	case errors.Is(err, ErrDestinationUnavailable):
		// The cause stays in the log: it may name the database.
		log.Printf("download destination: %q", err.Error())
		httpshared.RespondError(c, http.StatusServiceUnavailable, ErrDestinationUnavailable)
	case errors.Is(err, ErrDestinationRefused):
		httpshared.RespondError(c, http.StatusForbidden, err)
	default:
		httpshared.RespondError(c, http.StatusBadRequest, err)
	}
}

func mountVisibleTo(m config.ExternalMount, user string) bool {
	return m.VisibleTo(user)
}

// DownloadsDestinations handles GET /api/downloads/destinations — the writable
// targets the current user may pick for a download.
func DownloadsDestinations(ds *DestinationService) gin.HandlerFunc {
	return func(c *gin.Context) {
		userID, _, _ := auth.UserIDFromCtx(c)
		c.JSON(http.StatusOK, ds.For(userID))
	}
}

// DownloadsDestinationBrowse handles GET /api/downloads/dest/browse?base=&path=
// — lists subfolders under {base}/{path} so the picker can navigate. base must be
// one of the user's destinations; path is validated against traversal.
func DownloadsDestinationBrowse(ds *DestinationService) gin.HandlerFunc {
	return func(c *gin.Context) {
		userID, _, _ := auth.UserIDFromCtx(c)
		base, _, err := ds.Resolve(userID, c.Query("base"), "")
		if errors.Is(err, ErrDestinationRefused) || errors.Is(err, ErrDestinationUnavailable) {
			respondDestinationError(c, err)
			return
		}
		if err != nil || base == "" {
			httpshared.RespondErrorMessage(c, http.StatusBadRequest, "invalid destination")
			return
		}
		sub, err := httpshared.SanitizeSubdir(c.Query("path"))
		if err == nil {
			// The folder being listed is the one asked about, as when queueing.
			err = ds.permit(userID, base, sub)
		}
		if err != nil {
			respondDestinationError(c, err)
			return
		}
		entries, err := os.ReadDir(joinIfSub(base, sub))
		if err != nil {
			c.JSON(http.StatusOK, gin.H{"dirs": []string{}, "path": sub})
			return
		}
		c.JSON(http.StatusOK, gin.H{"dirs": httpshared.ListDirs(httpshared.WithoutPrivate(joinIfSub(base, sub), entries)), "path": sub})
	}
}
