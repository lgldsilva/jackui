package dbutil

// DownloadsQueueLockSQL takes, until the transaction ends, the lock of one
// user's download queue (argument: the user id). Whoever adds or deletes that
// user's downloads, or the user, takes it before any row: an add holds
// downloads and then needs the user's row, a deleted user the other way round.
const DownloadsQueueLockSQL = `SELECT pg_advisory_xact_lock(hashtextextended('downloads.queue', ?))`
