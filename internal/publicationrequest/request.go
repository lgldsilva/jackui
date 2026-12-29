// Package publicationrequest turns a user's request to publish one torrent
// file to a Drive destination into a staged torrent_v1_pieces publication
// intent: from a completed download (PublishDownload, served by the node's
// own client) or straight from the swarm (PublishDirect, direct.go).
//
// It checks, before creating anything: the download is the user's and
// completed, names one file (not a whole-torrent row), the user holds a
// grant for the destination (the Executor re-checks it on every step), and
// the node's cached .torrent admits that file at the download's size under
// the same policies the publicationbridge stager applies — so an intent it
// creates is one the stager can serve. The intent's id derives from (user,
// infohash, file, account, destination): asking twice returns the same
// intent.
//
// EXPERIMENTAL: only the server wiring behind the publication flag uses it.
package publicationrequest

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"

	"github.com/anacrolix/torrent/metainfo"

	"github.com/lgldsilva/jackui/internal/downloads"
	"github.com/lgldsilva/jackui/internal/nodelease"
	"github.com/lgldsilva/jackui/internal/publicationintent"
	"github.com/lgldsilva/jackui/internal/publicationpieces"
	"github.com/lgldsilva/jackui/internal/publicationpiecesstream"
)

var (
	ErrInvalid    = errors.New("publicationrequest: invalid request")
	ErrNotFound   = errors.New("publicationrequest: download not found")
	ErrNotReady   = errors.New("publicationrequest: download not completed or not a single file")
	ErrSource     = errors.New("publicationrequest: the cached .torrent does not admit the file")
	ErrNotAllowed = errors.New("publicationrequest: not allowed to publish to this destination")
	// ErrDuplicate: the user already has a publication of this file to a
	// destination with the same logical name (in another account).
	ErrDuplicate = errors.New("publicationrequest: this file already has a publication to a destination with that name")
	// ErrUnsupported: this node publishes only completed downloads (no
	// metainfo resolver is configured).
	ErrUnsupported = errors.New("publicationrequest: direct publication is not available on this node")
	ErrUnavailable = errors.New("publicationrequest: the torrent's metadata could not be fetched")
	// ErrPrivate: a private torrent's trackers carry the account's passkey,
	// which this node must not announce from its address.
	ErrPrivate = errors.New("publicationrequest: private torrents are not published from this node")
	// ErrProtected: a completed download is read from this node's own client,
	// and the tracker of a private torrent would be told those bytes were
	// uploaded to its swarm.
	ErrProtected = publicationintent.ErrProtectedSource
	// ErrFinal: the publication failed for a reason other than a
	// cancellation (or after the provider created the object); it is not run
	// again.
	ErrFinal = errors.New("publicationrequest: this publication failed and cannot be retried")
)

// Downloads reads one download of a user (downloads.Store).
type Downloads interface {
	Get(ctx context.Context, userID, id int) (*downloads.Download, error)
}

// MetainfoStore returns the node's cached .torrent (publicationbridge.DirMetainfo).
type MetainfoStore interface {
	Metainfo(ctx context.Context, infoHash metainfo.Hash) ([]byte, error)
}

// Intents creates and reads intents (publicationintent.Store).
type Intents interface {
	Create(ctx context.Context, in publicationintent.Intent) (publicationintent.Intent, error)
	Get(ctx context.Context, id string) (publicationintent.Intent, error)
	Restage(ctx context.Context, owner int64, id string) (publicationintent.Intent, error)
	RestageOn(ctx context.Context, owner int64, id string, at publicationintent.Placement) (publicationintent.Intent, error)
}

type Config struct {
	// NodeID is this node: its torrent client serves the bytes.
	NodeID     string
	Downloads  Downloads
	Metainfo   MetainfoStore
	Authorizer publicationintent.Authorizer
	Intents    Intents
	// Resolver fetches a torrent's metainfo into Metainfo without downloading
	// any content; nil disables PublishDirect.
	Resolver MetainfoResolver
	// RefusePrivate refuses direct publication of private torrents; such a
	// node also resolves metainfo without any tracker.
	RefusePrivate bool
	// Protected tells a torrent that is private or of a protected tracker: its
	// completed downloads are never published (ErrProtected). nil: none is
	// refused here, and the stager still refuses to read it.
	Protected func(infoHash metainfo.Hash) bool
	// CheckRecorded checks original and active download magnets for this owner,
	// even when the cached metainfo no longer lists their trackers.
	CheckRecorded func(ctx context.Context, owner int64, hash string) error
	// DirectOnly refuses PublishDownload: on an edge node the completed
	// downloads live on the primary's disk, so only swarm sources are served.
	DirectOnly bool
	// TrackerAllowed filters the trackers a direct request's magnet may keep
	// (nil: netguard.PublicURLHost).
	TrackerAllowed func(ctx context.Context, tracker string) bool
	// Nodes vets a direct request's target node and shares its .torrent;
	// nil refuses every node but this one.
	Nodes NodeDirectory
	// UserFolder names the folder a user's files go into at a destination
	// split by user ("" for any other destination). nil: no destination is.
	UserFolder func(ctx context.Context, userID int64, account, logical string) (string, error)
	// SourceAllowed, when set, is asked whether the user may publish the
	// completed file at path on this node's disks (the access policy's folder
	// rules). false is ErrNotAllowed; an error means it could not tell.
	SourceAllowed func(ctx context.Context, userID int64, path string) (bool, error)
}

type Service struct{ cfg Config }

// localSourcePrefix marks an intent served by the node's own client from a
// completed download.
const localSourcePrefix = "torrent/"

func New(cfg Config) (*Service, error) {
	if !nodelease.ValidNodeID(cfg.NodeID) || cfg.Downloads == nil || cfg.Metainfo == nil || cfg.Authorizer == nil || cfg.Intents == nil {
		return nil, ErrInvalid
	}
	return &Service{cfg: cfg}, nil
}

// PublishDownload creates (or returns) the intent publishing download
// downloadID of userID to the logical destination of the Drive account.
func (s *Service) PublishDownload(ctx context.Context, userID int64, downloadID int, account, logical string) (publicationintent.Intent, error) {
	if ctx == nil || userID <= 0 || strings.TrimSpace(account) == "" || strings.TrimSpace(logical) == "" {
		return publicationintent.Intent{}, ErrInvalid
	}
	if s.cfg.DirectOnly {
		return publicationintent.Intent{}, ErrUnsupported
	}
	dl, err := s.completedDownload(ctx, userID, downloadID)
	if err != nil {
		return publicationintent.Intent{}, err
	}
	bind := publicationintent.Authorization{PrincipalID: userID, DestinationID: logical, AccountID: account}
	if err := s.cfg.Authorizer.Authorize(ctx, bind); err != nil {
		return publicationintent.Intent{}, fmt.Errorf("%w: %w", ErrNotAllowed, err)
	}
	if err := s.sourceAllowed(ctx, userID, dl.FilePath); err != nil {
		return publicationintent.Intent{}, err
	}
	if err := s.checkLocal(ctx, userID, dl.InfoHash); err != nil {
		return publicationintent.Intent{}, err
	}
	folder, err := s.userFolder(ctx, userID, account, logical)
	if err != nil {
		return publicationintent.Intent{}, err
	}
	in, err := s.intentFor(ctx, userID, dl, bind, folder)
	if err != nil {
		return publicationintent.Intent{}, err
	}
	// Create and a subsequent Restage both run this check under the shared
	// file lock, on the journal transaction's connection.
	ctx = publicationintent.WithEffectAuthorization(ctx, func(ctx context.Context) error {
		current, err := s.completedDownload(ctx, userID, downloadID)
		if err != nil {
			return err
		}
		if current.InfoHash != dl.InfoHash || current.FileIndex != dl.FileIndex || current.FilePath != dl.FilePath || current.FileSize != dl.FileSize {
			return ErrNotReady
		}
		return nil
	})
	created, err := s.cfg.Intents.Create(ctx, in)
	if errors.Is(err, publicationintent.ErrConflict) {
		return s.existingIntent(ctx, userID, in.ID, placement{})
	}
	return created, folderRefused(err)
}

func (s *Service) checkLocal(ctx context.Context, owner int64, infoHash string) error {
	var h metainfo.Hash
	if err := h.FromHexString(strings.ToLower(infoHash)); err != nil {
		return ErrSource
	}
	if s.cfg.Protected != nil && s.cfg.Protected(h) {
		return ErrProtected
	}
	if s.cfg.CheckRecorded != nil {
		return s.cfg.CheckRecorded(ctx, owner, infoHash)
	}
	return nil
}

func (s *Service) sourceAllowed(ctx context.Context, userID int64, path string) error {
	if s.cfg.SourceAllowed == nil {
		return nil
	}
	ok, err := s.cfg.SourceAllowed(ctx, userID, path)
	if err != nil {
		return fmt.Errorf("publicationrequest: source permission: %w", err)
	}
	if !ok {
		return fmt.Errorf("%w: the file's folder does not allow publication", ErrNotAllowed)
	}
	return nil
}

// completedDownload reads the user's download and requires it completed and
// naming one file (or the whole-torrent sentinel).
func (s *Service) completedDownload(ctx context.Context, userID int64, downloadID int) (*downloads.Download, error) {
	dl, err := s.cfg.Downloads.Get(ctx, int(userID), downloadID)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && dl == nil) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if dl.Status != downloads.StatusCompleted || (dl.FileIndex < 0 && dl.FileIndex != downloads.FileIndexWholeTorrent) {
		return nil, ErrNotReady
	}
	return dl, nil
}

// existingIntent resolves a Create conflict: the user's own intent with that
// id is returned (staged again when the user had cancelled it); anything
// else is a duplicate publication.
func (s *Service) existingIntent(ctx context.Context, userID int64, id string, at placement) (publicationintent.Intent, error) {
	existing, gerr := s.cfg.Intents.Get(ctx, id)
	if gerr == nil && existing.OwnerID == userID {
		if existing.State != publicationintent.Failed {
			return existing, nil
		}
		if err := at.mayRestage(existing); err != nil {
			return publicationintent.Intent{}, err
		}
		return s.runAgain(ctx, existing)
	}
	if gerr != nil && !errors.Is(gerr, publicationintent.ErrNotFound) {
		return publicationintent.Intent{}, gerr
	}
	// Not this request's intent: the journal's one-intent-per
	// (owner, logical destination, asset) rule matched another one.
	return publicationintent.Intent{}, ErrDuplicate
}

// runAgain stages a failed intent again, asked after a cancellation or an early
// failure.
func (s *Service) runAgain(ctx context.Context, existing publicationintent.Intent) (publicationintent.Intent, error) {
	if hash, _, local := LocalSource(existing.SourcePath); local {
		if err := s.checkLocal(ctx, existing.OwnerID, hash); err != nil {
			return publicationintent.Intent{}, err
		}
	}
	again, err := s.cfg.Intents.Restage(ctx, existing.OwnerID, existing.ID)
	if !errors.Is(err, publicationintent.ErrConflict) {
		return again, err
	}
	// A concurrent request may have restaged it first.
	if now, gerr := s.cfg.Intents.Get(ctx, existing.ID); gerr == nil && now.State != publicationintent.Failed {
		return now, nil
	}
	return publicationintent.Intent{}, ErrFinal
}

// intentFor admits the download's file in the cached .torrent and builds
// the intent.
func (s *Service) intentFor(ctx context.Context, userID int64, dl *downloads.Download, to publicationintent.Authorization, folder string) (publicationintent.Intent, error) {
	var hash metainfo.Hash
	if err := hash.FromHexString(strings.ToLower(dl.InfoHash)); err != nil {
		return publicationintent.Intent{}, ErrSource
	}
	doc, err := s.cfg.Metainfo.Metainfo(ctx, hash)
	if err != nil {
		if ctx.Err() != nil {
			return publicationintent.Intent{}, ctx.Err()
		}
		return publicationintent.Intent{}, ErrSource
	}
	index, size, err := singleFile(doc, dl)
	if err != nil {
		return publicationintent.Intent{}, err
	}
	name := ""
	if info, err := parseInfo(doc); err == nil {
		if info.Private != nil && *info.Private {
			return publicationintent.Intent{}, ErrProtected
		}
		_, name, _ = fileOf(info, index)
	}
	return buildIntent(s.cfg.NodeID, userID, to.AccountID, to.DestinationID, target{hash: hash, doc: doc, index: index, size: size, name: name, dir: folder, prefix: localSourcePrefix})
}

// target is one admitted file of a torrent and where its bytes come from.
type target struct {
	hash  metainfo.Hash
	doc   []byte
	index int
	size  int64
	name  string
	// dir is the Drive folder path of a pack file ("" = destination root).
	dir    string
	prefix string
}

// buildIntent admits the file in doc and builds its intent. The id ignores
// where the bytes come from: the same file to the same destination is one
// publication whichever way it was asked for.
func buildIntent(node string, userID int64, account, logical string, t target) (publicationintent.Intent, error) {
	adm, err := publicationpiecesstream.Admit(t.doc, t.hash, t.index, t.size)
	if err != nil {
		return publicationintent.Intent{}, ErrSource
	}
	return intentOf(node, userID, account, logical, t, adm.File(), sha256.Sum256(t.doc)), nil
}

// intentOf builds the intent of an admitted file f of t; docSum is the
// SHA-256 of t.doc (a batch computes it once for every file).
func intentOf(node string, userID int64, account, logical string, t target, f *publicationpieces.V1File, docSum [32]byte) publicationintent.Intent {
	infoHash := t.hash.HexString()
	key := fmt.Sprintf("publication/v1/torrent/%d/%s/%d/%s/%s", userID, infoHash, f.FileIndex(), account, logical)
	sum := sha256.Sum256([]byte(key))
	return publicationintent.Intent{
		ID:             "pub-" + hex.EncodeToString(sum[:16]),
		IdempotencyKey: hex.EncodeToString(sum[:]),
		OwnerID:        userID,
		SourceNodeID:   node,
		// A logical path: the stager reads through a torrent client, never
		// this path; its prefix says which (localSourcePrefix or
		// swarmSourcePrefix) and no filesystem layout is stored.
		SourcePath:      fmt.Sprintf("%s%s/%d", t.prefix, infoHash, f.FileIndex()),
		AssetID:         fmt.Sprintf("torrent:%s:%d", infoHash, f.FileIndex()),
		AssetVersion:    infoHash,
		DestinationID:   logical,
		TargetAccountID: account,
		ContentSize:     f.Length(),
		DigestAlgorithm: "sha256",
		ContentDigest:   hex.EncodeToString(docSum[:]),
		EvidenceMode:    publicationintent.EvidenceTorrentV1Pieces,
		Origin:          &publicationintent.OriginIdentity{InfoHash: infoHash, FileIndex: f.FileIndex(), Offset: f.Offset(), Length: f.Length()},
		DisplayName:     t.name,
		RemoteDir:       t.dir,
	}
}

// singleFile returns the file a download row names and its size. A
// whole-torrent row (how the UI stores a one-file torrent picked whole)
// names file 0 when the torrent holds exactly one file; a pack is refused.
func singleFile(doc []byte, dl *downloads.Download) (int, int64, error) {
	if dl.FileIndex >= 0 {
		if dl.FileSize <= 0 {
			return 0, 0, ErrNotReady
		}
		return dl.FileIndex, dl.FileSize, nil
	}
	info, err := parseInfo(doc)
	if err != nil {
		return 0, 0, ErrSource
	}
	if len(info.Files) > 1 {
		return 0, 0, ErrNotReady
	}
	return 0, info.TotalLength(), nil
}

func parseInfo(doc []byte) (*metainfo.Info, error) {
	mi, err := metainfo.Load(bytes.NewReader(doc))
	if err != nil {
		return nil, err
	}
	info, err := mi.UnmarshalInfo()
	if err != nil {
		return nil, err
	}
	return &info, nil
}
