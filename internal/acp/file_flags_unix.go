//go:build unix

package acp

import "syscall"

// openNoFollowNonBlock prevents blocking on FIFOs and rejects leaf symlinks on open.
const openNoFollowNonBlock = syscall.O_NOFOLLOW | syscall.O_NONBLOCK
