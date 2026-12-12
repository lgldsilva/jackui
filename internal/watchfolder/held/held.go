// Package held holds the watch folder's held-item contract shared with the
// HTTP layer (kept apart so handlers need not import the scanner).
package held

import (
	"errors"
	"time"
)

// Why a held item waits (watch_folder_items.hold).
const (
	Paused = "paused"
	Review = "review"
)

// ErrNotFound: no held item with that id belongs to the caller (or it is no
// longer held).
var ErrNotFound = errors.New("watchfolder: held item not found")

// Item is a held (or started) Drive drop as the Downloads page shows it:
// names and numbers only, never the magnet.
type Item struct {
	ID        int64     `json:"id"`
	Name      string    `json:"name"`
	Alias     string    `json:"alias"`
	Subdir    string    `json:"subdir"`
	Size      int64     `json:"size"`
	Files     int       `json:"files"`
	Hold      string    `json:"hold"`
	Seed      bool      `json:"seed"`
	Starting  bool      `json:"starting"`
	CreatedAt time.Time `json:"createdAt"`
}
