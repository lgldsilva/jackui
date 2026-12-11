package publicationpieces

import (
	"fmt"

	"github.com/anacrolix/torrent/metainfo"
)

// V1Binder binds many files of ONE metainfo document: it runs BindV1File's
// document-level admission (size bound, raw walk, identity, typed
// cross-check) once, then binds each file by its geometry alone. A pack of
// thousands of files is admitted in one pass instead of one whole-document
// walk per file. Every V1File it returns is the one BindV1File would return
// for the same (document, identity, index, size).
type V1Binder struct {
	raw      *rawInfo
	infoHash metainfo.Hash
	// offsets[i] is file i's offset; total is the sum of every length. Both
	// are computed once, with BindV1File's overflow checks.
	offsets []int64
	total   int64
}

// NewV1Binder admits the document under the approved identity, exactly as
// BindV1File does before it looks at any file.
func NewV1Binder(metainfoBytes []byte, approvedInfoHash metainfo.Hash) (*V1Binder, error) {
	if len(metainfoBytes) == 0 {
		return nil, fmt.Errorf("%w: metainfo is required", ErrAdmission)
	}
	if approvedInfoHash == (metainfo.Hash{}) {
		return nil, fmt.Errorf("%w: an approved infohash is required to bind the metainfo", ErrAdmission)
	}
	raw, err := validateRawMetainfo(metainfoBytes)
	if err != nil {
		return nil, err
	}
	if got := metainfo.HashBytes(raw.bytes); got != approvedInfoHash {
		return nil, fmt.Errorf("%w: metainfo infohash %s is not the approved identity %s", ErrAdmission, got, approvedInfoHash)
	}
	if err := crossCheckTyped(raw, approvedInfoHash); err != nil {
		return nil, err
	}
	total, _, err := sumLengths(raw.fileLengths, 0)
	if err != nil {
		return nil, err
	}
	offsets := make([]int64, len(raw.fileLengths))
	var at int64
	for i, l := range raw.fileLengths {
		offsets[i] = at
		at += l // cannot overflow: sumLengths checked the whole sum
	}
	return &V1Binder{raw: raw, infoHash: approvedInfoHash, offsets: offsets, total: total}, nil
}

// NumFiles is how many files the document lists (1 for a single-file torrent).
func (b *V1Binder) NumFiles() int { return len(b.raw.fileLengths) }

// FileLength is the declared length of file index (false when out of range).
func (b *V1Binder) FileLength(index int) (int64, bool) {
	if index < 0 || index >= len(b.raw.fileLengths) {
		return 0, false
	}
	return b.raw.fileLengths[index], true
}

// Bind binds one file, refusing exactly what bindGeometry refuses.
func (b *V1Binder) Bind(fileIndex int, wantSize int64) (*V1File, error) {
	if fileIndex < 0 || fileIndex >= len(b.raw.fileLengths) {
		return nil, fmt.Errorf("%w: file index %d out of range (%d files)", ErrAdmission, fileIndex, len(b.raw.fileLengths))
	}
	length := b.raw.fileLengths[fileIndex]
	switch {
	case length <= 0:
		return nil, fmt.Errorf("%w: file %d is empty; it has no bytes to prove", ErrAdmission, fileIndex)
	case wantSize < 0:
		return nil, fmt.Errorf("%w: the declared size %d is invalid", ErrAdmission, wantSize)
	case length != wantSize:
		return nil, fmt.Errorf("%w: torrent file %d is %d bytes, the intent says %d", ErrAdmission, fileIndex, length, wantSize)
	}
	implied := b.total / b.raw.pieceLength
	if b.total%b.raw.pieceLength != 0 {
		implied++
	}
	if n := len(b.raw.pieces) / metainfo.HashSize; int64(n) != implied {
		return nil, fmt.Errorf("%w: v1 piece hashes cover %d pieces, the files imply %d", ErrAdmission, n, implied)
	}
	offset := b.offsets[fileIndex]
	return &V1File{
		bound:       true,
		infoHash:    b.infoHash,
		index:       fileIndex,
		offset:      offset,
		length:      length,
		pieceLength: b.raw.pieceLength,
		total:       b.total,
		hashes:      b.raw.pieces,
		first:       int(offset / b.raw.pieceLength),
		last:        int((offset + length - 1) / b.raw.pieceLength),
	}, nil
}
