// Package publicationpieces derives integrity evidence for publishing ONE
// file of a BitTorrent v1 torrent that has no prior SHA-256 of its own.
//
// It is disabled by default: nothing in the server constructs anything here
// (publicationintent uses only its error sentinels; publicationbridge also
// calls CheckRawBounds and reads MaxMetainfoBytes). The only composition
// with publicationstream is the adapter in internal/publicationpiecesstream,
// constructed only by internal/publicationbridge — itself not constructed by
// the server — and by tests. Bytes reach the
// reader only through the PieceSource interface: in-memory in this package's
// tests, and — through that adapter — whole pieces of a loopback torrent over
// publicationstream's bounded cache in the adapter's tests.
//
// # Two kinds of digest, never confused
//
//   - ExternalDigest (mode manifest_sha256): a SHA-256 that comes from a
//     trusted manifest INDEPENDENT of the source. It says what the file must
//     be; the source is judged against it. This is the existing
//     publicationintent path (StreamRequest.Digest, StreamingBody.Verify) and
//     it is unchanged.
//   - StreamDigest (mode torrent_v1_pieces): a SHA-256 OBSERVED over the
//     bytes one pass delivered, where every delivered byte came out of a
//     whole piece that hashed to the metainfo's v1 piece hash. It says what
//     was sent; it lets a readback prove the receiver stored the same
//     sequence. It is NOT an independent digest of the source: if a policy
//     requires one, do not publish without a trusted manifest that provides
//     it. There is no conversion from StreamDigest to ExternalDigest.
//
// # What proves the bytes
//
// The approved metainfo (pinned by infohash) says which bytes belong to the
// file. In v1 a piece is a range of the CONCATENATION of all files, so a
// piece shared with a neighbour can only be proven whole: the neighbour's
// bytes are fetched too, the WHOLE piece is compared with its hash (the last,
// short piece respected) and only then is the intersection with the target
// emitted, in order, exactly once, from a PRIVATE copy of the validated
// piece. A piece the source cannot supply whole, a piece that fails its
// hash, a source that claims completeness but holds other bytes, or a
// canceled context end the pass with a terminal error and no digest. A
// persisted "complete" flag is never consulted: the hash is the only arbiter.
//
// # Trust preconditions on the source, and what is NOT promised
//
//   - The metainfo is trusted by IDENTITY only (the approved infohash). A
//     metainfo chosen by a third party proves consistency with the content
//     that third party chose; v1 piece hashes are SHA-1 and are not treated
//     as collision-resistant against an adversary who can pick the content.
//   - PieceSource PRECONDITION: every write to buf completes before
//     ReadPiece returns; nothing writes to it afterwards, concurrently or
//     later, except inside a later ReadPiece call. The reader hands the same
//     buffer to every call and keeps a reference, so a write outside a call
//     is a data race on that buffer, not a controlled failure — this package
//     does not tolerate one and makes no promise about it. The reader copies
//     each returned piece into a private buffer and hashes and emits only the
//     copy, so what is emitted is exactly what was proven even if the source
//     reuses or retains the shared buffer on the next call. For a concrete
//     adapter the precondition is CHECKED, never proven, by
//     VerifyPieceSourceContract run UNDER THE RACE DETECTOR (the
//     publicationstream adapter runs exactly that check in its tests). What each of
//     the two can see is documented on the checker and is narrower than
//     "any late write": the settle comparison reports a buffer that ENDS a
//     window different from how it began it, and the detector reports only
//     the access pairs that raced during the run. Neither proves the
//     ABSENCE of a post-return write. An adapter whose correctness depends
//     on there being none must copy into a buffer it never touches again.
//   - Nothing is promised about availability: a source can always refuse or
//     corrupt a piece; the pass then ends without a digest.
//   - The approved infohash comes from the caller; this package verifies that
//     the raw bytes hash to it, not who approved it or that the approval is
//     current (TOCTOU on the approval is the caller's concern). Observed is
//     a StreamDigest — what this pass sent — never an ExternalDigest.
//
// # Limits
//
// The metainfo is bounded by MaxMetainfoBytes on the raw size before any
// decoding, by MaxBencodeNodes over the whole document and by MaxFiles and
// MaxPathElements over the two wide structures of the info dict. Memory over
// the bind path follows those limits, not the document's shape: the raw walk
// materializes nothing (unused top-level values are validated and skipped
// and no top-level key NAME is kept, however wide the dictionary; inside the
// info dict only the facts the binding needs are kept: one length per file;
// refusals quote at most a short sample of an offending key or digit run,
// with its offset and length), the typed cross-check decodes the validated
// info dict ALONE —
// never the whole document — into the library's Info, which costs one
// FileInfo per file and one string per path element, and the binding keeps a
// copy of the pieces block (at most the document size). Every figure is
// transient except the pieces copy: the typed Info is discarded once the
// facts agree. See the limit constants for the measured cost at each limit.
//
// The piece length is bounded by MaxPieceLength before any allocation; the
// reader holds two buffers of the effective piece length (at most 128 MiB
// per reader — those two buffers only, not the process) with no global
// budget across readers and no quota: a caller admitting many concurrent
// readers pays that per reader. VerifyPieceSourceContract is separate and
// costlier; its cost is documented on it. Cancellation is cooperative: it is
// observed between piece loads and never interrupts a ReadPiece in progress.
// The reader is not safe for concurrent use; Observed is for the caller
// after the pass.
package publicationpieces

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"math"
	"slices"

	"github.com/anacrolix/torrent/bencode"
	"github.com/anacrolix/torrent/metainfo"
)

var (
	// ErrAdmission: the metainfo, identity, file or size was refused before
	// any piece was requested.
	ErrAdmission = errors.New("publication pieces refused by admission checks")
	// ErrInvalid: a nil or unbound argument to the reader constructor.
	ErrInvalid = errors.New("invalid publication pieces argument")
	// ErrPieceUnavailable: the source could not supply a piece whole (bytes
	// missing, read failed). The wrapped error is the source's own reason.
	// Nothing is claimed about the piece's content.
	ErrPieceUnavailable = errors.New("torrent piece could not be supplied whole")
	// ErrPieceMismatch: a whole piece was supplied and does not hash to its
	// metainfo hash. Its bytes are unproven and none of them is emitted.
	ErrPieceMismatch = errors.New("torrent piece does not match its metainfo hash")
	// ErrPassClosed: the reader was closed (Close). Every later non-empty
	// Read returns it — unless the pass had already ended with another
	// error, which Close keeps — and no digest is ever observed, even for a
	// pass that had completed. An empty Read keeps returning (0, nil).
	ErrPassClosed = errors.New("publication pieces pass is closed")
)

// IntegrityMode names the evidence a publication digest rests on. The modes
// never fall back to each other.
type IntegrityMode string

const (
	// ModeManifestSHA256: a digest from a trusted manifest independent of
	// the source (ExternalDigest). The existing path; unchanged.
	ModeManifestSHA256 IntegrityMode = "manifest_sha256"
	// ModeTorrentV1Pieces: no prior digest; the v1 metainfo is the only
	// evidence about the SOURCE and the SHA-256 is observed over the proven
	// bytes (StreamDigest).
	ModeTorrentV1Pieces IntegrityMode = "torrent_v1_pieces"
)

// ExternalDigestRequired reports whether the mode needs a digest given by
// a manifest independent of the source.
func (m IntegrityMode) ExternalDigestRequired() bool { return m == ModeManifestSHA256 }

// StreamDigestIsIndependent reports whether a digest observed over the
// delivered bytes counts as an independent digest of the source in this
// mode. It never does in torrent_v1_pieces mode.
func (m IntegrityMode) StreamDigestIsIndependent() bool { return false }

// ExternalDigest is a SHA-256 (lowercase hex) from a trusted manifest that
// is independent of the source. See the package doc.
type ExternalDigest string

// StreamDigest is a SHA-256 (lowercase hex) OBSERVED over the bytes one pass
// delivered. It proves the receiver stored the sequence that was sent; it is
// not an independent digest of the source and must not be stored where an
// ExternalDigest is expected. See the package doc.
type StreamDigest string

func isSHA256Hex(s string) bool {
	if len(s) != sha256.Size*2 {
		return false
	}
	for _, c := range s {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

// String is the lowercase hex digest.
func (d StreamDigest) String() string { return string(d) }

// Valid reports whether the digest is 64 lowercase hex characters.
func (d StreamDigest) Valid() bool { return isSHA256Hex(string(d)) }

// String is the lowercase hex digest.
func (d ExternalDigest) String() string { return string(d) }

// Valid reports whether the digest is 64 lowercase hex characters.
func (d ExternalDigest) Valid() bool { return isSHA256Hex(string(d)) }

// V1File is one file of an approved v1 metainfo, bound before any I/O: the
// infohash is the approved identity, and index, offset, size, piece length
// and piece range are all derived from the metainfo bytes. Only
// BindV1File produces a bound value; the zero value is refused by
// NewV1PieceReader. The file NAME is not part of the identity.
type V1File struct {
	bound       bool
	infoHash    metainfo.Hash
	index       int
	offset      int64 // of the file in the concatenation of all files
	length      int64
	pieceLength int64
	total       int64
	hashes      []byte // the v1 pieces block, one 20-byte hash per piece
	first, last int    // inclusive piece range
}

// valid reports whether the binding was produced by BindV1File and is
// internally consistent.
func (f *V1File) valid() bool {
	return f != nil && f.bound && len(f.hashes) > 0 && len(f.hashes)%metainfo.HashSize == 0 &&
		f.length > 0 && f.pieceLength > 0 && f.pieceLength <= MaxPieceLength && f.total > 0 &&
		f.offset >= 0 && f.offset <= f.total-f.length && f.index >= 0 &&
		f.first >= 0 && f.last >= f.first && f.last < len(f.hashes)/metainfo.HashSize &&
		f.first == int(f.offset/f.pieceLength) && f.last == int((f.offset+f.length-1)/f.pieceLength)
}

// InfoHash is the approved v1 infohash the metainfo was bound to.
func (f *V1File) InfoHash() metainfo.Hash { return f.infoHash }

// FileIndex is the file's index in the metainfo.
func (f *V1File) FileIndex() int { return f.index }

// Offset is the file's first byte in the concatenation of all files.
func (f *V1File) Offset() int64 { return f.offset }

// Length is the file size derived from the metainfo.
func (f *V1File) Length() int64 { return f.length }

// PieceLength is the metainfo's piece length (the last piece may be shorter).
func (f *V1File) PieceLength() int64 { return f.pieceLength }

// PieceRange is the inclusive range of pieces the file intersects.
func (f *V1File) PieceRange() (first, last int) { return f.first, f.last }

// ReaderBufferBytes is the size of EACH of the two piece buffers a
// V1PieceReader over this file allocates at its first Read (the effective
// piece length: min(PieceLength, the torrent's total)). A caller that
// accounts memory reserves 2× this value per reader; see ReaderFootprint.
func (f *V1File) ReaderBufferBytes() int64 { return min(f.pieceLength, f.total) }

// HashBlockBytes is the size of the v1 hash block a V1PieceReader copies at
// construction (20 bytes per piece of the torrent, at most MaxMetainfoBytes).
func (f *V1File) HashBlockBytes() int { return len(f.hashes) }

// ReaderFootprint is the piece memory ONE V1PieceReader over this file holds
// while it exists: its two piece buffers plus its own copy of the hash block.
// It is the figure a memory budget reserves per reader (the adapter in
// internal/publicationpiecesstream does). It is NOT the process cost of the
// pass: the torrent client's, the cache's and the adapter's own memory are
// outside it, and the figure is an admission bound on what the reader will
// allocate, not a quota on the whole process.
func (f *V1File) ReaderFootprint() int64 { return 2*f.ReaderBufferBytes() + int64(len(f.hashes)) }

// Mode is always ModeTorrentV1Pieces: a binding carries no external digest.
func (f *V1File) Mode() IntegrityMode { return ModeTorrentV1Pieces }

// Clone returns a deep copy of the binding (the hash block included): a
// caller handed a clone can replace or scribble on it without changing what
// the original binding — and every reader captured from it — judges against.
func (f *V1File) Clone() *V1File {
	if f == nil {
		return nil
	}
	c := *f
	c.hashes = bytes.Clone(f.hashes)
	return &c
}

// pieceLen is the effective length of piece i: the configured length, except
// the short last piece. pieceStart + pieceLen(i) is at most total.
func (f *V1File) pieceLen(i int) int64 {
	return min(f.pieceLength, f.total-int64(i)*f.pieceLength)
}

// pieceIntersection returns the range [start,end) WITHIN piece index that
// belongs to the file. It is computed from the effective piece length, so a
// short last piece near MaxInt64 never wraps pieceStart+pieceLength.
func (f *V1File) pieceIntersection(index int) (start, end int64) {
	pieceStart := int64(index) * f.pieceLength // index < numPieces ⇒ < total
	pieceEnd := pieceStart + f.pieceLen(index) // ≤ total
	start = max(f.offset-pieceStart, 0)
	end = min(pieceEnd, f.offset+f.length) - pieceStart // file end ≤ total
	return start, end
}

// pieceHash returns the metainfo hash of piece index.
func (f *V1File) pieceHash(index int) (metainfo.Hash, bool) {
	if index < 0 || index >= len(f.hashes)/metainfo.HashSize {
		return metainfo.Hash{}, false
	}
	var out metainfo.Hash
	copy(out[:], f.hashes[index*metainfo.HashSize:(index+1)*metainfo.HashSize])
	return out, true
}

// BindV1File validates the metainfo bytes against the approved identity and
// derives the file's geometry, all before any piece is requested. It fails
// closed (ErrAdmission) for: a document above MaxMetainfoBytes, a missing
// or unparsable metainfo (magnets included), an absent or different approved
// infohash, a structure that is not a canonical, unambiguous pure v1 info
// dict (see bencode_raw.go), a piece length above MaxPieceLength, piece
// hashes that do not cover exactly the pieces the sizes imply, a total
// length that overflows int64, a negative length, an empty torrent or target
// file, and an index or size that disagrees with the metainfo. Top-level
// fields other than `info` are neither typed-checked nor materialized: they
// are not part of the identity and nothing here reads them (see
// validateRawMetainfo); a document the library's metainfo.Load would refuse
// for one of them binds here.
//
// approvedInfoHash must come from the intent's approved identity, never
// from the metainfo being checked.
//
// NOT a loadability guarantee for the whole document. This function reads
// the info dict only; publicationstream (AdmitMetainfo, and New through it)
// runs the library's metainfo.Load over the WHOLE document and refuses what
// it rejects (a document that binds here — `announce` as an integer, say —
// fails that admission), and conversely this raw walk refuses documents the
// library loads (a v1 `attr` extension, duplicate keys). The two policies
// are INTERSECTED, never reconciled, by the adapter in
// internal/publicationpiecesstream (Admit): a document reaches a piece only
// if it passed both. A caller that does not go through that adapter must not
// take a successful BindV1File as a promise that publicationstream will load
// the same bytes.
func BindV1File(metainfoBytes []byte, approvedInfoHash metainfo.Hash, fileIndex int, wantSize int64) (*V1File, error) {
	if len(metainfoBytes) == 0 {
		return nil, fmt.Errorf("%w: metainfo is required", ErrAdmission)
	}
	if approvedInfoHash == (metainfo.Hash{}) {
		return nil, fmt.Errorf("%w: an approved infohash is required to bind the metainfo", ErrAdmission)
	}
	// 1. Size bound, raw structure and pure-v1 shape, before any typed decode.
	raw, err := validateRawMetainfo(metainfoBytes)
	if err != nil {
		return nil, err
	}
	// 2. Identity: the hash of the RAW info bytes as the document carries them.
	if got := metainfo.HashBytes(raw.bytes); got != approvedInfoHash {
		return nil, fmt.Errorf("%w: metainfo infohash %s is not the approved identity %s", ErrAdmission, got, approvedInfoHash)
	}
	// 3. Typed decode of the validated info bytes, cross-checked against
	// the raw reading.
	if err := crossCheckTyped(raw, approvedInfoHash); err != nil {
		return nil, err
	}
	// 4. Geometry from the raw facts, every addition checked.
	return bindGeometry(raw, approvedInfoHash, fileIndex, wantSize)
}

// crossCheckTyped runs the library's typed decoder over the validated RAW
// info bytes — the same bytes whose hash was matched to the approved
// identity — and refuses unless it read the same facts as the raw walk:
// otherwise the two readings would disagree about what the identity covers.
// Only the info dict is decoded: the library's whole-document decoder
// materializes every field it does not know, and the other top-level fields
// are neither part of the identity nor read here (see validateRawMetainfo).
// What the walk kept bounds this decode: keys are in the library's own set,
// at most MaxFiles entries and MaxPathElements path elements exist, and the
// node budget was enforced before it. Pure v1 is asserted again on the typed
// view; a non-empty `piece layers` is refused on the raw document.
func crossCheckTyped(raw *rawInfo, approvedInfoHash metainfo.Hash) error {
	var info metainfo.Info
	if err := bencode.Unmarshal(raw.bytes, &info); err != nil {
		return fmt.Errorf("%w: typed decode of the raw info dict: %v", ErrAdmission, err)
	}
	if metainfo.HashBytes(raw.bytes) != approvedInfoHash {
		return fmt.Errorf("%w: typed decode did not preserve the raw info dict (infohash differs)", ErrAdmission)
	}
	if info.MetaVersion != 0 || info.HasV2() || !info.HasV1() || info.FileTree.NumEntries() != 0 {
		return fmt.Errorf("%w: only v1 metainfo (meta version 0) is accepted, got meta version %d", ErrAdmission, info.MetaVersion)
	}
	if info.PieceLength != raw.pieceLength || !bytes.Equal(info.Pieces, raw.pieces) {
		return fmt.Errorf("%w: typed decode disagrees with the raw info dict", ErrAdmission)
	}
	lengths := make([]int64, 0, len(info.Files)+1)
	if len(info.Files) == 0 {
		lengths = append(lengths, info.Length)
	}
	for _, fi := range info.Files {
		lengths = append(lengths, fi.Length)
	}
	if !slices.Equal(lengths, raw.fileLengths) {
		return fmt.Errorf("%w: typed decode disagrees with the raw info dict", ErrAdmission)
	}
	return nil
}

// bindGeometry derives the binding from the raw facts: index, size, a total
// summed with every addition checked, the piece count the sizes imply, and
// the piece range of the target.
func bindGeometry(raw *rawInfo, approvedInfoHash metainfo.Hash, fileIndex int, wantSize int64) (*V1File, error) {
	if fileIndex < 0 || fileIndex >= len(raw.fileLengths) {
		return nil, fmt.Errorf("%w: file index %d out of range (%d files)", ErrAdmission, fileIndex, len(raw.fileLengths))
	}
	length := raw.fileLengths[fileIndex]
	if length <= 0 {
		return nil, fmt.Errorf("%w: file %d is empty; it has no bytes to prove", ErrAdmission, fileIndex)
	}
	if wantSize < 0 {
		return nil, fmt.Errorf("%w: the declared size %d is invalid", ErrAdmission, wantSize)
	}
	if length != wantSize {
		return nil, fmt.Errorf("%w: torrent file %d is %d bytes, the intent says %d", ErrAdmission, fileIndex, length, wantSize)
	}
	total, offset, err := sumLengths(raw.fileLengths, fileIndex)
	if err != nil {
		return nil, err
	}
	// Pieces implied by the sizes, without an overflow-prone +pieceLength-1.
	implied := total / raw.pieceLength
	if total%raw.pieceLength != 0 {
		implied++
	}
	if n := len(raw.pieces) / metainfo.HashSize; int64(n) != implied {
		return nil, fmt.Errorf("%w: v1 piece hashes cover %d pieces, the files imply %d", ErrAdmission, n, implied)
	}
	return &V1File{
		bound:       true,
		infoHash:    approvedInfoHash,
		index:       fileIndex,
		offset:      offset,
		length:      length,
		pieceLength: raw.pieceLength,
		total:       total,
		hashes:      raw.pieces,
		first:       int(offset / raw.pieceLength),
		last:        int((offset + length - 1) / raw.pieceLength),
	}, nil
}

// sumLengths returns the total of every extent and the offset of file
// fileIndex (the sum of every extent before it). Each addition is checked
// before it is made, so a wrap-around can never become a small positive
// total that happens to match the number of piece hashes.
func sumLengths(lengths []int64, fileIndex int) (total, offset int64, err error) {
	for i, n := range lengths {
		if total > math.MaxInt64-n {
			return 0, 0, fmt.Errorf("%w: total length overflows int64 at file %d", ErrAdmission, i)
		}
		total += n
		if i < fileIndex {
			offset = total
		}
	}
	if total <= 0 {
		return 0, 0, fmt.Errorf("%w: torrent is empty", ErrAdmission)
	}
	return total, offset, nil
}

// PieceSource supplies WHOLE pieces of the bound torrent, by index.
//
// ReadPiece must either fill buf completely with the piece's bytes (buf is
// exactly the piece's EFFECTIVE length per the metainfo, the short last
// piece included) and return nil, or return an error. It must not report
// success for a partial piece, and it must not return a piece it cannot
// read whole (a neighbour's bytes missing included). It blocks until the
// piece is available or ctx is done. Its notion of completeness is NOT
// trusted: every piece it returns is hashed before any byte is emitted.
//
// Buffer ownership: buf belongs to the reader, which reuses the same buffer
// for every call. CONTRACT: every write to buf completes before ReadPiece
// returns; the source never writes to it after returning — not concurrently,
// not later — except inside a subsequent ReadPiece call. It may keep the
// reference. The reader copies the piece at once and hashes and emits only
// the copy, so a source that scribbles on the retained buffer on its NEXT
// call changes nothing; one that writes outside a call is a data race this
// package does not tolerate (verify the adapter with
// VerifyPieceSourceContract under -race).
type PieceSource interface {
	ReadPiece(ctx context.Context, index int, buf []byte) error
}

// V1PieceReader is one sequential pass over a V1File: an io.Reader that
// yields only the file's bytes, each from a piece proven whole, in order and
// exactly once, and observes the StreamDigest of what it delivered. The
// pass never rewinds; a restart is a new reader. It is not safe for
// concurrent use.
//
// Cancellation: the context is consulted when a piece is requested, after
// the source returns (even with success) and immediately before bytes are
// handed out; a context that ended at any of those points ends the pass
// with the context's error and no digest. Delivery of the file's LAST byte
// is the completion point: a cancellation observed only after it leaves the
// digest in place and further reads return io.EOF.
type V1PieceReader struct {
	// file is the binding BY VALUE (hashes deep-copied): the caller may
	// replace or scribble on its own *V1File between reads; this pass keeps
	// judging every piece against the identity it started with.
	file   V1File
	pieces PieceSource
	ctx    context.Context

	// src is the buffer handed to the source (which may retain it); own is
	// the private copy that is hashed and emitted. Both are sized by the
	// effective piece length, never by the configured piece length.
	src, own []byte
	emit     []byte // the part of own that belongs to the file
	emitPos  int
	piece    int  // piece loaded in own
	loaded   bool // own holds the (validated) piece `piece`
	next     int64
	sum      hash.Hash
	err      error // terminal: every later non-empty Read returns it
	// resumeSkip is, for a pass moved to a Checkpoint (ResumeAt), the
	// checkpoint byte's position inside the first piece to load; zero otherwise.
	resumeSkip int
}

// NewV1PieceReader starts a pass over file reading pieces from source. The
// binding is captured BY VALUE and its hash block (20 bytes per piece of the
// torrent, at most MaxMetainfoBytes) is copied AT CONSTRUCTION: replacing
// the caller's *V1File with another binding, or scribbling on its hashes,
// after the reader exists changes nothing about this pass — every piece is
// judged against the identity approved when the reader was built. No piece
// is requested and no PIECE buffer is allocated before the first Read; the
// reader's memory before it is the copied hash block. A nil or unbound
// (zero) file, a nil source or a nil context is refused.
func NewV1PieceReader(ctx context.Context, file *V1File, source PieceSource) (*V1PieceReader, error) {
	if ctx == nil || source == nil || !file.valid() {
		return nil, ErrInvalid
	}
	captured := *file
	captured.hashes = bytes.Clone(file.hashes)
	return &V1PieceReader{file: captured, pieces: source, ctx: ctx, piece: file.first, sum: sha256.New()}, nil
}

// Offset is the number of target bytes delivered so far.
func (r *V1PieceReader) Offset() int64 { return r.next }

// Err is the pass's terminal error, if any: a piece that could not be
// proven, the context's error, or ErrPassClosed once closed. Once set, every
// non-empty Read returns it (an empty Read returns 0, nil as always) and no
// digest is ever observed.
func (r *V1PieceReader) Err() error { return r.err }

// bufferedBytes is the memory the reader holds for pieces (tests and
// adapters): two buffers of the effective piece length.
func (r *V1PieceReader) bufferedBytes() int { return cap(r.src) + cap(r.own) }

// retainedBytes is what the reader still holds of its ReaderFootprint: the
// two piece buffers and its private copy of the hash block. Tests assert it
// is the footprint before Close and zero after.
func (r *V1PieceReader) retainedBytes() int { return r.bufferedBytes() + len(r.file.hashes) }

// Observed returns the StreamDigest of the pass and true only when the pass
// delivered exactly the file's bytes, all proven, with no terminal error.
// A partial, failed or canceled pass never yields a digest.
func (r *V1PieceReader) Observed() (StreamDigest, bool) {
	if !r.file.valid() || r.err != nil || r.next != r.file.length {
		return "", false
	}
	return StreamDigest(hex.EncodeToString(r.sum.Sum(nil))), true
}

// Read implements io.Reader.
func (r *V1PieceReader) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	if r.err != nil {
		return 0, r.err
	}
	if r.next == r.file.length {
		// Completion point: the last byte was delivered. The context no
		// longer has a say on this pass.
		return 0, io.EOF
	}
	if cerr := r.ctx.Err(); cerr != nil {
		return 0, r.fail(r.ctxErr(r.piece, cerr))
	}
	if r.emitPos >= len(r.emit) {
		if err := r.loadNext(); err != nil {
			return 0, err
		}
	}
	// Immediately before handing bytes out. This and the check after the
	// source returns are deliberately redundant: with the current flow every
	// load is followed by an emission in the same Read, so either check alone
	// catches a context that ended during the load. Both are kept because the
	// contract names both points, and a future change that decouples loading
	// from emitting (prefetch) must not silently lose one of them.
	if cerr := r.ctx.Err(); cerr != nil {
		return 0, r.fail(r.ctxErr(r.piece, cerr))
	}
	n := copy(p, r.emit[r.emitPos:])
	r.emitPos += n
	r.next += int64(n)
	r.sum.Write(p[:n])
	return n, nil
}

func (r *V1PieceReader) ctxErr(piece int, err error) error {
	return fmt.Errorf("reading torrent at piece %d: %w", piece, err)
}

// loadNext proves the next piece whole and keeps only the file's part of
// it. Every failure here is terminal.
func (r *V1PieceReader) loadNext() error {
	if r.loaded {
		r.piece++
	}
	if r.piece > r.file.last {
		return io.EOF
	}
	if cerr := r.ctx.Err(); cerr != nil {
		return r.fail(r.ctxErr(r.piece, cerr))
	}
	if r.src == nil {
		n := int(min(r.file.pieceLength, r.file.total))
		r.src, r.own = make([]byte, n), make([]byte, n)
	}
	index := r.piece
	sbuf, obuf := r.src[:r.file.pieceLen(index)], r.own[:r.file.pieceLen(index)]
	// The hash is the arbiter: whatever the source claims, its bytes are
	// compared with the metainfo's hash for the WHOLE piece before any part
	// of it becomes visible.
	if err := r.pieces.ReadPiece(r.ctx, index, sbuf); err != nil {
		if cerr := r.ctx.Err(); cerr != nil {
			return r.fail(r.ctxErr(index, cerr))
		}
		return r.fail(fmt.Errorf("%w: piece %d: %w", ErrPieceUnavailable, index, err))
	}
	if cerr := r.ctx.Err(); cerr != nil {
		return r.fail(r.ctxErr(index, cerr))
	}
	// Private copy: the source's buffer is never read again after this line,
	// and the proof is computed over the copy the caller will be served.
	copy(obuf, sbuf)
	want, ok := r.file.pieceHash(index)
	if !ok {
		return r.fail(fmt.Errorf("%w: piece %d carries no v1 hash", ErrAdmission, index))
	}
	got := hashPiece(obuf)
	if !bytes.Equal(got[:], want[:]) {
		return r.fail(fmt.Errorf("%w: piece %d", ErrPieceMismatch, index))
	}
	start, end := r.file.pieceIntersection(index)
	if start < 0 || end > int64(len(obuf)) || end <= start {
		return r.fail(fmt.Errorf("%w: piece %d intersection [%d,%d) is outside the piece", ErrAdmission, index, start, end))
	}
	r.emit, r.emitPos, r.loaded = obuf[start:end], 0, true
	r.skipResumed(start)
	return nil
}

// Close ends the pass. Every later non-empty Read returns the pass's
// terminal error: ErrPassClosed, unless the pass had already ended with
// another error, which Close keeps rather than replacing. An empty Read
// keeps returning (0, nil), before and after Close. Observed never yields a
// digest — for a pass that had completed too; a caller reads its digest
// BEFORE closing. Everything the READER retained of its ReaderFootprint (the
// two piece buffers and its private copy of the hash block) is DROPPED: from
// here on this reader references none of it. The rest of a piece already
// verified and partly delivered is never delivered.
//
// What Close does not cover is what the PieceSource retained. The buffer
// handed to ReadPiece belongs to the reader, but the source may keep the
// reference (the PieceSource contract allows it) and nothing here reaches
// into the source: a source that kept the buffer still references that
// memory after Close. So "the footprint is given back with nothing of it
// still referenced" holds only for a source KNOWN not to retain the buffer.
// In internal/publicationpiecesstream the concrete PieceSource (the adapter
// over publicationstream.PieceReader) does not retain it, which is why that
// adapter returns its budget reservation at Close; an adapter over a source
// that retains must not read this as releasing the buffer on its behalf.
// Dropped means the reader's references are gone; the memory becomes
// collectable only once NOTHING else references it either (a slice the
// caller kept into it, a source that retained the buffer), and when it is
// actually reclaimed is the garbage collector's business — nothing here
// claims it happens at Close.
// Cancellation of a Read in progress is the owner's concern (the pass's
// context): Close itself does not interrupt one and must not race with a
// Read; the adapter in internal/publicationpiecesstream synchronizes the two.
func (r *V1PieceReader) Close() {
	if r.err == nil {
		r.err = ErrPassClosed
	}
	r.emit, r.emitPos = nil, 0
	r.src, r.own = nil, nil
	r.file.hashes = nil // the private copy of the hash block: part of the footprint
	r.loaded = false
}

func (r *V1PieceReader) fail(err error) error {
	r.err = err
	r.emit, r.emitPos = nil, 0
	return err
}

// hashPiece is the v1 piece hash: SHA-1 by protocol definition (BEP 3),
// computed with the library's own v1 hasher over exactly one piece.
func hashPiece(piece []byte) metainfo.Hash {
	got, err := metainfo.GeneratePieces(bytes.NewReader(piece), int64(len(piece)), nil)
	if err != nil || len(got) != metainfo.HashSize {
		return metainfo.Hash{}
	}
	var h metainfo.Hash
	copy(h[:], got)
	return h
}
