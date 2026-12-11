package publicationpiecesstream

import (
	"fmt"

	"github.com/anacrolix/torrent/metainfo"

	"github.com/lgldsilva/jackui/internal/publicationpieces"
	"github.com/lgldsilva/jackui/internal/publicationstream"
)

// PackAdmission is a .torrent that passed BOTH envelope policies once, ready
// to admit any number of its files: Admit's whole-document checks (raw
// bounds, the stream policy, the pieces identity and typed cross-check) run
// once instead of once per file, which is what lets a request for thousands
// of files of one pack be staged in seconds. File admits one file exactly as
// Admit would; it keeps no copy of the document per file.
type PackAdmission struct {
	binder *publicationpieces.V1Binder
	files  []metainfo.FileInfo
	info   *metainfo.Info
}

// AdmitPack runs Admit's document-level policies over doc.
func AdmitPack(doc []byte, approvedInfoHash metainfo.Hash) (*PackAdmission, error) {
	if len(doc) == 0 {
		return nil, fmt.Errorf("%w: a metainfo document is required", ErrInvalid)
	}
	if err := publicationpieces.CheckRawBounds(doc); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrPiecesPolicy, err)
	}
	_, info, err := publicationstream.AdmitMetainfo(doc)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrStreamPolicy, err)
	}
	binder, err := publicationpieces.NewV1Binder(doc, approvedInfoHash)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrPiecesPolicy, err)
	}
	return &PackAdmission{binder: binder, files: info.UpvertedFiles(), info: info}, nil
}

// NumFiles is how many files the torrent lists.
func (p *PackAdmission) NumFiles() int { return p.binder.NumFiles() }

// FileLength is file index's declared length (false when out of range).
func (p *PackAdmission) FileLength(index int) (int64, bool) { return p.binder.FileLength(index) }

// File admits one file at size: the binding Admit(doc, hash, index,
// size).File() returns, refused exactly when Admit refuses it.
func (p *PackAdmission) File(fileIndex int, size int64) (*publicationpieces.V1File, error) {
	file, err := p.binder.Bind(fileIndex, size)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrPiecesPolicy, err)
	}
	if file.FileIndex() >= len(p.files) || p.files[file.FileIndex()].TorrentOffset != file.Offset() ||
		p.files[file.FileIndex()].Length != file.Length() || p.info.PieceLength != file.PieceLength() ||
		p.info.NumPieces()*metainfo.HashSize != file.HashBlockBytes() {
		return nil, fmt.Errorf("%w: the library's view of file %d disagrees with the raw binding", ErrPiecesPolicy, file.FileIndex())
	}
	return file, nil
}
