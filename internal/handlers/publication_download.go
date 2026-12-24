package handlers

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/lgldsilva/jackui/internal/drivecrypt"
	"github.com/lgldsilva/jackui/internal/handlers/httpshared"
	"github.com/lgldsilva/jackui/internal/publicationdrive"
	"github.com/lgldsilva/jackui/internal/publicationintent"
)

// PublicationFiles hands published files back to their owner.
type PublicationFiles struct {
	Intents interface {
		Get(ctx context.Context, id string) (publicationintent.Intent, error)
	}
	// Authorize is the check made to publish: the grant, the account, the
	// destination and the drive permission.
	Authorize func(ctx context.Context, bind publicationintent.Authorization) error
	Encrypted func(ctx context.Context, account, destination string) (bool, error)
	Open      func(ctx context.Context, o publicationdrive.Published, offset int64) (io.ReadCloser, error)
}

var (
	errNotPublished    = errors.New("the file is not in Google Drive yet")
	errEncryptedInWeb  = errors.New("the file is encrypted: save it through JackUI")
	errPublicationGone = errors.New("publication not found")
)

// registerPublicationFiles mounts
//
//	GET /publication/intents/:id/file     the file itself, as a download
//	GET /publication/intents/:id/google   {"url"}: where Google Drive shows it
func registerPublicationFiles(p *gin.RouterGroup, files PublicationFiles) {
	p.GET("/intents/:id/file", files.send)
	p.GET("/intents/:id/google", files.googleURL)
}

// published is the caller's intent once its file is proven to be in Drive and
// the caller may still read that destination.
func (f PublicationFiles) published(c *gin.Context) (publicationintent.Intent, error) {
	in, err := f.Intents.Get(c.Request.Context(), c.Param("id"))
	if errors.Is(err, publicationintent.ErrNotFound) || err == nil && in.OwnerID != c.GetInt64(publicationUserKey) {
		return in, errPublicationGone
	}
	if err != nil {
		return in, err
	}
	if in.State != publicationintent.RemoteVerified || in.Remote == nil || in.Remote.ObjectID == "" {
		return in, errNotPublished
	}
	return in, f.Authorize(c.Request.Context(), bindOf(in))
}

func bindOf(in publicationintent.Intent) publicationintent.Authorization {
	return publicationintent.Authorization{PrincipalID: in.OwnerID, AccountID: in.TargetAccountID, DestinationID: in.DestinationID}
}

func (f PublicationFiles) googleURL(c *gin.Context) {
	in, err := f.published(c)
	if err == nil {
		var encrypted bool
		if encrypted, err = f.Encrypted(c.Request.Context(), in.TargetAccountID, in.DestinationID); err == nil && encrypted {
			err = errEncryptedInWeb
		}
	}
	if err != nil {
		respondPublicationFile(c, err)
		return
	}
	c.Header("Cache-Control", "private, no-store")
	c.JSON(http.StatusOK, gin.H{"url": "https://drive.google.com/file/d/" + url.PathEscape(in.Remote.ObjectID) + "/view"})
}

func (f PublicationFiles) send(c *gin.Context) {
	in, err := f.published(c)
	if err != nil {
		respondPublicationFile(c, err)
		return
	}
	object := publicationdrive.Published{Account: in.Remote.AccountID, Destination: in.DestinationID, ObjectID: in.Remote.ObjectID, Version: in.Remote.Version}
	body := &publicationdrive.ResumingReader{Ctx: c.Request.Context(), Size: in.ContentSize,
		Authorize: func(ctx context.Context) error { return f.Authorize(ctx, bindOf(in)) },
		Open: func(ctx context.Context, offset int64) (io.ReadCloser, error) {
			return f.Open(ctx, object, offset)
		}}
	defer func() { _ = body.Close() }()
	// Every range is one more request to Drive: several are served as none.
	if strings.Contains(c.GetHeader("Range"), ",") {
		c.Request.Header.Del("Range")
	}
	attachment(c, in.DisplayName, in.ID)
	w := &openingWriter{ResponseWriter: c.Writer, open: body.Start}
	http.ServeContent(w, c.Request, "", time.Time{}, openedBody{body, w})
	if w.failed != nil {
		withdraw(c)
		respondPublicationFile(c, w.failed)
		return
	}
	// The status is already out: the short body is what tells the browser.
	if err := body.Err(); err != nil && c.Request.Context().Err() == nil {
		slog.WarnContext(c.Request.Context(), "published file cut short", "publication", in.ID, "err", err)
	}
}

func respondPublicationFile(c *gin.Context, err error) {
	status, msg := publicationFileError(err)
	if status >= http.StatusInternalServerError {
		slog.WarnContext(c.Request.Context(), "published file unavailable", "publication", httpshared.SanitizeForLog(c.Param("id")), "err", err)
	}
	if th, ok := publicationdrive.ThrottleOf(err); ok && th.RetryAfter > 0 {
		c.Header("Retry-After", strconv.Itoa(int(th.RetryAfter.Seconds())))
	}
	httpshared.RespondErrorMessage(c, status, msg)
}

func publicationFileError(err error) (int, string) {
	if _, ok := publicationdrive.ThrottleOf(err); ok {
		return http.StatusServiceUnavailable, "Google Drive asked to try again later"
	}
	switch {
	case errors.Is(err, errPublicationGone):
		return http.StatusNotFound, err.Error()
	case errors.Is(err, errNotPublished), errors.Is(err, errEncryptedInWeb):
		return http.StatusConflict, err.Error()
	case errors.Is(err, publicationintent.ErrAuthorizationRefused):
		return http.StatusForbidden, "you no longer have access to this destination"
	case errors.Is(err, publicationintent.ErrAccountMismatch):
		return http.StatusConflict, "this node uses another Google account"
	case errors.Is(err, publicationdrive.ErrCryptKeyMissing):
		return http.StatusConflict, "this node cannot decrypt the file"
	case errors.Is(err, drivecrypt.ErrCorrupt), errors.Is(err, drivecrypt.ErrNotEncrypted):
		return http.StatusBadGateway, "the file in Google Drive is damaged"
	}
	return http.StatusBadGateway, "Google Drive did not deliver the file"
}
