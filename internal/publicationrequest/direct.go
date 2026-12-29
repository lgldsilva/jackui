package publicationrequest

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/anacrolix/torrent/metainfo"

	"github.com/lgldsilva/jackui/internal/netguard"
	"github.com/lgldsilva/jackui/internal/publicationintent"
)

// MetainfoResolver fetches a torrent's metainfo (from its cache, peers or
// DHT) into the node's metainfo cache WITHOUT requesting any content
// (streamer.Streamer.ResolveMetainfo).
type MetainfoResolver interface {
	ResolveMetainfo(ctx context.Context, magnet string) (metainfo.Hash, error)
}

// swarmSourcePrefix marks an intent whose bytes the node fetches from the
// swarm straight into the upload: nothing is downloaded first.
const swarmSourcePrefix = "swarm/"

const resolveTimeout = 90 * time.Second

// IsSwarmSource reports whether an intent's source path names a swarm
// source (PublishDirect) rather than a completed download.
func IsSwarmSource(sourcePath string) bool { return strings.HasPrefix(sourcePath, swarmSourcePrefix) }

// LocalSource reads the source path of an intent served from a completed
// download: the torrent and the file in it. ok is false for anything else.
func LocalSource(sourcePath string) (infoHash string, fileIndex int, ok bool) {
	rest, found := strings.CutPrefix(sourcePath, localSourcePrefix)
	hash, index, cut := strings.Cut(rest, "/")
	n, err := strconv.Atoi(index)
	if !found || !cut || len(hash) != 40 || err != nil || n < 0 {
		return "", 0, false
	}
	return hash, n, true
}

// DirectRequest names one file of a torrent by infohash, magnet or both
// (they must agree).
type DirectRequest struct {
	Magnet    string
	InfoHash  string
	FileIndex int
	Account   string
	Logical   string
	// TargetNode is the node that runs the publication; "" lets this node
	// run it (automatic). Another node fetches the metainfo itself, from
	// the DHT, and never gets a private torrent (see place).
	TargetNode string
}

// PublishDirect creates (or returns) the intent publishing one file of a
// torrent this node need not have downloaded: its bytes will come from the
// swarm through the publication's bounded cache.
func (s *Service) PublishDirect(ctx context.Context, userID int64, r DirectRequest) (publicationintent.Intent, error) {
	if s.cfg.Resolver == nil {
		return publicationintent.Intent{}, ErrUnsupported
	}
	if ctx == nil || userID <= 0 || r.FileIndex < 0 || strings.TrimSpace(r.Account) == "" || strings.TrimSpace(r.Logical) == "" {
		return publicationintent.Intent{}, ErrInvalid
	}
	hash, magnet, err := directTarget(r)
	if err != nil {
		return publicationintent.Intent{}, err
	}
	at, err := s.place(ctx, r.TargetNode)
	if err != nil {
		return publicationintent.Intent{}, err
	}
	bind := publicationintent.Authorization{PrincipalID: userID, DestinationID: r.Logical, AccountID: r.Account}
	if err := s.cfg.Authorizer.Authorize(ctx, bind); err != nil {
		return publicationintent.Intent{}, fmt.Errorf("%w: %w", ErrNotAllowed, err)
	}
	folder, err := s.userFolder(ctx, userID, r.Account, r.Logical)
	if err != nil {
		return publicationintent.Intent{}, err
	}
	magnet = s.resolvableMagnet(ctx, hash, magnet)
	// Another node's own policy is unknown here, so a private torrent is
	// never handed to it: its tracker passkey would be announced from there.
	t, err := s.directFile(ctx, hash, magnet, fileWanted{index: r.FileIndex, folder: folder, refusePrivate: s.cfg.RefusePrivate || at.remote})
	if err != nil {
		return publicationintent.Intent{}, err
	}
	in, err := buildIntent(at.node, userID, r.Account, r.Logical, t)
	if err != nil {
		return publicationintent.Intent{}, err
	}
	in.TargetNodeID = at.targetOf()
	if err := s.share(ctx, at, t); err != nil {
		return publicationintent.Intent{}, err
	}
	created, err := s.cfg.Intents.Create(ctx, in)
	if errors.Is(err, publicationintent.ErrConflict) {
		created, err = s.existingDirect(ctx, userID, in.ID, at)
	}
	if err == nil {
		err = s.rememberTrackers(ctx, userID, hash, r.Magnet)
	}
	return created, folderRefused(err)
}

// directTarget validates the request's torrent identity and returns the
// infohash and the magnet to resolve it with.
func directTarget(r DirectRequest) (metainfo.Hash, string, error) {
	var hash metainfo.Hash
	if r.InfoHash != "" {
		if err := hash.FromHexString(strings.ToLower(strings.TrimSpace(r.InfoHash))); err != nil {
			return metainfo.Hash{}, "", ErrInvalid
		}
	}
	if r.Magnet == "" {
		if r.InfoHash == "" {
			return metainfo.Hash{}, "", ErrInvalid
		}
		return hash, "magnet:?xt=urn:btih:" + hash.HexString(), nil
	}
	m, err := metainfo.ParseMagnetUri(r.Magnet)
	if err != nil || (r.InfoHash != "" && m.InfoHash != hash) {
		return metainfo.Hash{}, "", ErrInvalid
	}
	return m.InfoHash, r.Magnet, nil
}

// resolvableMagnet is the magnet the node's client may resolve: the
// infohash plus the request's trackers on public addresses. Peer hints
// (x.pe) and anything else are dropped — the main client would dial them —
// and a node refusing private torrents keeps no tracker at all, so a private
// tracker's passkey URL is never announced from it.
func (s *Service) resolvableMagnet(ctx context.Context, hash metainfo.Hash, magnet string) string {
	out := "magnet:?xt=urn:btih:" + hash.HexString()
	if s.cfg.RefusePrivate {
		return out
	}
	m, err := metainfo.ParseMagnetUri(magnet)
	if err != nil {
		return out
	}
	for _, tr := range netguard.PublicURLs(ctx, distinct(m.Trackers), s.cfg.TrackerAllowed) {
		out += "&tr=" + url.QueryEscape(tr)
	}
	return out
}

// fileWanted is one file of a torrent and the user's folder it goes into ("" at
// a common destination).
type fileWanted struct {
	index         int
	folder        string
	refusePrivate bool
}

// directFile reads (fetching it first when needed) the torrent's metainfo
// and returns the requested file as a swarm target.
func (s *Service) directFile(ctx context.Context, hash metainfo.Hash, magnet string, w fileWanted) (target, error) {
	doc, err := s.metainfoFor(ctx, hash, magnet)
	if err != nil {
		return target{}, err
	}
	info, err := parseInfo(doc)
	if err != nil {
		return target{}, ErrSource
	}
	if w.refusePrivate && info.Private != nil && *info.Private {
		return target{}, ErrPrivate
	}
	size, name, ok := fileOf(info, w.index)
	if !ok {
		return target{}, ErrNotReady
	}
	return target{hash: hash, doc: doc, index: w.index, size: size, name: name, dir: packDirUnder(w.folder, info, hash, w.index), prefix: swarmSourcePrefix}, nil
}

// metainfoFor returns the cached metainfo, resolving the magnet first when
// the node does not hold it yet.
func (s *Service) metainfoFor(ctx context.Context, hash metainfo.Hash, magnet string) ([]byte, error) {
	if doc, err := s.cfg.Metainfo.Metainfo(ctx, hash); err == nil {
		return doc, nil
	}
	rctx, cancel := context.WithTimeout(ctx, resolveTimeout)
	got, err := s.cfg.Resolver.ResolveMetainfo(rctx, magnet)
	cancel()
	if err != nil || got != hash {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, ErrUnavailable
	}
	doc, err := s.cfg.Metainfo.Metainfo(ctx, hash)
	if err != nil {
		return nil, ErrUnavailable
	}
	return doc, nil
}

// fileOf returns the length and display name of file index (a single-file
// torrent is file 0).
func fileOf(info *metainfo.Info, index int) (int64, string, bool) {
	if len(info.Files) == 0 {
		if index != 0 {
			return 0, "", false
		}
		return info.Length, cleanDisplayName(info.BestName()), true
	}
	if index < 0 || index >= len(info.Files) {
		return 0, "", false
	}
	f := info.Files[index]
	path := f.BestPath()
	name := ""
	if len(path) > 0 {
		name = cleanDisplayName(path[len(path)-1])
	}
	return f.Length, name, true
}

// packDir is the Drive folder path a multi-file torrent's file publishes
// into (#356): "<torrent name> [<infohash prefix>]", then the file's
// directories, so the pack keeps its layout and seeds back from
// <seed_path>/<packDir>/<name>. The infohash prefix keeps two different
// torrents sharing a name out of one folder (a mount shows only one of two
// same-named files). Every component is cleaned like a display name ("_"
// when nothing usable is left); a path over the schema bound keeps the
// torrent folder plus a digest of the directories, so files stay apart. A
// single-file torrent publishes into the destination itself ("").
func packDir(info *metainfo.Info, hash metainfo.Hash, index int) string {
	return packDirUnder("", info, hash, index)
}

// packFolderName is the pack's top folder: its cleaned name, cut so the
// infohash suffix always fits one component.
func packFolderName(name string, hash metainfo.Hash) string {
	return RemoteNames(name)[0] + " [" + hash.HexString()[:8] + "]"
}

// RemoteNames are the names name takes on Drive: as a pack's top folder (without
// its infohash suffix) and as a file ("" when nothing usable is left).
func RemoteNames(name string) [2]string {
	top := []rune(folderComponent(name))
	if limit := publicationintent.MaxDisplayName - len(" [01234567]"); len(top) > limit {
		top = []rune(strings.TrimSpace(string(top[:limit])))
	}
	return [2]string{string(top), cleanDisplayName(name)}
}

// folderComponent cleans one folder name. A backslash also becomes "_": the
// seed side refuses it in mount paths (seedFile), so a folder carrying one
// could never seed back.
func folderComponent(name string) string {
	if c := cleanDisplayName(strings.ReplaceAll(name, "\\", "_")); c != "" {
		return c
	}
	return "_"
}

// cleanDisplayName turns a torrent's file name into one usable object name,
// or "" when nothing usable is left (the provider then keeps its default).
func cleanDisplayName(name string) string {
	name = strings.ToValidUTF8(name, "")
	name = strings.Map(func(r rune) rune {
		switch {
		case unicode.IsControl(r):
			return -1
		case r == '/':
			return '_'
		}
		return r
	}, name)
	name = strings.TrimSpace(name)
	if utf8.RuneCountInString(name) > publicationintent.MaxDisplayName {
		name = strings.TrimSpace(string([]rune(name)[:publicationintent.MaxDisplayName]))
	}
	if !publicationintent.ValidDisplayName(name) {
		return ""
	}
	return name
}

// distinct is ss without repeats, in first-seen order.
func distinct(ss []string) []string {
	seen := make(map[string]struct{}, len(ss))
	out := ss[:0:0]
	for _, v := range ss {
		if _, dup := seen[v]; !dup {
			seen[v] = struct{}{}
			out = append(out, v)
		}
	}
	return out
}

// Keep only the owner's supplied domains. Resolved metainfo can be shared
// between users and must not be used to infer who owns a private tracker.
func (s *Service) rememberTrackers(ctx context.Context, owner int64, hash metainfo.Hash, magnet string) error {
	if store, ok := s.cfg.Intents.(interface {
		RememberTrackers(context.Context, int64, string, string) error
	}); ok {
		return store.RememberTrackers(ctx, owner, hash.HexString(), magnet)
	}
	return nil
}
