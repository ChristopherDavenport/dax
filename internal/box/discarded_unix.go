//go:build unix

package box

import (
	"io/fs"
	"syscall"
)

// isWhiteout reports whether fi is overlay's whiteout: a character device
// whose device number is 0, which overlay makes in an upper directory in place
// of a file it deletes from the lower one.
func isWhiteout(fi fs.FileInfo) bool {
	if fi.Mode()&fs.ModeCharDevice == 0 {
		return false
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	return ok && st.Rdev == 0
}
