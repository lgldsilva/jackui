package edgelibrary

import (
	"context"
	"errors"
	"log"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"time"

	"github.com/lgldsilva/jackui/internal/boundedfs"
	"github.com/lgldsilva/jackui/internal/config"
	"github.com/lgldsilva/jackui/internal/mountcheck"
)

const (
	refreshEvery   = 5 * time.Second
	refreshTimeout = 4 * time.Second
	// staleAfter closes the libraries when the audience could not be read (from
	// the primary's database nor from the replica) for this long.
	staleAfter    = time.Minute
	defaultFSType = "fuse.rclone"
	probeTimeout  = 3 * time.Second
)

// ErrUnavailable: the mount belongs to this node but cannot be served now.
var ErrUnavailable = errors.New("edge library unavailable")

// State is what the edge does with requests for a mount.
type State int

const (
	Relayed     State = iota // not this node's: the primary serves it
	Unavailable              // this node's, but not servable: never relayed
	Ready
)

// MountSetter receives the mounts the node may serve (local.Browser).
type MountSetter interface {
	SetMounts([]config.ExternalMount)
}

// Lister reads the published libraries (Store).
type Lister interface {
	List(context.Context) ([]Library, error)
}

// NodeConfig is what a Node works with.
type NodeConfig struct {
	Published Lister
	Mounts    []config.ExternalMount // this node's config file
	Browser   MountSetter
	// Verify checks one mount point; nil reads /proc/self/mountinfo.
	Verify func(mountcheck.Expectation) (mountcheck.Mount, error)
	// Stat must return within a bounded time; nil uses boundedfs. A dead FUSE
	// daemon leaves its mount listed, and only an access to it tells.
	Stat boundedfs.StatFunc
}

type entry struct {
	mount config.ExternalMount // audience as published by the primary
	key   string
	ready bool
}

// Node is the edge's side: the libraries of its config file, with the
// audience the primary published.
type Node struct {
	cfg NodeConfig
	now func() time.Time

	mu      sync.RWMutex
	entries map[string]entry
	okAt    time.Time
	applied []config.ExternalMount
}

// NewNode reads nothing yet: every library is Unavailable until Refresh.
func NewNode(cfg NodeConfig) *Node {
	if cfg.Verify == nil {
		cfg.Verify = mountcheck.VerifyProcMount
	}
	if cfg.Stat == nil {
		cfg.Stat = boundedfs.New(probeTimeout).Stat
	}
	n := &Node{cfg: cfg, now: time.Now}
	n.entries = n.merge(nil)
	cfg.Browser.SetMounts(nil)
	if len(n.entries) == 0 {
		log.Printf("WARNING: JACKUI_EDGE_LOCAL_PLAYBACK is on but no mount has a playback_library_id: every local file is relayed to the primary")
	}
	return n
}

// Run refreshes until ctx ends.
func (n *Node) Run(ctx context.Context) {
	t := time.NewTicker(refreshEvery)
	defer t.Stop()
	for {
		if err := n.Refresh(ctx); err != nil && ctx.Err() == nil {
			log.Printf("Edge libraries: refresh failed: %v", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// Refresh reads the published audience and applies it.
func (n *Node) Refresh(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, refreshTimeout)
	defer cancel()
	libs, err := n.cfg.Published.List(ctx)
	if err != nil {
		return err
	}
	entries := n.merge(libs)
	var serve []config.ExternalMount
	for _, m := range n.cfg.Mounts {
		if e := entries[m.Name]; e.ready {
			serve = append(serve, e.mount)
		}
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	for name, e := range entries {
		if old := n.entries[name]; old.ready != e.ready {
			log.Printf("Edge library %q: servable=%v", name, e.ready)
		}
	}
	n.entries, n.okAt = entries, n.now()
	if !reflect.DeepEqual(serve, n.applied) {
		n.cfg.Browser.SetMounts(serve)
		n.applied = serve
	}
	return nil
}

// merge pairs this node's libraries with the published ones. A library is
// ready only when name, id and path all match, its folder-rule key is known
// and its mount can be checked.
func (n *Node) merge(libs []Library) map[string]entry {
	published := make(map[string]Library, len(libs))
	for _, l := range libs {
		published[l.Name] = l
	}
	count := make(map[string]int, len(n.cfg.Mounts))
	for _, m := range n.cfg.Mounts {
		count[m.Name]++
	}
	out := map[string]entry{}
	for _, m := range n.cfg.Mounts {
		if m.PlaybackLibraryID == "" {
			continue
		}
		l, ok := published[m.Name]
		e := entry{key: l.MountKey, ready: ok && l.MountKey != "" && count[m.Name] == 1 && len(m.PlaybackPoints) > 0 &&
			l.LibraryID == m.PlaybackLibraryID && filepath.Clean(l.Path) == filepath.Clean(m.Path)}
		m.AllowedUsers, m.Restricted, m.UserSubpath = l.AllowedUsers, l.Restricted, l.UserSubpath
		e.mount = m
		out[m.Name] = e
	}
	return out
}

func (n *Node) entry(name string) (entry, State) {
	n.mu.RLock()
	defer n.mu.RUnlock()
	e, ok := n.entries[name]
	switch {
	case !ok:
		return entry{}, Relayed
	case !e.ready || n.now().Sub(n.okAt) > staleAfter:
		return e, Unavailable
	}
	return e, Ready
}

// State says who answers for a mount.
func (n *Node) State(name string) State {
	_, s := n.entry(name)
	return s
}

// MountKey is the primary's folder-rule key for a mount this node serves.
func (n *Node) MountKey(name string) (string, bool) {
	e, s := n.entry(name)
	return e.key, s == Ready
}

// Check proves that rel, inside a Ready mount, lies on the expected read-only
// filesystem. Without it a missing mount would read as an empty folder.
func (n *Node) Check(name, username, rel string) error {
	e, s := n.entry(name)
	if s != Ready {
		return ErrUnavailable
	}
	target := e.mount.Path
	if e.mount.UserSubpath {
		target = filepath.Join(target, filepath.Clean("/"+username))
	}
	target = filepath.Join(target, filepath.Clean("/"+rel))
	relevant := 0
	for _, p := range e.mount.PlaybackPoints {
		if !within(p.Path, target) && !within(target, p.Path) {
			continue
		}
		relevant++
		fs := p.FSType
		if fs == "" {
			fs = defaultFSType
		}
		if _, err := n.cfg.Verify(mountcheck.Expectation{Point: p.Path, FSType: fs, Source: p.Source, Root: "/"}); err != nil {
			return errors.Join(ErrUnavailable, err)
		}
		if _, err := n.cfg.Stat(p.Path); err != nil {
			return errors.Join(ErrUnavailable, err)
		}
	}
	if relevant == 0 {
		return ErrUnavailable
	}
	return nil
}

// within reports whether p is root or lies below it.
func within(root, p string) bool {
	return p == root || strings.HasPrefix(p, strings.TrimSuffix(root, "/")+"/")
}
