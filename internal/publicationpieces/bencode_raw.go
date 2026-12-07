package publicationpieces

import (
	"bytes"
	"errors"
	"fmt"
	"math"

	"github.com/anacrolix/torrent/metainfo"
)

// Input limits, enforced before anything is decoded or allocated for a
// piece. They are bounds on what a metainfo may make this package do, not
// validity rules of BitTorrent: a torrent outside them is refused (ErrAdmission),
// never truncated or resized.
const (
	// MaxMetainfoBytes bounds the metainfo document accepted by BindV1File.
	// Checked on the raw byte count before any decoding.
	MaxMetainfoBytes = 8 << 20
	// MaxPieceLength bounds the configured piece length. The READER holds
	// two buffers of at most the EFFECTIVE piece length (the configured one,
	// or the torrent's total when smaller): the piece buffers of one reader
	// are at most 2× this value (128 MiB), typically far less. That figure
	// covers those two buffers only — not the binding's hash block, not the
	// metainfo, not the checker (see VerifyPieceSourceContract) and not the
	// total memory of a process running several readers.
	MaxPieceLength = 64 << 20
	// maxBencodeDepth bounds nesting in the raw structure walk, so a
	// pathological document cannot drive the parser (or the typed decoder
	// that runs after it) into unbounded recursion.
	maxBencodeDepth = 8
	// MaxBencodeNodes bounds the number of bencode values (strings, integers,
	// lists, dictionaries) in the whole document. Bytes and depth alone do
	// not bound the work: a shallow list of millions of empty dictionaries
	// fits both. The walk counts every node — kept or skipped — and refuses
	// above the budget. Memory does not follow the count: a skipped value is
	// never materialized, and inside the info dict only the facts the
	// binding needs are kept (see rawInfo), so the walk's own memory is
	// bounded by MaxFiles and MaxPathElements, not by the node budget.
	MaxBencodeNodes = 1 << 20
	// MaxFiles bounds the files list of the info dict: one length per file
	// is kept by the walk and one library FileInfo per file is materialized
	// by the typed cross-check. It is enforced DURING the walk — the entry
	// that exceeds it is refused before it is parsed — so a longer list
	// allocates nothing per extra entry.
	MaxFiles = 1 << 16
	// MaxPathElements bounds the total number of path elements of the info
	// dict (`path` and `path.utf-8` together). The walk validates each
	// element and keeps none, but the typed cross-check materializes each as
	// a string, so this bounds that decode. Enforced during the walk.
	MaxPathElements = 1 << 16
)

var errStructure = errors.New("metainfo structure")

// ---- raw bencode walk ----
//
// The typed decoder is convenient but permissive in ways that matter for an
// identity that is the hash of the RAW bytes: a key it does not know may be
// ignored or rejected depending on the target type, and two decoders may
// disagree about a document that is not in canonical form. The structure is
// therefore walked first, in package-private terms, with strict rules:
//
//   - integers are canonical (no leading zeros, no "-0", no "+", within
//     int64); string lengths likewise, and must fit in the remaining input;
//   - dictionary keys are byte strings in STRICTLY increasing order, which
//     rules out duplicates as well as unsorted documents;
//   - nesting is bounded; the top-level value is a dictionary that consumes
//     the whole input.
//
// The walk materializes nothing: top-level values other than `info` are
// validated and skipped, and inside `info` only the facts the binding needs
// are kept (see rawInfo). The typed decoder then runs over the validated
// raw info bytes ALONE — never over the whole document, whose other fields
// it would materialize — and its result is cross-checked against the walk
// (see crossCheckTyped).

type bparser struct {
	b   []byte
	pos int
	// nodes counts every value seen, kept or skipped.
	nodes int64
	// kept counts values the walk kept as facts (integers, string spans,
	// file lengths): the only values that outlive the walk.
	kept int64
	// pathElements counts path elements seen so far, against MaxPathElements.
	pathElements int64
}

func (p *bparser) count() error {
	p.nodes++
	if p.nodes > MaxBencodeNodes {
		return structureErr("node budget of %d values exceeded", MaxBencodeNodes)
	}
	return nil
}

func structureErr(format string, args ...any) error {
	return fmt.Errorf("%w: %s", errStructure, fmt.Sprintf(format, args...))
}

// diagnosticSample caps how much of an offending byte run a refusal quotes.
const diagnosticSample = 32

// describe reports a run of the input as a short quoted sample followed by
// its full length and offset, so a refusal never formats — or allocates —
// in proportion to the run.
func describe(run []byte, offset int) string {
	if len(run) <= diagnosticSample {
		return fmt.Sprintf("%q (%d bytes at offset %d)", run, len(run), offset)
	}
	return fmt.Sprintf("%q… (%d bytes at offset %d)", run[:diagnosticSample], len(run), offset)
}

// describeDigits reports an over-long digit run by offset and count.
func describeDigits(run []byte, offset int) string {
	return fmt.Sprintf("%d digits at offset %d", len(run), offset)
}

// scalar is a value of the info dict or of a file entry that the walk keeps:
// an integer, a byte-string span of the document, or — when kind is 0 — some
// other value that was validated and skipped so the semantic check can
// refuse the key's type by name.
type scalar struct {
	present bool
	kind    byte // 'i', 's' or 0
	n       int64
	s       []byte
}

// infoFacts is what the raw walk keeps of the info dict: the facts the
// semantic check needs, nothing else. Byte spans alias the document.
type infoFacts struct {
	bytes       []byte // the raw info dict, exactly as encoded (identity)
	pieceLength scalar
	pieces      scalar
	name        scalar
	single      scalar // `length`
	private     scalar
	strings     map[string]scalar // `name.utf-8`, `source`
	files       scalar            // presence only
	fileLengths []int64           // multi-file: one per entry, in order
}

// rawInfo is what the validated info dict establishes: the identity bytes,
// the geometry inputs and the piece hashes. Byte spans alias the document
// except the pieces block, which is cloned because the binding keeps it.
type rawInfo struct {
	bytes       []byte // the raw info dict, exactly as encoded (identity)
	pieceLength int64
	pieces      []byte
	single      bool
	fileLengths []int64 // single-file: one entry
}

func (p *bparser) enter(depth int) error {
	if err := p.count(); err != nil {
		return err
	}
	if depth > maxBencodeDepth {
		return structureErr("nesting deeper than %d", maxBencodeDepth)
	}
	if p.pos >= len(p.b) {
		return structureErr("unexpected end of input")
	}
	return nil
}

// topWalk is the result of walking a metainfo document: the info dict's
// facts (nil without an info key), whether a NON-EMPTY `piece layers` is
// present, and
// the walk's counters. No top-level key NAME is retained: the top-level
// dictionary may be as wide as the node budget, and a name kept per key
// would make the walk's memory follow that width.
type topWalk struct {
	keyCount    int // top-level keys seen, in document order (diagnostics)
	pieceLayers bool
	info        *infoFacts
	nodes       int64
	kept        int64
}

// has reports whether the walk saw a key it had to remember. Only a
// non-empty `piece layers` is remembered (it refuses the document); every other key returns
// false, because nothing downstream reads it.
func (w *topWalk) has(key string) bool { return key == "piece layers" && w.pieceLayers }

// walkMetainfo walks a metainfo document: the top-level dictionary is read
// key by key, "info" is reduced to its facts (it is the identity and must be
// validated in depth) and every OTHER top-level value is validated and
// counted but skipped without allocating anything for it. Ordering is
// checked against the previous key as a span of the input, never a copy.
func walkMetainfo(b []byte) (*topWalk, error) {
	p := &bparser{b: b}
	w, err := p.topDict(1)
	if err != nil {
		return nil, err
	}
	if p.pos != len(b) {
		return nil, structureErr("%d trailing bytes after the top-level value", len(b)-p.pos)
	}
	w.nodes, w.kept = p.nodes, p.kept
	return w, nil
}

// keySpan is a dictionary key as a span of the input with the offset of its
// encoded form, for ordering and for diagnostics; never a copy.
type keySpan struct {
	b      []byte
	offset int
}

func (k keySpan) set() bool { return k.b != nil }

// nextKey reads a dictionary key at p.pos and enforces strictly increasing
// order against last (covers duplicates and unsorted documents). The key is
// a span of the document: the walk allocates nothing per node it visits,
// and so does its refusal.
func (p *bparser) nextKey(last keySpan) (keySpan, error) {
	if p.pos >= len(p.b) {
		return keySpan{}, structureErr("unterminated dictionary")
	}
	start := p.pos
	if p.b[p.pos] < '0' || p.b[p.pos] > '9' {
		return keySpan{}, structureErr("dictionary key is not a byte string at offset %d", start)
	}
	k, err := p.str()
	if err != nil {
		return keySpan{}, err
	}
	if last.set() && bytes.Compare(k, last.b) <= 0 {
		return keySpan{}, structureErr("dictionary key %s is duplicated or unsorted after the previous key %s", describe(k, start), describe(last.b, last.offset))
	}
	return keySpan{b: k, offset: start}, nil
}

// keyIs reports whether k is one of the names. The comparison compiles to a
// length check plus memcmp: no string is allocated.
func keyIs(k []byte, names ...string) bool {
	for _, n := range names {
		if string(k) == n {
			return true
		}
	}
	return false
}

// emptyDictAhead reports, without consuming anything, whether the next value
// is exactly the empty dictionary "de".
func (p *bparser) emptyDictAhead() bool {
	return p.pos+1 < len(p.b) && p.b[p.pos] == 'd' && p.b[p.pos+1] == 'e'
}

// atEnd reports whether p.pos is the dictionary terminator and consumes it.
func (p *bparser) atEnd() bool {
	if p.pos < len(p.b) && p.b[p.pos] == 'e' {
		p.pos++
		return true
	}
	return false
}

// topDict parses the document's top-level dictionary: "info" is reduced to
// its facts, everything else is skipped.
func (p *bparser) topDict(depth int) (*topWalk, error) {
	if err := p.enter(depth); err != nil {
		return nil, err
	}
	if p.b[p.pos] != 'd' {
		return nil, structureErr("top-level value is not a dictionary")
	}
	p.pos++
	out := &topWalk{}
	var last keySpan
	for !p.atEnd() {
		k, err := p.nextKey(last)
		if err != nil {
			return nil, err
		}
		last = k
		out.keyCount++
		if err := p.topValue(depth, k, out); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// topValue reads the value of top-level key k: "info" is reduced to its
// facts, everything else is skipped.
func (p *bparser) topValue(depth int, k keySpan, out *topWalk) error {
	if keyIs(k.b, "info") {
		info, err := p.infoDict(depth + 1)
		out.info = info
		return err
	}
	// An EMPTY `piece layers` dictionary carries no v2 data: the
	// library writes one for every pure v1 torrent it serializes
	// (the streamer's cached .torrent files). Only a non-empty one
	// marks a v2/hybrid document.
	out.pieceLayers = out.pieceLayers || (keyIs(k.b, "piece layers") && !p.emptyDictAhead())
	return p.skip(depth + 1)
}

// skip validates one value structurally (same rules as the kept values)
// without materializing anything. Dictionary keys inside a skipped
// dictionary obey the same strictly-increasing rule as the walked ones.
func (p *bparser) skip(depth int) error {
	if err := p.enter(depth); err != nil {
		return err
	}
	switch c := p.b[p.pos]; {
	case c == 'i':
		p.pos++
		_, err := p.int()
		return err
	case c >= '0' && c <= '9':
		_, err := p.str()
		return err
	case c == 'l':
		p.pos++
		return p.skipListItems(depth)
	case c == 'd':
		p.pos++
		return p.skipDictEntries(depth)
	default:
		return structureErr("unknown value type %q at offset %d", c, p.pos)
	}
}

// skipListItems skips the items of a list whose 'l' was consumed, through
// its terminator.
func (p *bparser) skipListItems(depth int) error {
	for !p.atEnd() {
		if err := p.skip(depth + 1); err != nil {
			return err
		}
	}
	return nil
}

// skipDictEntries skips the entries of a dictionary whose 'd' was consumed,
// through its terminator, enforcing the strictly increasing key order.
func (p *bparser) skipDictEntries(depth int) error {
	var last keySpan
	for !p.atEnd() {
		k, err := p.nextKey(last)
		if err != nil {
			return err
		}
		last = k
		if err := p.skip(depth + 1); err != nil {
			return err
		}
	}
	return nil
}

// value reads one value and keeps it as a scalar: an integer, a byte-string
// span, or — for lists and dictionaries, which no scalar key may hold — a
// validated skip recorded with kind 0.
func (p *bparser) value(depth int) (scalar, error) {
	if err := p.enter(depth); err != nil {
		return scalar{}, err
	}
	p.kept++
	switch c := p.b[p.pos]; {
	case c == 'i':
		p.pos++
		n, err := p.int()
		if err != nil {
			return scalar{}, err
		}
		return scalar{present: true, kind: 'i', n: n}, nil
	case c >= '0' && c <= '9':
		s, err := p.str()
		if err != nil {
			return scalar{}, err
		}
		return scalar{present: true, kind: 's', s: s}, nil
	default:
		return scalar{present: true}, p.skip(depth)
	}
}

// infoDict parses the info dict key by key into its facts. Keys must be in
// the closed set of a pure v1 info dict and in strictly increasing order;
// `files` is read by filesList, every other key is kept as a scalar.
func (p *bparser) infoDict(depth int) (*infoFacts, error) {
	if err := p.enter(depth); err != nil {
		return nil, err
	}
	if p.b[p.pos] != 'd' {
		return nil, structureErr("info is not a dictionary")
	}
	start := p.pos
	p.pos++
	out := &infoFacts{}
	var last keySpan
	for {
		if p.atEnd() {
			out.bytes = p.b[start:p.pos]
			return out, nil
		}
		k, err := p.nextKey(last)
		if err != nil {
			return nil, err
		}
		last = k
		if err := p.infoEntry(depth, k, out); err != nil {
			return nil, err
		}
	}
}

// infoEntry reads the value of info key k into out: the key must be in the
// closed set of a pure v1 info dict; `files` is read by filesList, every
// other key is kept as a scalar.
func (p *bparser) infoEntry(depth int, k keySpan, out *infoFacts) error {
	if !keyIs(k.b, infoKeys...) {
		return structureErr("info key %s is not part of a pure v1 info dict", describe(k.b, k.offset))
	}
	if keyIs(k.b, "files") {
		out.files.present = true // a non-list leaves no lengths: refused as such
		lengths, err := p.filesList(depth + 1)
		out.fileLengths = lengths
		return err
	}
	v, err := p.value(depth + 1)
	if err != nil {
		return err
	}
	out.keep(k.b, v)
	return nil
}

// keep records the scalar v of the info key k.
func (out *infoFacts) keep(k []byte, v scalar) {
	switch {
	case keyIs(k, "piece length"):
		out.pieceLength = v
	case keyIs(k, "pieces"):
		out.pieces = v
	case keyIs(k, "name"):
		out.name = v
	case keyIs(k, "length"):
		out.single = v
	case keyIs(k, "private"):
		out.private = v
	default: // name.utf-8, source
		if out.strings == nil {
			out.strings = map[string]scalar{}
		}
		out.strings[string(k)] = v
	}
}

// filesList reads the files list entry by entry and keeps one length per
// entry. MaxFiles is enforced here, during the walk: the entry that exceeds
// it is refused before it is parsed. A `files` value that is not a list is
// validated and skipped, leaving no lengths for the semantic check to refuse.
func (p *bparser) filesList(depth int) ([]int64, error) {
	if err := p.enter(depth); err != nil {
		return nil, err
	}
	if p.b[p.pos] != 'l' {
		return nil, p.skip(depth)
	}
	p.pos++
	var lengths []int64
	for i := 0; ; i++ {
		if p.atEnd() {
			return lengths, nil
		}
		// The entry that would exceed the limit is refused before it is
		// parsed; a list of exactly MaxFiles entries is admitted.
		if i >= MaxFiles {
			return nil, structureErr("%d files, above the limit of %d", i+1, MaxFiles)
		}
		if p.pos >= len(p.b) {
			return nil, structureErr("unterminated list")
		}
		if p.b[p.pos] != 'd' {
			return nil, structureErr("file %d is not a dictionary", i)
		}
		n, err := p.fileEntry(depth+1, i)
		if err != nil {
			return nil, err
		}
		lengths = append(lengths, n)
	}
}

// fileEntry parses one file entry and returns its length: keys in the
// closed set of a pure v1 file entry, `path` and `path.utf-8` validated
// element by element against MaxPathElements, `length` required to be a
// non-negative integer.
func (p *bparser) fileEntry(depth, file int) (int64, error) {
	if err := p.enter(depth); err != nil {
		return 0, err
	}
	p.pos++ // 'd', checked by the caller
	var fe fileEntryFacts
	var last keySpan
	for !p.atEnd() {
		k, err := p.nextKey(last)
		if err != nil {
			return 0, err
		}
		last = k
		if err := p.fileEntryKey(depth, file, k, &fe); err != nil {
			return 0, err
		}
	}
	return fe.result(file)
}

// fileEntryFacts is what the walk keeps of one file entry.
type fileEntryFacts struct {
	length     scalar
	haveLength bool
	havePath   bool
}

// fileEntryKey reads the value of file entry key k into fe: the key must be
// in the closed set of a pure v1 file entry.
func (p *bparser) fileEntryKey(depth, file int, k keySpan, fe *fileEntryFacts) error {
	if !keyIs(k.b, fileKeys...) {
		return structureErr("file %d key %s is not part of a pure v1 file entry", file, describe(k.b, k.offset))
	}
	if keyIs(k.b, "length") {
		v, err := p.value(depth + 1)
		if err != nil {
			return err
		}
		fe.length, fe.haveLength = v, true
		return nil
	}
	if err := p.pathList(depth+1, file, k.b, k.offset); err != nil {
		return err
	}
	fe.havePath = true
	return nil
}

// result is the entry's length once every key was read: a path is required
// and the length must be a non-negative integer.
func (fe *fileEntryFacts) result(file int) (int64, error) {
	if !fe.havePath {
		return 0, structureErr("file %d has no path", file)
	}
	if !fe.haveLength || fe.length.kind != 'i' || fe.length.n < 0 {
		return 0, structureErr("file %d length must be a non-negative integer", file)
	}
	return fe.length.n, nil
}

// pathList validates a `path` or `path.utf-8` value in place: a non-empty
// list of non-empty byte strings without separators, NUL or the special
// elements "." and "..". Elements are counted against MaxPathElements and
// none is kept.
func (p *bparser) pathList(depth, file int, key []byte, keyOffset int) error {
	if err := p.enter(depth); err != nil {
		return err
	}
	if p.b[p.pos] != 'l' {
		if err := p.skip(depth); err != nil {
			return err
		}
		return structureErr("file %d %s must be a non-empty list", file, describe(key, keyOffset))
	}
	p.pos++
	elems := 0
	for !p.atEnd() {
		if err := p.pathElement(file, key, keyOffset); err != nil {
			return err
		}
		elems++
	}
	if elems == 0 {
		return structureErr("file %d %s must be a non-empty list", file, describe(key, keyOffset))
	}
	return nil
}

// pathElement reads and validates one element of a `path` or `path.utf-8`
// list, counting it against MaxPathElements; nothing is kept.
func (p *bparser) pathElement(file int, key []byte, keyOffset int) error {
	if p.pos >= len(p.b) {
		return structureErr("unterminated list")
	}
	elemOffset := p.pos
	if p.b[p.pos] < '0' || p.b[p.pos] > '9' {
		return structureErr("file %d %s has an invalid element (not a byte string) at offset %d", file, describe(key, keyOffset), elemOffset)
	}
	s, err := p.str()
	if err != nil {
		return err
	}
	p.pathElements++
	if p.pathElements > MaxPathElements {
		return structureErr("file %d %s: the info dict carries more than %d path elements, above the limit of %d", file, describe(key, keyOffset), MaxPathElements, MaxPathElements)
	}
	if len(s) == 0 || bytes.ContainsAny(s, "/\\\x00") || string(s) == "." || string(s) == ".." {
		return structureErr("file %d %s has an invalid element %s", file, describe(key, keyOffset), describe(s, elemOffset))
	}
	return nil
}

// digits reads a canonical non-negative decimal run: at least one digit, no
// leading zero unless the value is exactly zero. The run is returned as a
// span of the document; no allocation.
func (p *bparser) digits() ([]byte, error) {
	start := p.pos
	for p.pos < len(p.b) && p.b[p.pos] >= '0' && p.b[p.pos] <= '9' {
		p.pos++
	}
	s := p.b[start:p.pos]
	if len(s) == 0 {
		return nil, structureErr("expected digits at offset %d", start)
	}
	if len(s) > 1 && s[0] == '0' {
		return nil, structureErr("non-canonical number %s (leading zero)", describeDigits(s, start))
	}
	return s, nil
}

// parseDigits converts a canonical digit run, refusing values outside int64
// (checked at every step, so no intermediate can wrap).
func parseDigits(s []byte, offset int) (int64, error) {
	var n int64
	for _, c := range s {
		d := int64(c - '0')
		if n > (math.MaxInt64-d)/10 {
			return 0, structureErr("number with %s does not fit in int64", describeDigits(s, offset))
		}
		n = n*10 + d
	}
	return n, nil
}

// int parses a canonical bencode integer: "i" has been consumed.
func (p *bparser) int() (int64, error) {
	negative := false
	start := p.pos
	if p.pos < len(p.b) && p.b[p.pos] == '-' {
		negative = true
		p.pos++
	}
	digits, err := p.digits()
	if err != nil {
		return 0, err
	}
	if negative && len(digits) == 1 && digits[0] == '0' {
		return 0, structureErr("non-canonical integer -0 at offset %d", p.pos)
	}
	if p.pos >= len(p.b) || p.b[p.pos] != 'e' {
		return 0, structureErr("unterminated integer at offset %d", p.pos)
	}
	p.pos++
	n, err := parseDigits(digits, start)
	if err != nil {
		if negative {
			return 0, fmt.Errorf("negative integer: %w", err)
		}
		return 0, err
	}
	if negative {
		n = -n
	}
	return n, nil
}

// str parses a byte string with a canonical length that fits in the input.
func (p *bparser) str() ([]byte, error) {
	start := p.pos
	digits, err := p.digits()
	if err != nil {
		return nil, err
	}
	n, err := parseDigits(digits, start)
	if err != nil {
		return nil, fmt.Errorf("string length: %w", err)
	}
	if p.pos >= len(p.b) || p.b[p.pos] != ':' {
		return nil, structureErr("string length not followed by ':' at offset %d", p.pos)
	}
	p.pos++
	if n < 0 || n > int64(len(p.b)-p.pos) {
		return nil, structureErr("string of %d bytes overruns the input (%d left)", n, len(p.b)-p.pos)
	}
	s := p.b[p.pos : p.pos+int(n)]
	p.pos += int(n)
	return s, nil
}

// ---- semantic validation of a v1 metainfo ----

// infoKeys is the closed set of keys a pure v1 info dict may carry here:
// exactly what the library's typed Info can represent, so the typed decode
// that follows cannot differ from the raw reading. Anything else — `meta
// version`, `file tree`, `comment`, `attr`, … — is refused.
var infoKeys = []string{
	"name", "name.utf-8", "piece length", "pieces", "length", "files", "private", "source",
}

// fileKeys is the closed set of keys a v1 file entry may carry.
var fileKeys = []string{"length", "path", "path.utf-8"}

// admissionErr wraps a structural or semantic refusal as an ErrAdmission.
func admissionErr(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrAdmission, fmt.Sprintf(format, args...))
}

// validateRawMetainfo walks and validates the whole document and returns the
// raw info facts. Every refusal is an ErrAdmission naming the rule.
//
// Top-level rules, all that the identity needs: the document is ONE canonical
// dictionary, `piece layers` is absent or an empty dictionary (a non-empty
// one is v2/hybrid data) and `info` is present and
// a dictionary. No other top-level field is typed-checked or materialized:
// none is part of the identity (the infohash covers the info dict only) and
// nothing here reads them, so a document the library's metainfo.Load would
// refuse for a malformed `announce` or `creation date` binds here. Callers
// that need the library to load the document must check that separately.
func validateRawMetainfo(doc []byte) (*rawInfo, error) {
	if len(doc) > MaxMetainfoBytes {
		return nil, admissionErr("metainfo is %d bytes, above the limit of %d", len(doc), MaxMetainfoBytes)
	}
	walk, err := walkMetainfo(doc)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrAdmission, err)
	}
	if walk.has("piece layers") {
		return nil, admissionErr("metainfo carries piece layers (v2/hybrid); only v1 is accepted")
	}
	info := walk.info
	if info == nil || len(info.bytes) == 0 {
		return nil, admissionErr("metainfo has no info dict (magnet links are not accepted)")
	}
	if err := info.checkGeometry(); err != nil {
		return nil, err
	}
	if err := info.checkNaming(); err != nil {
		return nil, err
	}
	return info.layout()
}

// checkGeometry enforces the piece length and the pieces block.
func (info *infoFacts) checkGeometry() error {
	if !info.pieceLength.present {
		return admissionErr("info has no piece length")
	}
	if info.pieceLength.kind != 'i' || info.pieceLength.n <= 0 {
		return admissionErr("piece length must be a positive integer")
	}
	if info.pieceLength.n > MaxPieceLength {
		return admissionErr("piece length %d exceeds the limit of %d", info.pieceLength.n, MaxPieceLength)
	}
	if !info.pieces.present {
		return admissionErr("info has no pieces")
	}
	if info.pieces.kind != 's' || len(info.pieces.s) == 0 || len(info.pieces.s)%metainfo.HashSize != 0 {
		return admissionErr("pieces must be a non-empty byte string of %d-byte hashes", metainfo.HashSize)
	}
	return nil
}

// checkNaming enforces name, the optional byte-string keys and private.
func (info *infoFacts) checkNaming() error {
	if !info.name.present {
		return admissionErr("info has no name")
	}
	if info.name.kind != 's' || len(info.name.s) == 0 {
		return admissionErr("name must be a non-empty byte string")
	}
	for _, k := range []string{"name.utf-8", "source"} {
		if v, ok := info.strings[k]; ok && v.kind != 's' {
			return admissionErr("%s must be a byte string", k)
		}
	}
	if info.private.present && (info.private.kind != 'i' || (info.private.n != 0 && info.private.n != 1)) {
		return admissionErr("private must be 0 or 1")
	}
	return nil
}

// layout enforces exactly one of `length` and `files` and builds the
// rawInfo of a dict whose geometry and naming were already checked.
func (info *infoFacts) layout() (*rawInfo, error) {
	switch {
	case info.single.present && info.files.present:
		return nil, admissionErr("info carries both length and files; the layout is ambiguous")
	case !info.single.present && !info.files.present:
		return nil, admissionErr("info carries neither length nor files")
	}
	// The pieces block is cloned because the binding keeps it for the life of
	// every reader over it; the identity bytes alias the document and are
	// used only within BindV1File.
	out := &rawInfo{bytes: info.bytes, pieceLength: info.pieceLength.n, pieces: bytes.Clone(info.pieces.s)}
	if info.single.present {
		if info.single.kind != 'i' || info.single.n < 0 {
			return nil, admissionErr("length must be a non-negative integer")
		}
		out.single, out.fileLengths = true, []int64{info.single.n}
		return out, nil
	}
	if len(info.fileLengths) == 0 {
		return nil, admissionErr("files must be a non-empty list")
	}
	out.fileLengths = info.fileLengths
	return out, nil
}

// CheckRawBounds enforces the STRUCTURAL limits of this package over the
// whole document — the byte budget (MaxMetainfoBytes), the node budget
// (MaxBencodeNodes), the depth limit and the canonical bencode rules (see
// the walk's rules at the top of this file) — and NOTHING of the v1 policy:
// the info dict is validated structurally like any other top-level value,
// not read for its facts. It allocates nothing per node (every value is
// skipped, none kept) and is the check a caller runs BEFORE it hands the
// same document to a typed decoder that materializes what it decodes
// (the library's metainfo.Load, which the publicationstream admission
// runs): a document outside the bounds is refused here first, so that
// decoder never does the work. Every refusal is an ErrAdmission. Passing
// the bounds says nothing about whether BindV1File or any other policy
// accepts the document.
func CheckRawBounds(doc []byte) error {
	if len(doc) > MaxMetainfoBytes {
		return admissionErr("metainfo is %d bytes, above the limit of %d", len(doc), MaxMetainfoBytes)
	}
	if len(doc) == 0 {
		return admissionErr("metainfo is required")
	}
	p := &bparser{b: doc}
	if err := p.boundsDict(1); err != nil {
		return fmt.Errorf("%w: %v", ErrAdmission, err)
	}
	if p.pos != len(doc) {
		return fmt.Errorf("%w: %v", ErrAdmission, structureErr("%d trailing bytes after the top-level value", len(doc)-p.pos))
	}
	return nil
}

// boundsDict is topDict with every value skipped, `info` included.
func (p *bparser) boundsDict(depth int) error {
	if err := p.enter(depth); err != nil {
		return err
	}
	if p.b[p.pos] != 'd' {
		return structureErr("top-level value is not a dictionary")
	}
	p.pos++
	var last keySpan
	for {
		if p.atEnd() {
			return nil
		}
		k, err := p.nextKey(last)
		if err != nil {
			return err
		}
		last = k
		if err := p.skip(depth + 1); err != nil {
			return err
		}
	}
}
