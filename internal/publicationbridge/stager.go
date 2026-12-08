package publicationbridge

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"fmt"

	"github.com/anacrolix/torrent/metainfo"

	"github.com/lgldsilva/jackui/internal/publicationintent"
	"github.com/lgldsilva/jackui/internal/publicationpieces"
	"github.com/lgldsilva/jackui/internal/publicationpiecesstream"
	"github.com/lgldsilva/jackui/internal/publicationsource"
)

// OpenProvenBody implements publicationintent.ProvenStager. In order, each
// step refusing before the next: the node, the journaled origin, the cached
// .torrent, both envelope policies and the origin's geometry; only then the
// torrent's slot, the Source (disk admission, cache, loopback or swarm client) and
// the body.
func (s *Stager) OpenProvenBody(ctx context.Context, nodeID, sourcePath, assetID, assetVersion string) (publicationintent.ProvenBody, error) {
	if s == nil || ctx == nil {
		return nil, ErrInvalid
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if nodeID != s.cfg.NodeID {
		// Not ErrSourceMismatch: a stager configured for the wrong node must
		// not fail every intent it is handed for good.
		return nil, fmt.Errorf("%w: the source is on node %q, this stager serves %q", publicationsource.ErrBinding, nodeID, s.cfg.NodeID)
	}
	adm, err := s.admit(ctx, publicationintent.SourceRef{NodeID: nodeID, Path: sourcePath, AssetID: assetID, AssetVersion: assetVersion})
	if err != nil {
		return nil, err
	}
	e, err := s.acquire(ctx, adm)
	if err != nil {
		return nil, err
	}
	body, err := adm.OpenBody(ctx, e.src, s.cfg.Memory)
	if err != nil {
		e.release()
		return nil, err
	}
	return &stagedBody{Body: body, release: e.release}, nil
}

// admit resolves ref to its journaled origin and admits the node's cached
// .torrent for it, with the origin's exact geometry.
func (s *Stager) admit(ctx context.Context, ref publicationintent.SourceRef) (*publicationpiecesstream.Admitted, error) {
	origin, err := s.cfg.Origins.OriginForSource(ctx, ref)
	if errors.Is(err, publicationintent.ErrNotFound) {
		return nil, fmt.Errorf("%w: no admitted origin is journaled for the source", publicationintent.ErrSourceMismatch)
	}
	if err != nil {
		return nil, err
	}
	hash, err := parseInfoHash(origin.InfoHash)
	if err != nil {
		return nil, err
	}
	doc, err := s.cfg.Metainfo.Metainfo(ctx, hash)
	if err != nil {
		return nil, err
	}
	adm, err := publicationpiecesstream.Admit(doc, hash, origin.FileIndex, origin.Length)
	if err != nil {
		return nil, admitRefusal(doc, hash, origin, err)
	}
	if off := adm.File().Offset(); off != origin.Offset {
		return nil, fmt.Errorf("%w: the metainfo places the file at offset %d, the origin at %d", publicationintent.ErrSourceMismatch, off, origin.Offset)
	}
	return adm, nil
}

// admitRefusal classifies a refused admission. A document that is not the
// origin's torrent (another infohash, or unreadable) is a local cache
// problem: ErrNoMetainfo, which the intent survives. So is a refusal of the
// envelope alone (top-level fields the infohash does not cover): the same
// info dict under a bare envelope is admitted, so rewriting the cached file
// fixes it. Only the origin's own info dict refusing the origin (its
// geometry or a policy on the dict) is deterministic — every document with
// that infohash carries the same dict — and so ErrSourceMismatch, keeping
// the policy class too.
func admitRefusal(doc []byte, hash metainfo.Hash, origin publicationintent.OriginIdentity, err error) error {
	if publicationpieces.CheckRawBounds(doc) != nil {
		return fmt.Errorf("%w: %w", ErrNoMetainfo, err)
	}
	mi, lerr := metainfo.Load(bytes.NewReader(doc))
	if lerr != nil || mi.HashInfoBytes() != hash {
		return fmt.Errorf("%w: the cached document is not the origin's torrent: %w", ErrNoMetainfo, err)
	}
	var bare bytes.Buffer
	if werr := (&metainfo.MetaInfo{InfoBytes: mi.InfoBytes}).Write(&bare); werr == nil {
		if _, aerr := publicationpiecesstream.Admit(bare.Bytes(), hash, origin.FileIndex, origin.Length); aerr == nil {
			return fmt.Errorf("%w: only the cached document's envelope is refused: %w", ErrNoMetainfo, err)
		}
	}
	return fmt.Errorf("%w: %w", publicationintent.ErrSourceMismatch, err)
}

// parseInfoHash accepts only the canonical lowercase hex of a v1 infohash.
func parseInfoHash(s string) (metainfo.Hash, error) {
	var h metainfo.Hash
	b, err := hex.DecodeString(s)
	if err != nil || len(b) != len(h) || hex.EncodeToString(b) != s {
		return h, fmt.Errorf("%w: the journaled origin has no canonical v1 infohash", publicationintent.ErrSourceMismatch)
	}
	copy(h[:], b)
	return h, nil
}

// stagedBody is the proven body plus its Source's lifetime: closing it
// closes the pass first, then the Source, and frees the torrent's slot.
type stagedBody struct {
	*publicationpiecesstream.Body
	release func()
}

func (b *stagedBody) Close() error {
	err := b.Body.Close()
	b.release()
	return err
}
