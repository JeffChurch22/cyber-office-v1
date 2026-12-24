//go:build !unix

package acp

// openNoFollowNonBlock is a no-op on non-Unix platforms where O_NOFOLLOW and
// O_NONBLOCK are unavailable; Lstat and f.Stat checks still enforce regular files.
const openNoFollowNonBlock = 0
