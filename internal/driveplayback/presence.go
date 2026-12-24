package driveplayback

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"sync"
	"syscall"
	"time"

	"github.com/lgldsilva/jackui/internal/downloads"
)

type sight int

const (
	found   sight = iota
	absent        // the disk answered that there is no such file
	unknown       // the disk did not answer
)

const (
	presenceFor = 5 * time.Second
	presenceMax = 4096
)

type seen struct {
	is sight
	at time.Time
}

// presence is a bounded look at the disk, kept for a few seconds: a player asks
// about the same file with every range.
type presence struct {
	stat func(string) (os.FileInfo, error)
	now  func() time.Time
	mu   sync.Mutex
	seen map[string]seen
}

func newPresence(stat func(string) (os.FileInfo, error)) *presence {
	return &presence{stat: stat, now: time.Now, seen: map[string]seen{}}
}

func (p *presence) of(path string) sight {
	p.mu.Lock()
	s, ok := p.seen[path]
	p.mu.Unlock()
	if ok && p.now().Sub(s.at) < presenceFor {
		return s.is
	}
	is := unknown
	switch _, err := p.stat(path); {
	case err == nil:
		is = found
	case errors.Is(err, fs.ErrNotExist), errors.Is(err, syscall.ENOTDIR):
		is = absent
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.seen) >= presenceMax {
		clear(p.seen)
	}
	p.seen[path] = seen{is, p.now()}
	return is
}

// fileOnDisk: the user's own copy of the file is where the download left it.
// Only a confirmed absence counts against it.
func (g *Guard) fileOnDisk(ctx context.Context, q question, own []row) (bool, error) {
	t := q.target
	files, err := g.Downloads.OwnFile(ctx, q.user, t.hash.HexString(), t.file, func() string { return g.Streamer.FileRelPath(t.hash, t.file) })
	if err != nil {
		return false, err
	}
	candidates := make([]string, 0, len(own)+len(files.Paths))
	for _, r := range own {
		if r.file != downloads.FileIndexWholeTorrent {
			candidates = append(candidates, r.path)
			continue
		}
		inside := false
		for _, p := range files.Paths {
			if within(r.path, p) {
				inside = true
				candidates = append(candidates, p)
			}
		}
		if !inside {
			candidates = append(candidates, r.path) // the torrent's file list is unknown here
		}
	}
	for _, p := range candidates {
		if g.presence.of(p) != absent {
			return true, nil
		}
	}
	return false, nil
}

// maxOwnLooks bounds the stats spent on the picture of a torrent.
const maxOwnLooks = 20

func (g *Guard) anyOnDisk(own []row) bool {
	for i, r := range own {
		if i == maxOwnLooks {
			break
		}
		if g.presence.of(r.path) != absent {
			return true
		}
	}
	return false
}
