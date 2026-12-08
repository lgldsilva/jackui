//go:build unix

package publicationbridge

import "syscall"

// noFollow makes opening a symbolic link fail instead of following it, and
// opening a FIFO return at once instead of waiting for a writer (the Stat
// that follows then refuses anything but a regular file).
const noFollow = syscall.O_NOFOLLOW | syscall.O_NONBLOCK
