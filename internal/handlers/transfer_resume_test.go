package handlers

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/lgldsilva/jackui/internal/downloads"
)

// Moves to one name can start together (the pool runs them in parallel): only
// one may hold the destination until its move is over.
func Test_ClaimDestination_IsExclusiveUntilTheMoveEnds(t *testing.T) {
	dst := filepath.Join(t.TempDir(), "movie.mkv")
	claim := func() (func(), error) {
		return (&promoteOpts{}).claimDestination(&promotePlan{d: &downloads.Download{ID: 1}, dst: dst})
	}
	release, err := claim()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := claim(); !errors.Is(err, errPromoteDestBusy) {
		t.Errorf("second claim = %v, want %v", err, errPromoteDestBusy)
	}
	release()
	again, err := claim()
	if err != nil {
		t.Fatalf("claim after release = %v", err)
	}
	again()
}

// A started entry resumes over what it wrote itself, never over other content.
func Test_Resume_NeverOverwritesADifferentFile(t *testing.T) {
	m := newPendingMove(t) // read as started
	writeFile(t, m.src, []byte(ourContent))
	writeFile(t, m.dst, []byte(theirContent))
	m.resume(t, true)
	m.untouched(t)
}

// halfCopied is a directory move cut in the middle: one file already moved, one
// copied but not yet removed, one still to go.
func halfCopied(t *testing.T) pendingMove {
	t.Helper()
	m := newPendingMove(t)
	writeFile(t, filepath.Join(m.dst, "moved.txt"), []byte("moved"))
	writeFile(t, filepath.Join(m.dst, "copied.txt"), []byte("copied"))
	writeFile(t, filepath.Join(m.src, "copied.txt"), []byte("copied"))
	writeFile(t, filepath.Join(m.src, "pending.txt"), []byte("pending"))
	return m
}

func (m pendingMove) finished(t *testing.T) {
	t.Helper()
	for _, name := range []string{"moved.txt", "copied.txt", "pending.txt"} {
		if _, err := os.Stat(filepath.Join(m.dst, name)); err != nil {
			t.Errorf("%s did not reach the destination: %v", name, err)
		}
	}
	if _, err := os.Stat(m.src); !os.IsNotExist(err) {
		t.Errorf("the source is still there: %v", err)
	}
}

func Test_Resume_FinishesAHalfCopiedDirectory(t *testing.T) {
	m := halfCopied(t)
	m.resume(t, true)
	m.finished(t)
}

// A destination that is not there at a refused resume (an unmounted disk) must
// not cost the entry its right to finish once it is back.
func Test_RefusedResume_KeepsAHalfCopiedDirectoryResumable(t *testing.T) {
	m := halfCopied(t)
	away := m.dst + ".unmounted"
	if err := os.Rename(m.dst, away); err != nil {
		t.Fatal(err)
	}
	m.resume(t, false)
	if err := os.Rename(away, m.dst); err != nil {
		t.Fatal(err)
	}
	m.resume(t, true)
	m.finished(t)
}

func Test_Resume_RefusesADirectoryHoldingDifferentContent(t *testing.T) {
	m := halfCopied(t)
	writeFile(t, filepath.Join(m.dst, "pending.txt"), []byte("foreign"))
	m.resume(t, true)
	for path, want := range map[string]string{
		filepath.Join(m.src, "pending.txt"): "pending",
		filepath.Join(m.dst, "pending.txt"): "foreign",
		filepath.Join(m.src, "copied.txt"):  "copied",
	} {
		if got, err := os.ReadFile(path); err != nil || string(got) != want {
			t.Errorf("%s = %q (%v), want %q untouched", path, got, err, want)
		}
	}
}
