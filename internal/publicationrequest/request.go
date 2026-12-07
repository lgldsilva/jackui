// Package publicationrequest turns a user's request to publish a completed
// torrent download to a Drive destination into a staged torrent_v1_pieces
// publication intent.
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
	"github.com/lgldsilva/jackui/internal/publicationpiecesstream"
)

var (
	ErrInvalid    = errors.New("publicationrequest: invalid request")
	ErrNotFound   = errors.New("publicationrequest: download not found")
	ErrNotReady   = errors.New("publicationrequest: download not completed or not a single file")
	ErrSource     = errors.New("publicationrequest: the cached .torrent does not admit the file")
	ErrNotAllowed = errors.New("publicationrequest: not allowed to publish to this destination")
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
}

type Config struct {
	// NodeID is this node: its torrent client serves the bytes.
	NodeID     string
	Downloads  Downloads
	Metainfo   MetainfoStore
	Authorizer publicationintent.Authorizer
	Intents    Intents
}

type Service struct{ cfg Config }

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
	dl, err := s.cfg.Downloads.Get(ctx, int(userID), downloadID)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && dl == nil) {
		return publicationintent.Intent{}, ErrNotFound
	}
	if err != nil {
		return publicationintent.Intent{}, err
	}
	if dl.Status != downloads.StatusCompleted || dl.FileIndex < 0 || dl.FileSize <= 0 {
		return publicationintent.Intent{}, ErrNotReady
	}
	bind := publicationintent.Authorization{PrincipalID: userID, DestinationID: logical, AccountID: account}
	if err := s.cfg.Authorizer.Authorize(ctx, bind); err != nil {
		return publicationintent.Intent{}, fmt.Errorf("%w: %w", ErrNotAllowed, err)
	}
	in, err := s.intentFor(ctx, userID, dl, account, logical)
	if err != nil {
		return publicationintent.Intent{}, err
	}
	created, err := s.cfg.Intents.Create(ctx, in)
	if errors.Is(err, publicationintent.ErrConflict) {
		existing, gerr := s.cfg.Intents.Get(ctx, in.ID)
		if gerr == nil && existing.OwnerID == userID {
			return existing, nil
		}
	}
	return created, err
}

// intentFor admits the download's file in the cached .torrent and builds
// the intent.
func (s *Service) intentFor(ctx context.Context, userID int64, dl *downloads.Download, account, logical string) (publicationintent.Intent, error) {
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
	adm, err := publicationpiecesstream.Admit(doc, hash, dl.FileIndex, dl.FileSize)
	if err != nil {
		return publicationintent.Intent{}, ErrSource
	}
	f := adm.File()
	infoHash := hash.HexString()
	key := fmt.Sprintf("publication/v1/torrent/%d/%s/%d/%s/%s", userID, infoHash, dl.FileIndex, account, logical)
	sum := sha256.Sum256([]byte(key))
	docSum := sha256.Sum256(doc)
	return publicationintent.Intent{
		ID:             "pub-" + hex.EncodeToString(sum[:16]),
		IdempotencyKey: hex.EncodeToString(sum[:]),
		OwnerID:        userID,
		SourceNodeID:   s.cfg.NodeID,
		// A logical path: the stager reads through the torrent client, never
		// this path, and no filesystem layout is stored.
		SourcePath:      fmt.Sprintf("torrent/%s/%d", infoHash, dl.FileIndex),
		AssetID:         fmt.Sprintf("torrent:%s:%d", infoHash, dl.FileIndex),
		AssetVersion:    infoHash,
		DestinationID:   logical,
		TargetAccountID: account,
		ContentSize:     f.Length(),
		DigestAlgorithm: "sha256",
		ContentDigest:   hex.EncodeToString(docSum[:]),
		EvidenceMode:    publicationintent.EvidenceTorrentV1Pieces,
		Origin:          &publicationintent.OriginIdentity{InfoHash: infoHash, FileIndex: f.FileIndex(), Offset: f.Offset(), Length: f.Length()},
	}, nil
}
