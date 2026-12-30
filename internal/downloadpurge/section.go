package downloadpurge

import (
	"context"
	"errors"
	"slices"
	"sync"
	"sync/atomic"
	"time"
)

// removing keeps RemoveCopy and the removals of files apart: a removal takes its
// rows first, and until its files are gone nothing tells that they are going, so
// RemoveCopy could trust one of them as the copy that stays. Removals share it.
var removing sync.RWMutex

// copying is a turn for the last step of RemoveCopy. A step stuck on a dead disk
// keeps it, not removing: it may still delete its file when the disk is back, so no
// other cleanup may count on that file.
var copying = make(chan struct{}, 1)

// copyLimit is how long that step may keep the removals of files waiting, whatever
// the disks, the database or the torrent client take.
var copyLimit = 3 * time.Second

// HoldCopies tells RemoveCopy that rows are about to go and their files after them; end
// when the last file is gone. RemoveOwned does it on its own.
func HoldCopies() (end func()) {
	removing.RLock()
	return removing.RUnlock
}

// held is what a step keeps others from doing. Whoever waits for the step can let it
// all go while the step is stuck: what it takes after that is let go at once.
type held struct {
	mu       sync.Mutex
	over     bool
	releases []func()
}

func (h *held) add(release func()) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.over {
		release()
		return false
	}
	h.releases = append(h.releases, release)
	return true
}

func (h *held) letGo() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.over = true
	for _, release := range slices.Backward(h.releases) {
		release()
	}
	h.releases = nil
}

// section is what a step knows of its limits.
type section struct {
	held  held
	ctx   context.Context // ends with the time the step has
	state atomic.Int32
	late  func() // runs when a committed step ends well after all, nobody waiting; may be nil
}

const (
	sectionOpen int32 = iota
	sectionCommitted
	sectionOver // too long: the step changes nothing any more, or ended
	sectionLeft // too long, after commit
)

// commit is asked right before the one change that cannot be undone: an error means
// the step took too long and must change nothing.
func (s *section) commit() error {
	if !s.state.CompareAndSwap(sectionOpen, sectionCommitted) {
		return errTooLong
	}
	return nil
}

// alone runs step while no file of a download is being removed, for copyLimit at
// most: then errTooLong, and the removals go on even if step never ends. A step that
// committed just before gets as long again to end, and after that nobody knows what
// becomes of it: ErrUnsettled.
func alone(step func(s *section) error) error {
	select {
	case copying <- struct{}{}:
	case <-time.After(copyLimit):
		return errRemoving
	}
	if !removing.TryLock() {
		<-copying
		return errRemoving
	}
	letRemove := sync.OnceFunc(removing.Unlock)
	ctx, cancel := context.WithTimeout(context.Background(), copyLimit)
	s, done := &section{ctx: ctx}, make(chan error, 1)
	go func() {
		defer func() { <-copying }()
		defer cancel()
		err := step(s)
		if err != nil && ctx.Err() != nil {
			err = errors.Join(errTooLong, err) // whatever the end of ctx made fail
		}
		letRemove()
		s.held.letGo()
		done <- err
		if !s.state.CompareAndSwap(sectionCommitted, sectionOver) && s.state.Load() == sectionLeft && err == nil && s.late != nil {
			s.late()
		}
	}()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
	}
	why := errTooLong
	if !s.state.CompareAndSwap(sectionOpen, sectionOver) {
		select {
		case err := <-done:
			return err
		case <-time.After(copyLimit):
		}
		if !s.state.CompareAndSwap(sectionCommitted, sectionLeft) {
			return <-done
		}
		why = ErrUnsettled
	}
	letRemove() // first: the others may wait for the database
	s.held.letGo()
	return why
}
