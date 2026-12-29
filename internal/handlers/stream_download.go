package handlers

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"github.com/anacrolix/torrent/metainfo"
	"github.com/gin-gonic/gin"

	"github.com/lgldsilva/jackui/internal/auth"
	"github.com/lgldsilva/jackui/internal/boundedfs"
	"github.com/lgldsilva/jackui/internal/downloads"
	"github.com/lgldsilva/jackui/internal/handlers/httpshared"
	"github.com/lgldsilva/jackui/internal/streamer"
)

// FileDownloadDeps are what saving a torrent's file to the browser needs.
type FileDownloadDeps struct {
	Streamer  *streamer.Streamer
	Downloads *downloads.Store
	// Exportable asks the folder rules about a file on this node's disks (nil:
	// there are none). An error means it could not tell.
	Exportable func(ctx context.Context, userID int, path string) (bool, error)
	// Relay hands the request to the primary (edge only, nil otherwise).
	Relay gin.HandlerFunc
}

// errNotHere: this node has no copy of the file for this user.
var errNotHere = errors.New("file not found")

var (
	errExportRefused  = errors.New("saving this file is not allowed")
	errFileUnfinished = errors.New("the file has not finished downloading")
)

// savedFile is a whole file ready to be sent.
type savedFile struct {
	io.ReadSeeker
	name, etag string
	close      func() error
}

// StreamFileOrDownload answers GET /api/stream/:hash/:file?download=1 with the
// file to keep, whole and named; without the parameter it is play.
func StreamFileOrDownload(deps FileDownloadDeps, play gin.HandlerFunc) gin.HandlerFunc {
	return func(c *gin.Context) {
		if c.Query("download") != "1" {
			play(c)
			return
		}
		hash, ok := bindHash(c)
		if !ok {
			return
		}
		index, ok := bindFileIndex(c, "file")
		if !ok {
			return
		}
		userID, _, _ := auth.UserIDFromCtx(c)
		file, err := deps.find(c.Request.Context(), userID, hash, index)
		if err != nil {
			deps.refuse(c, err)
			return
		}
		defer func() { _ = file.close() }()
		attachment(c, file.name, file.etag)
		http.ServeContent(c.Writer, c.Request, "", time.Time{}, file)
	}
}

func (d FileDownloadDeps) refuse(c *gin.Context, err error) {
	status := http.StatusServiceUnavailable
	switch {
	case errors.Is(err, errExportRefused):
		status = http.StatusForbidden
	// Not having it here says nothing about the primary.
	case d.Relay != nil && (errors.Is(err, errNotHere) || errors.Is(err, errFileUnfinished)):
		d.Relay(c)
		return
	case errors.Is(err, errFileUnfinished):
		status = http.StatusConflict
	case errors.Is(err, errNotHere):
		status = http.StatusNotFound
	default:
		slog.WarnContext(c.Request.Context(), "file download unavailable", "err", err)
		err = errors.New("the file is unavailable right now")
	}
	httpshared.RespondErrorMessage(c, status, err.Error())
}

// find looks for the file in the user's finished downloads and then in the
// torrent client. A refusal by the folder rules is final: another copy of the
// same file is not a way around it.
func (d FileDownloadDeps) find(ctx context.Context, userID int, hash metainfo.Hash, index int) (*savedFile, error) {
	own, err := d.Downloads.OwnFile(ctx, userID, hash.HexString(), index, func() string { return d.Streamer.FileRelPath(hash, index) })
	if err != nil {
		return nil, err
	}
	for _, path := range own.Paths {
		file, err := d.fromDisk(ctx, userID, hash, index, path)
		if !errors.Is(err, errNotHere) {
			return file, err
		}
	}
	if len(own.Paths) > 0 && d.Relay != nil {
		return nil, errNotHere // finished on the primary's disk: its rules decide
	}
	file, err := d.fromTorrent(ctx, userID, hash, index)
	if errors.Is(err, errNotHere) && own.Pending {
		return nil, errFileUnfinished
	}
	return file, err
}

func (d FileDownloadDeps) fromDisk(ctx context.Context, userID int, hash metainfo.Hash, index int, path string) (*savedFile, error) {
	st, err := boundedfs.DriveMounts.Stat(path)
	switch {
	case errors.Is(err, boundedfs.ErrTimeout):
		return nil, err
	case err != nil || !st.Mode().IsRegular():
		return nil, errNotHere
	}
	if err := d.exportable(ctx, userID, path); err != nil {
		return nil, err
	}
	f, err := os.Open(path) // #nosec G304 -- the user's own finished download
	if err != nil {
		return nil, err
	}
	// The open file, not the name checked before it, is what gets sent.
	if st, err = f.Stat(); err != nil || !st.Mode().IsRegular() {
		_ = f.Close()
		return nil, errNotHere
	}
	return &savedFile{ReadSeeker: f, close: f.Close, name: filepath.Base(path),
		etag: fmt.Sprintf("%s-%d-%x-%x", hash.HexString(), index, st.Size(), st.ModTime().UnixNano())}, nil
}

// fromTorrent serves a file that is whole in an active torrent. The piece
// cache is nobody's; any other folder is somebody's download, so it is served
// only to the one user who has the torrent.
func (d FileDownloadDeps) fromTorrent(ctx context.Context, userID int, hash metainfo.Hash, index int) (*savedFile, error) {
	file, err := d.Streamer.CompleteFileFor(hash, index, func(path string) error {
		return d.mayRead(ctx, userID, hash, path)
	})
	if errors.Is(err, streamer.ErrFileIncomplete) {
		return nil, errFileUnfinished
	}
	if errors.Is(err, streamer.ErrTorrentNotActive) || errors.Is(err, streamer.ErrSourceUnknown) {
		return nil, errNotHere
	}
	if err != nil {
		return nil, err
	}
	return &savedFile{ReadSeeker: file, close: file.Close, name: file.Name,
		etag: fmt.Sprintf("%s-%d", hash.HexString(), index)}, nil
}

// mayRead refuses a file of a download folder to anyone but the only user who
// has the torrent, and to that user when the folder rules forbid it.
func (d FileDownloadDeps) mayRead(ctx context.Context, userID int, hash metainfo.Hash, path string) error {
	only, err := d.Downloads.OnlyOwner(ctx, userID, hash.HexString())
	if err != nil {
		return err
	}
	if !only {
		return errNotHere
	}
	return d.exportable(ctx, userID, path)
}

func (d FileDownloadDeps) exportable(ctx context.Context, userID int, path string) error {
	if d.Exportable == nil {
		return nil
	}
	ok, err := d.Exportable(ctx, userID, path)
	if err == nil && !ok {
		err = errExportRefused
	}
	return err
}
