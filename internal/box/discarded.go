package box

// This file lists what a clone box wrote outside every repository. Those
// writes go to the outside overlay's upper directory, which finish discards
// with the overlay. Discarded reads that directory against the project it
// was made over, so the session can say what was lost.

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

// Discarded lists what the overlay with upper directory upper, over the
// directory lower, would discard: each entry of upper that lower does not
// have as it is, relative to upper, in lexical order. A directory that lower
// has as a directory too is walked into and reported for nothing in it; any
// other directory is reported once, with a trailing "/", and not walked. A
// whiteout, the overlay's mark for a file it deletes, is reported with
// " (deleted)". Anything else, a file or a symbolic link, is reported as it
// is. lower is never followed through a link. total counts every report and
// paths holds the first max of them. A missing upper has nothing to discard.
func Discarded(upper, lower string, max int) (paths []string, total int, err error) {
	fi, err := os.Lstat(upper)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, 0, nil
	}
	if err != nil {
		return nil, 0, err
	}
	if !fi.IsDir() {
		return nil, 0, fmt.Errorf("%s is not a directory", upper)
	}
	report := func(p string) {
		total++
		if len(paths) < max {
			paths = append(paths, p)
		}
	}
	err = filepath.WalkDir(upper, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if p == upper {
			return nil
		}
		rel, err := filepath.Rel(upper, p)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		info, err := d.Info()
		if err != nil {
			return err
		}
		switch {
		case isWhiteout(info):
			report(rel + " (deleted)")
		case info.IsDir():
			// Lstat, so a link in lower is not a directory to walk into.
			if lfi, err := os.Lstat(filepath.Join(lower, rel)); err == nil && lfi.IsDir() {
				return nil
			}
			report(rel + "/")
			return fs.SkipDir
		default:
			report(rel)
		}
		return nil
	})
	return paths, total, err
}
