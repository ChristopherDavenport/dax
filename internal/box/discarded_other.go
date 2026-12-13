//go:build !unix

package box

import "io/fs"

// isWhiteout reports false: overlay's whiteouts are a unix thing, so nothing
// on a system without them is one.
func isWhiteout(fi fs.FileInfo) bool { return false }
