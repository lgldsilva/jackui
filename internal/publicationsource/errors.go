// Package publicationsource defines the torrent source classifications shared
// by producers and the observed-upload error boundary, without importing a
// producer (which itself implements the intent package's contracts).
package publicationsource

import "errors"

var (
	ErrAdmission        = errors.New("publication stream refused by admission checks")
	ErrClosed           = errors.New("publication stream is closed")
	ErrBusy             = errors.New("publication stream already has an active body")
	ErrStalled          = errors.New("torrent reader stalled")
	ErrReadFailed       = errors.New("reading the torrent source failed")
	ErrRebuildExhausted = errors.New("torrent client rebuild budget exhausted")
	ErrStorage          = errors.New("the source's local storage refused a write")

	ErrInvalid      = errors.New("invalid publication pieces stream argument")
	ErrStreamPolicy = errors.New("refused by the publicationstream envelope policy")
	ErrPiecesPolicy = errors.New("refused by the publicationpieces policy")
	ErrBinding      = errors.New("the source does not match the admitted document")
	ErrBudget       = errors.New("publication pieces memory budget exhausted")
)
