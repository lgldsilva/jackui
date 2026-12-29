package handlers

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strconv"

	"github.com/anacrolix/torrent/metainfo"

	"github.com/lgldsilva/jackui/internal/boundedfs"
	"github.com/lgldsilva/jackui/internal/cast"
	"github.com/lgldsilva/jackui/internal/downloads"
	"github.com/lgldsilva/jackui/internal/streamer"
	"github.com/lgldsilva/jackui/internal/transcode"
)

// CastContent serves torrent files to a TV the way StreamFile serves them to a
// browser: the user's finished download first, the active torrent otherwise.
type CastContent struct {
	Streamer  *streamer.Streamer
	Downloads *downloads.Store // may be nil
	HLS       *transcode.HLSSessionManager
	Fetcher   SubtitleAutoFetcher
	// Drive refuses the copies on Drive that the account may not play; nil: none.
	Drive DriveGuard
}

// DriveGuard is driveplayback.Guard, for a playback the middleware does not see.
type DriveGuard interface {
	Allowed(ctx context.Context, user int, hash metainfo.Hash, file int, onDisk bool) (bool, error)
}

func (c CastContent) mayPlay(ctx context.Context, userID int, hash string, file int, onDisk bool) (bool, error) {
	if c.Drive == nil {
		return true, nil
	}
	h, err := parseHash(hash)
	if err != nil {
		return false, err
	}
	return c.Drive.Allowed(ctx, userID, h, file, onDisk)
}

// guarded is the torrent of a file, and an error when the account may not play
// it or, with sure, when nobody could tell.
func (c CastContent) guarded(ctx context.Context, userID int, hash string, file int, sure bool) (metainfo.Hash, error) {
	h, err := parseHash(hash)
	if err != nil {
		return h, err
	}
	ok, err := c.mayPlay(ctx, userID, hash, file, true)
	if err != nil && sure {
		return h, err
	}
	if err == nil && !ok {
		return h, errCastForbidden
	}
	return h, nil
}

func castOwner(userID int, session string) string {
	return "u" + strconv.Itoa(userID) + ":cast-" + session
}

// Hold takes a viewer lease of the session's own.
func (c CastContent) Hold(userID int, hash, session string) {
	if h, err := parseHash(hash); err == nil {
		c.Streamer.AcquireViewerFor(h, castOwner(userID, session))
	}
}

// Release gives the lease back and, like StreamViewerClose, stops what only a
// viewer needs when nobody else is watching.
func (c CastContent) Release(userID int, hash, session string) {
	h, err := parseHash(hash)
	if err != nil {
		return
	}
	if _, last := c.Streamer.ReleaseViewerFor(h, castOwner(userID, session)); !last {
		return
	}
	if c.HLS != nil {
		c.HLS.CloseForHash(h.HexString())
	}
	if c.Fetcher != nil {
		c.Fetcher.Cancel(h.HexString())
	}
}

// completed is the path of the user's finished download, "" when there is none.
func (c CastContent) completed(ctx context.Context, userID int, h metainfo.Hash, file int) (string, os.FileInfo) {
	if c.Downloads == nil {
		return "", nil
	}
	rel := func() string { return c.Streamer.FileRelPath(h, file) }
	path, err := c.Downloads.GetCompletedPathRelFunc(ctx, h.HexString(), file, rel, userID)
	if err != nil || path == "" {
		return "", nil
	}
	st, err := boundedfs.DriveMounts.Stat(path)
	if err != nil || !st.Mode().IsRegular() {
		return "", nil
	}
	return path, st
}

// Stat names and sizes the file, or fails when it cannot be served.
func (c CastContent) Stat(ctx context.Context, userID int, hash string, file int) (cast.File, error) {
	h, err := c.guarded(ctx, userID, hash, file, true)
	if err != nil {
		return cast.File{}, err
	}
	if path, st := c.completed(ctx, userID, h, file); path != "" {
		return cast.File{Name: filepath.Base(path), Size: st.Size()}, nil
	}
	r, f, err := c.Streamer.FileReader(h, file)
	if err != nil {
		return cast.File{}, err
	}
	_ = r.Close()
	return cast.File{Name: f.DisplayPath(), Size: f.Length()}, nil
}

// Open opens a file Stat allowed. The TV asks for it again all the time, so a
// database that fails does not stop it: the session ends if that lasts. Reads
// that wait for the swarm end with ctx.
func (c CastContent) Open(ctx context.Context, userID int, hash string, file int) (io.ReadSeekCloser, error) {
	return c.open(ctx, userID, hash, file, false)
}

func (c CastContent) open(ctx context.Context, userID int, hash string, file int, sure bool) (io.ReadSeekCloser, error) {
	h, err := c.guarded(ctx, userID, hash, file, sure)
	if err != nil {
		return nil, err
	}
	if path, _ := c.completed(ctx, userID, h, file); path != "" {
		return os.Open(path) // #nosec G304 -- path of the user's own finished download
	}
	r, _, err := c.Streamer.FileReader(h, file)
	if err != nil {
		return nil, err
	}
	bindReaderContext(ctx, r)
	return r, nil
}

const maxCastSubtitle = 5 << 20

var errCastSubtitle = errors.New("the subtitle could not be read as SRT or WebVTT")

// castSidecar reads a subtitle file of the torrent as SRT.
func (c CastContent) castSidecar(ctx context.Context, userID int, hash string, file int) ([]byte, error) {
	f, err := c.Stat(ctx, userID, hash, file)
	if err != nil {
		return nil, err
	}
	if ext := lowerExt(f.Name); ext != ".srt" && ext != ".vtt" || f.Size > maxCastSubtitle {
		return nil, errCastSubtitle
	}
	r, err := c.open(ctx, userID, hash, file, true)
	if err != nil {
		return nil, err
	}
	defer func() { _ = r.Close() }()
	raw, err := io.ReadAll(io.LimitReader(r, maxCastSubtitle))
	if err != nil {
		return nil, err
	}
	if srt := cast.ToSRT(raw); srt != nil {
		return srt, nil
	}
	return nil, errCastSubtitle
}
