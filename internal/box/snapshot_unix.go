//go:build unix

package box

import "syscall"

// openNonblock is the flag a snapshot opens a clone's file with, so that a
// FIFO the box made cannot block the open. The file is checked as regular
// after it is open.
const openNonblock = syscall.O_NONBLOCK
