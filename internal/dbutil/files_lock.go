package dbutil

// The two sides of the claim on downloaded files, held until the transaction
// ends. Whoever deletes a torrent's files holds the first from the last look at
// what uses them until they are gone; whoever records a new use (a download, a
// link to a file, a publication of one, a stored move) holds the second, so the
// use is either seen by the removal or finds the file already gone. Taken after
// the access policy and queue locks and before any row.
const (
	FilesRemovalLockSQL = `SELECT pg_advisory_xact_lock(hashtext('jackui.download_files'))`
	FilesUseLockSQL     = `SELECT pg_advisory_xact_lock_shared(hashtext('jackui.download_files'))`
)
