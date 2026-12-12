package watchfolder

import (
	"bytes"
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"strings"
	"syscall"
	"unicode"

	"github.com/anacrolix/torrent/metainfo"

	"github.com/lgldsilva/jackui/internal/netguard"
	"github.com/lgldsilva/jackui/internal/torrentcap"
)

const (
	maxMagnetBytes = 8 << 10
	maxNameRunes   = 255
)

// Item is a parsed dropped file.
type Item struct {
	InfoHash  string // lowercase hex (v1)
	Name      string
	TotalSize int64 // 0 when unknown (.magnet)
	FileCount int   // 0 when unknown (.magnet)
	// Magnet is what a download row stores: infohash, name and the trackers
	// on public hosts (no peer hints, no LAN addresses).
	Magnet string
	Meta   *metainfo.MetaInfo // nil for a .magnet
	// DocSize is the .torrent's size in bytes (0 for a .magnet).
	DocSize int64
}

// readItem opens rel (never through a symlink, regular files only) and
// parses it. Malformed content is an itemError; a busy large-parse gate
// (torrentcap.ErrBusy) or an I/O error is returned as is (retried later).
func readItem(ctx context.Context, root *os.Root, rel string, allowed func(context.Context, string) bool) (Item, error) {
	isMagnet := strings.EqualFold(extOf(rel), ".magnet")
	bad := ReasonInvalidTorrent
	if isMagnet {
		bad = ReasonInvalidMagnet
	}
	// os.Root resolves a symlink that stays inside the root even with
	// O_NOFOLLOW: Lstat first, then prove the opened file is that entry.
	li, err := root.Lstat(rel)
	if err != nil {
		return Item{}, err
	}
	if !li.Mode().IsRegular() {
		return Item{}, fail(bad) // a symlink or a special file: never read
	}
	f, err := root.OpenFile(rel, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	switch {
	case errors.Is(err, syscall.ELOOP):
		return Item{}, fail(bad)
	case errors.Is(err, fs.ErrPermission):
		// Permanent until someone fixes the file: fail it, never retry forever.
		return Item{}, fail(ReasonUnreadable)
	case err != nil:
		return Item{}, err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return Item{}, err
	}
	if !fi.Mode().IsRegular() || !os.SameFile(li, fi) {
		return Item{}, fail(bad)
	}
	if isMagnet {
		return readMagnet(ctx, f, allowed)
	}
	return readTorrent(ctx, f, allowed)
}

func readTorrent(ctx context.Context, r io.Reader, allowed func(context.Context, string) bool) (Item, error) {
	data, err := torrentcap.ReadAll(r)
	if errors.Is(err, torrentcap.ErrTooLarge) {
		return Item{}, fail(ReasonTooLarge)
	}
	if err != nil {
		return Item{}, err
	}
	mi, err := torrentcap.Parse(ctx, data)
	if errors.Is(err, torrentcap.ErrBusy) || ctx.Err() != nil {
		return Item{}, torrentcap.ErrBusy
	}
	if err != nil || len(mi.InfoBytes) == 0 {
		return Item{}, fail(ReasonInvalidTorrent)
	}
	info, err := mi.UnmarshalInfo()
	if err != nil {
		return Item{}, fail(ReasonInvalidTorrent)
	}
	hash := mi.HashInfoBytes()
	it := Item{InfoHash: hash.HexString(), Name: cleanName(info.BestName(), hash.HexString()), TotalSize: info.TotalLength(),
		FileCount: max(len(info.Files), 1), Meta: mi, DocSize: int64(len(data))}
	var trackers []string
	for _, tier := range mi.UpvertedAnnounceList() {
		trackers = append(trackers, tier...)
	}
	it.Magnet = sanitizedMagnet(ctx, hash, it.Name, trackers, allowed)
	return it, nil
}

func readMagnet(ctx context.Context, r io.Reader, allowed func(context.Context, string) bool) (Item, error) {
	data, err := io.ReadAll(io.LimitReader(r, maxMagnetBytes+1))
	if err != nil {
		return Item{}, err
	}
	if len(data) > maxMagnetBytes {
		return Item{}, fail(ReasonInvalidMagnet)
	}
	data = bytes.TrimPrefix(data, []byte("\ufeff"))
	var lines []string
	for _, l := range strings.Split(string(data), "\n") {
		if l = strings.TrimSpace(l); l != "" {
			lines = append(lines, l)
		}
	}
	if len(lines) != 1 || !strings.HasPrefix(strings.ToLower(lines[0]), "magnet:") {
		return Item{}, fail(ReasonInvalidMagnet)
	}
	m, err := metainfo.ParseMagnetUri(lines[0])
	if err != nil || m.InfoHash.IsZero() {
		return Item{}, fail(ReasonInvalidMagnet)
	}
	hex := m.InfoHash.HexString()
	it := Item{InfoHash: hex, Name: cleanName(m.DisplayName, hex)}
	it.Magnet = sanitizedMagnet(ctx, m.InfoHash, it.Name, m.Trackers, allowed)
	return it, nil
}

// sanitizedMagnet keeps the infohash, the name and the first trackers
// (netguard.MaxCheckedURLs) that allowed accepts; peer hints and every other
// parameter are dropped.
func sanitizedMagnet(ctx context.Context, h metainfo.Hash, name string, trackers []string, allowed func(context.Context, string) bool) string {
	seen := map[string]bool{}
	var uniq []string
	for _, t := range trackers {
		if t != "" && !seen[t] {
			seen[t] = true
			uniq = append(uniq, t)
		}
	}
	m := metainfo.Magnet{InfoHash: h, DisplayName: name, Trackers: netguard.PublicURLs(ctx, uniq, allowed)}
	// Bounded (the ledger column allows 16384): drop trackers until it fits.
	for len(m.String()) > maxMagnetBytes && len(m.Trackers) > 0 {
		m.Trackers = m.Trackers[:len(m.Trackers)-1]
	}
	return m.String()
}

// cleanName is a display name without control characters, bounded; the
// infohash when nothing is left.
func cleanName(name, fallback string) string {
	name = strings.TrimSpace(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, strings.ToValidUTF8(name, "")))
	if r := []rune(name); len(r) > maxNameRunes {
		name = string(r[:maxNameRunes])
	}
	if name == "" {
		return fallback
	}
	return name
}

func extOf(name string) string {
	if i := strings.LastIndexByte(name, '.'); i >= 0 && !strings.ContainsRune(name[i:], '/') {
		return name[i:]
	}
	return ""
}
