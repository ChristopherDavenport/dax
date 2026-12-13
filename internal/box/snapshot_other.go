//go:build !unix

package box

// openNonblock is 0 where the system has no such open flag. The file is still
// checked as regular after it is open.
const openNonblock = 0
