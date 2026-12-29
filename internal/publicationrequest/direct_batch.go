package publicationrequest

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"slices"
	"strings"

	"github.com/anacrolix/torrent/metainfo"

	"github.com/lgldsilva/jackui/internal/publicationintent"
	"github.com/lgldsilva/jackui/internal/publicationpieces"
	"github.com/lgldsilva/jackui/internal/publicationpiecesstream"
)

// MaxBatchFiles bounds the file list of one batch: no torrent the pieces
// policy admits has more files.
const MaxBatchFiles = publicationpieces.MaxFiles

// DirectBatchRequest asks for many files of ONE torrent to one destination:
// the listed FileIndices, or every file when All is set (FileIndices empty).
type DirectBatchRequest struct {
	Magnet      string
	InfoHash    string
	FileIndices []int
	All         bool
	Account     string
	Logical     string
	TargetNode  string
	// Subdir is a folder path under the destination every file publishes
	// into (ValidSubdir); "" keeps the default layout. A file already
	// published to the destination stays in the folder it has.
	Subdir string
	// Restage, when set, names the only files a cancelled publication is staged
	// again for; the others stay cancelled and count as Skipped. The caller may
	// not know that they were cancelled: hidden ones are left out of what it is
	// told. Nil stages every one again.
	Restage *[]int
}

// keepsCancelled tells whether a cancelled publication of the file stays so.
func (r DirectBatchRequest) keepsCancelled(index int) bool {
	return r.Restage != nil && !slices.Contains(*r.Restage, index)
}

// BatchProgress counts a batch's files as it goes: Created (new intents),
// Existing (already asked for; a cancelled one is staged again), Skipped
// (empty files, or cancelled ones left so) and Failed (refused, FirstError says
// why). Total is known once the torrent's metainfo is.
type BatchProgress struct {
	Total, Done, Created, Existing, Skipped, Failed int
	FirstError                                      error
	// Files names the files that were refused, skipped or already published,
	// for a request of up to MaxFileResults files (nil for a bigger one). It
	// only grows: a report keeps a valid view of it.
	Files []FileResult
}

// MaxFileResults is the largest batch reported file by file.
const MaxFileResults = 1000

// FileResult is one file a batch did not create: refused (Err set), Skipped or
// published before, in Folder ("" = the destination's root).
type FileResult struct {
	Index  int
	Folder string
	// Skipped: an empty file, or a cancelled one left as it is.
	Skipped bool
	Err     error
}

// DirectBatch is a validated batch request, ready to run. Preparing it is
// cheap (no metainfo fetch); Run does the slow part and may outlive the
// HTTP request that asked for it.
type DirectBatch struct {
	s         *Service
	userID    int64
	req       DirectBatchRequest
	hash      metainfo.Hash
	magnet    string
	at        placement
	indices   []int
	seedOrder *publicationintent.BatchSeedOrder
}

// PrepareDirectBatch checks what can be checked without the metainfo: the
// request, the target node and the user's grant for the destination.
func (s *Service) PrepareDirectBatch(ctx context.Context, userID int64, r DirectBatchRequest) (*DirectBatch, error) {
	if s.cfg.Resolver == nil {
		return nil, ErrUnsupported
	}
	if ctx == nil || userID <= 0 || strings.TrimSpace(r.Account) == "" || strings.TrimSpace(r.Logical) == "" ||
		r.All == (len(r.FileIndices) > 0) || len(r.FileIndices) > MaxBatchFiles || !ValidSubdir(r.Subdir) ||
		r.Restage != nil && len(*r.Restage) > MaxBatchFiles {
		return nil, ErrInvalid
	}
	indices := slices.Clone(r.FileIndices)
	slices.Sort(indices)
	indices = slices.Compact(indices)
	if len(indices) > 0 && indices[0] < 0 {
		return nil, ErrInvalid
	}
	hash, magnet, err := directTarget(DirectRequest{Magnet: r.Magnet, InfoHash: r.InfoHash})
	if err != nil {
		return nil, err
	}
	at, err := s.place(ctx, r.TargetNode)
	if err != nil {
		return nil, err
	}
	bind := publicationintent.Authorization{PrincipalID: userID, DestinationID: r.Logical, AccountID: r.Account}
	if err := s.cfg.Authorizer.Authorize(ctx, bind); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrNotAllowed, err)
	}
	folder, err := s.userFolder(ctx, userID, r.Account, r.Logical)
	if err != nil {
		return nil, err
	}
	r.Subdir = under(folder, r.Subdir)
	var order *publicationintent.BatchSeedOrder
	if store, ok := s.cfg.Intents.(interface {
		BeginSeedBatch(context.Context, int64, publicationintent.PackKey) (*publicationintent.BatchSeedOrder, error)
	}); ok {
		order, err = store.BeginSeedBatch(ctx, userID, publicationintent.PackKey{InfoHash: hash.HexString(), AccountID: r.Account, LogicalID: r.Logical})
		if err != nil {
			return nil, err
		}
	}
	return &DirectBatch{seedOrder: order, s: s, userID: userID, req: r, hash: hash, magnet: magnet, at: at, indices: indices}, nil
}

// Key identifies what the batch publishes (torrent, destination, node and
// the files picked): two batches with the same key create the same intents,
// so a second one only follows the first; another selection of the same
// torrent is another batch.
func (b *DirectBatch) Key() string {
	return strings.Join([]string{b.hash.HexString(), b.req.Account, b.req.Logical, b.at.node, b.selection(), b.req.Subdir, b.restaged()}, "\x00")
}

// restaged names the files that may be staged again: "" when all may.
func (b *DirectBatch) restaged() string {
	if b.req.Restage == nil {
		return ""
	}
	indices := slices.Clone(*b.req.Restage)
	slices.Sort(indices)
	return digest(slices.Compact(indices))
}

// selection names the files picked: "all", or a digest of the indices.
func (b *DirectBatch) selection() string {
	if b.req.All {
		return "all"
	}
	return digest(b.indices)
}

func digest(indices []int) string {
	h := sha256.New()
	var buf [8]byte
	for _, i := range indices {
		binary.BigEndian.PutUint64(buf[:], uint64(i))
		h.Write(buf[:])
	}
	return hex.EncodeToString(h.Sum(nil))
}

// InfoHash is the batch's torrent.
func (b *DirectBatch) InfoHash() metainfo.Hash { return b.hash }

// Run fetches the metainfo (once), admits the pack once and creates the
// intent of every asked file, reporting progress after each. Asking again
// is idempotent: a file whose intent exists counts as Existing (a cancelled
// one is staged again), so a run cut short by a restart is resumed by
// running the same request again. each, when set, gets every created or
// existing intent (the caller asks for seeding there). It returns the final
// progress; the error is set when nothing could be created at all (the
// metainfo, the policy or ctx) — per-file refusals are counted instead.
func (b *DirectBatch) Run(ctx context.Context, report func(BatchProgress), each func(publicationintent.Intent)) (BatchProgress, error) {
	ctx = b.seedOrder.Context(ctx)
	var p BatchProgress
	s := b.s
	magnet := s.resolvableMagnet(ctx, b.hash, b.magnet)
	doc, err := s.metainfoFor(ctx, b.hash, magnet)
	if err != nil {
		return p, err
	}
	info, err := parseInfo(doc)
	if err != nil {
		return p, ErrSource
	}
	if (s.cfg.RefusePrivate || b.at.remote) && info.Private != nil && *info.Private {
		return p, ErrPrivate
	}
	pack, err := publicationpiecesstream.AdmitPack(doc, b.hash)
	if err != nil {
		return p, ErrSource
	}
	indices := b.indices
	if b.req.All {
		indices = make([]int, pack.NumFiles())
		for i := range indices {
			indices[i] = i
		}
	}
	p.Total = len(indices)
	notify(report, p)
	if err := s.share(ctx, b.at, target{hash: b.hash, doc: doc}); err != nil {
		return p, err
	}
	run := batchRun{b: b, doc: doc, docSum: sha256.Sum256(doc), info: info, pack: pack, report: report, each: each, p: p}
	run.known = run.packMembers(ctx)
	recorded := false
	for chunk := range slices.Chunk(indices, publicationintent.MaxCreateMany) {
		if err := ctx.Err(); err != nil {
			return run.p, err
		}
		run.chunk(ctx, chunk)
		if b.magnet != "" && (run.p.Created+run.p.Existing) > 0 && !recorded {
			if err := s.rememberTrackers(ctx, b.userID, b.hash, b.magnet); err != nil {
				return run.p, err
			}
			recorded = true
		}
	}
	return run.p, ctx.Err()
}

func notify(report func(BatchProgress), p BatchProgress) {
	if report != nil {
		report(p)
	}
}

type outcome int

const (
	outcomeCreated outcome = iota
	outcomeExisting
	outcomeSkipped
	outcomeFailed
)

func (p *BatchProgress) count(o outcome, err error) {
	p.Done++
	switch o {
	case outcomeCreated:
		p.Created++
	case outcomeExisting:
		p.Existing++
	case outcomeSkipped:
		p.Skipped++
	default:
		p.Failed++
		if p.FirstError == nil {
			p.FirstError = err
		}
	}
}
