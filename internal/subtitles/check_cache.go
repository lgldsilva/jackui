package subtitles

import (
	"crypto/sha256"
	"io"
	"os"
	"sync"
)

func (a *AutoFetcher) downloadChecked(key fetchKey, pick *Subtitle, video string) (string, error) {
	vtt, err := a.client.Download(pick.ID)
	if err != nil {
		return "", err
	}
	// Decide after the download, so a concurrent public play or poll wins.
	a.mu.Lock()
	job := a.inflight[key]
	if job.private {
		job.committing = make(chan struct{})
		a.inflight[key] = job
	}
	a.mu.Unlock()
	if job.private {
		return "", nil
	}
	target := CheckTarget{Video: video, Language: pick.Language, FileName: pick.FileName, Release: pick.Release, Season: pick.Season, Episode: pick.Episode, Forced: pick.Forced}
	return Check(vtt, target).rejection(), nil
}

// A cache miss must never fall through to Download.
func (c *Client) CachedText(id string) []byte {
	file := c.cachePath(id)
	if file == "" {
		return nil
	}
	f, err := os.Open(file)
	if err != nil {
		return nil
	}
	defer f.Close()
	stat, err := f.Stat()
	if err != nil || !stat.Mode().IsRegular() || stat.Size() <= 0 || stat.Size() > MaxCheckBytes {
		return nil
	}
	text := make([]byte, stat.Size())
	if _, err := io.ReadFull(f, text); err != nil {
		return nil
	}
	return text
}

type evidence struct {
	ev  cueEvidence
	end float64
}

type evidenceKey struct {
	text, video [32]byte
}

type CheckCache struct {
	mu      sync.Mutex
	entries map[evidenceKey]evidence
}

// Only cache text evidence: metadata and duration can change after loading.
func (c *CheckCache) Check(text []byte, target CheckTarget) Verdict {
	if len(text) == 0 || len(text) > MaxCheckBytes {
		return Verdict{unknown, unknown}
	}
	key := evidenceKey{sha256.Sum256(text), sha256.Sum256([]byte(target.Video))}
	c.mu.Lock()
	cached, ok := c.entries[key]
	c.mu.Unlock()
	if !ok {
		cached.ev, cached.end = readCues(text)
		c.mu.Lock()
		if c.entries == nil || len(c.entries) >= 256 {
			c.entries = make(map[evidenceKey]evidence)
		}
		c.entries[key] = cached
		c.mu.Unlock()
	}
	return Verdict{cached.ev.compareTarget(target), target.videoSignal(cached.end)}
}
