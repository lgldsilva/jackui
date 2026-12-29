package edgelibrary

import (
	"context"
	"log"
	"time"

	"github.com/lgldsilva/jackui/internal/config"
)

const (
	// publishEvery also catches a mount key that moved because the primary's
	// own mount was replaced.
	publishEvery   = time.Minute
	publishTimeout = 15 * time.Second
)

// Publisher is the primary's side: it keeps the published libraries equal to
// the configured mounts that carry a playback_library_id.
type Publisher struct {
	Store  *Store
	Mounts func() []config.ExternalMount
	// Key returns the folder-rule key of a mount.
	Key  func(mount string) (string, error)
	kick chan struct{}
}

// NewPublisher builds a publisher; Run starts it.
func NewPublisher(s *Store, mounts func() []config.ExternalMount, key func(string) (string, error)) *Publisher {
	return &Publisher{Store: s, Mounts: mounts, Key: key, kick: make(chan struct{}, 1)}
}

// Kick publishes soon, for a change that should not wait for the next tick.
// Safe on a nil Publisher.
func (p *Publisher) Kick() {
	if p == nil {
		return
	}
	select {
	case p.kick <- struct{}{}:
	default:
	}
}

// Run publishes until ctx ends.
func (p *Publisher) Run(ctx context.Context) {
	t := time.NewTicker(publishEvery)
	defer t.Stop()
	for {
		if err := p.Publish(ctx); err != nil && ctx.Err() == nil {
			log.Printf("Edge libraries: publish failed: %v", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		case <-p.kick:
		}
	}
}

// Publish writes the current set once.
func (p *Publisher) Publish(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, publishTimeout)
	defer cancel()
	var libs []Library
	for _, m := range p.Mounts() {
		if m.PlaybackLibraryID == "" {
			continue
		}
		libs = append(libs, Library{Name: m.Name, LibraryID: m.PlaybackLibraryID, Path: m.Path,
			AllowedUsers: m.AllowedUsers, Restricted: m.Restricted, UserSubpath: m.UserSubpath})
	}
	p.mountKeys(ctx, libs)
	return p.Store.Replace(ctx, libs)
}

// Probe independently, reserving a third of the deadline for Replace. The
// store keeps the last key of an unchanged mount when the probe times out.
func (p *Publisher) mountKeys(ctx context.Context, libs []Library) {
	type result struct {
		index int
		key   string
	}
	results := make(chan result, len(libs))
	deadline, _ := ctx.Deadline()
	timer := time.NewTimer(time.Until(deadline) * 2 / 3)
	defer timer.Stop()
	for i, lib := range libs {
		go func() {
			key, err := p.Key(lib.Name)
			if err != nil {
				key = ""
			}
			results <- result{i, key}
		}()
	}
	for range libs {
		select {
		case r := <-results:
			libs[r.index].MountKey = r.key
		case <-ctx.Done():
			return
		case <-timer.C:
			return
		}
	}
}
