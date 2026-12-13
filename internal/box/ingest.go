package box

// This file is what an ingest container runs: it copies each staging cache
// into the box's cache of the same name, keeping what the cache holds except
// the paths its replace patterns name. The daemon writes the caches as JSON,
// and `dax box ingest` reads them. Nothing here follows a link in the staging
// directory or under the cache: a link in either is copied as a link, or
// refused when it stands where a directory must be.

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
)

// IngestCache is one staging cache and the box's cache it copies into.
type IngestCache struct {
	From    string   `json:"from"`    // the staging directory of the cache, absolute in the container
	To      string   `json:"to"`      // the cache's path in the container (its At)
	Replace []string `json:"replace"` // patterns relative to the cache; path.Match per path element, "**" matching any number of elements
}

// IngestPlan is what the ingest container reads: the caches to copy, written by the daemon as JSON.
type IngestPlan struct {
	Caches []IngestCache `json:"caches"`
}

// IngestResult counts what an ingest did: Copied are the files and links that
// were new in the cache, Kept are the existing files left as they were, and
// Replaced are the existing files a replace pattern overwrote.
type IngestResult struct {
	Copied   int `json:"copied"`
	Kept     int `json:"kept"`
	Replaced int `json:"replaced"`
}

// Ingest copies each cache's staging directory into the cache's path, in
// order, and counts the result. A staging directory that does not exist has
// nothing to ingest. An error stops the ingest where it is: the caches before
// it are copied, and the result counts only what was done before the error.
func Ingest(caches []IngestCache) (IngestResult, error) {
	var res IngestResult
	for _, c := range caches {
		if err := ingestCache(c, &res); err != nil {
			return res, err
		}
	}
	return res, nil
}

// cacheIngest is one cache's copy: the staging directory, the cache's path,
// its replace patterns and the result being counted.
type cacheIngest struct {
	from, to string
	replace  []string
	res      *IngestResult
}

// ingestCache copies c.From into c.To. Directories are made as they are
// reached, in lexical order, so each one exists before what is under it.
func ingestCache(c IngestCache, res *IngestResult) error {
	if !filepath.IsAbs(c.From) || !filepath.IsAbs(c.To) {
		return fmt.Errorf("ingest: from %q and to %q: want absolute paths", c.From, c.To)
	}
	fi, err := os.Lstat(c.From)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("ingest: %w", err)
	}
	if !fi.IsDir() {
		return fmt.Errorf("ingest: %s: want a directory, not a file or a link", c.From)
	}
	ti, err := os.Lstat(c.To)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		if err := os.MkdirAll(c.To, 0o755); err != nil {
			return fmt.Errorf("ingest: %w", err)
		}
	case err != nil:
		return fmt.Errorf("ingest: %w", err)
	case !ti.IsDir():
		return fmt.Errorf("ingest: %s: want a directory, not a file or a link", c.To)
	}
	ci := cacheIngest{from: c.From, to: c.To, replace: c.Replace, res: res}
	return filepath.WalkDir(c.From, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return fmt.Errorf("ingest: %w", err)
		}
		rel, err := filepath.Rel(c.From, p)
		if err != nil {
			return fmt.Errorf("ingest: %w", err)
		}
		if rel == "." {
			return nil
		}
		rel = filepath.ToSlash(rel)
		switch t := d.Type(); {
		case d.IsDir():
			return ci.dir(rel, d)
		case t.IsRegular():
			return ci.file(rel, p, d)
		case t&fs.ModeSymlink != 0:
			return ci.link(rel, p)
		default:
			// A FIFO, a device or a socket is not something a cache holds.
			return nil
		}
	})
}

// under returns the Lstat of to/rel, or an error wrapping fs.ErrNotExist when
// the last element is missing. Each element of rel above the last must be a
// real directory, so no link is followed on the way; one that is missing, or
// is a link or a file, is an error. The walk makes each directory before
// anything under it, so the elements above the last exist.
func under(to, rel string) (fs.FileInfo, error) {
	parts := strings.Split(rel, "/")
	p := to
	for i, el := range parts {
		p = filepath.Join(p, el)
		fi, err := os.Lstat(p)
		if i == len(parts)-1 {
			return fi, err
		}
		if err != nil {
			return nil, fmt.Errorf("ingest: %s: %w, on the way to %s", p, err, rel)
		}
		if !fi.IsDir() {
			return nil, fmt.Errorf("ingest: %s: want a directory, not a link or a file, on the way to %s", p, rel)
		}
	}
	return nil, fmt.Errorf("ingest: %s: no path", rel)
}

// dir makes the directory rel under the cache. Its mode is the staging
// directory's permission bits, with the owner's full access added so files
// can be written into it. A directory already there is left as it is; a file
// or a link there is an error, since nothing is written through a link.
func (ci cacheIngest) dir(rel string, d fs.DirEntry) error {
	fi, err := d.Info()
	if err != nil {
		return fmt.Errorf("ingest: %w", err)
	}
	leaf := filepath.Join(ci.to, rel)
	cur, err := under(ci.to, rel)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		perm := fi.Mode().Perm() | 0o700
		if err := os.Mkdir(leaf, perm); err != nil {
			return fmt.Errorf("ingest: %w", err)
		}
		// Mkdir takes the umask off the mode, so the mode is set again.
		return os.Chmod(leaf, perm)
	case err != nil:
		return err
	case !cur.IsDir():
		return fmt.Errorf("ingest: %s: a file or a link is there, where the cache has a directory", leaf)
	}
	return nil
}

// file copies the regular file src to rel under the cache. A file that is not
// there is copied; a file there is replaced when a replace pattern names rel,
// and left as it is otherwise. A directory there is an error.
func (ci cacheIngest) file(rel, src string, d fs.DirEntry) error {
	fi, err := d.Info()
	if err != nil {
		return fmt.Errorf("ingest: %w", err)
	}
	leaf := filepath.Join(ci.to, rel)
	cur, err := under(ci.to, rel)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		if err := ingestCopy(src, leaf, fi); err != nil {
			return err
		}
		ci.res.Copied++
	case err != nil:
		return err
	case cur.IsDir():
		return fmt.Errorf("ingest: %s: a directory is there, where the cache has a file", leaf)
	case !matchesAny(ci.replace, rel):
		ci.res.Kept++
	default:
		if err := ingestCopy(src, leaf, fi); err != nil {
			return err
		}
		ci.res.Replaced++
	}
	return nil
}

// link recreates the link src under the cache at rel, with the same target,
// which is not followed. A path already there, a link or not, is left as it is.
func (ci cacheIngest) link(rel, src string) error {
	target, err := os.Readlink(src)
	if err != nil {
		return fmt.Errorf("ingest: %w", err)
	}
	leaf := filepath.Join(ci.to, rel)
	_, err = under(ci.to, rel)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		if err := os.Symlink(target, leaf); err != nil {
			return fmt.Errorf("ingest: %w", err)
		}
		ci.res.Copied++
	case err != nil:
		return err
	default:
		ci.res.Kept++
	}
	return nil
}

// ingestCopy copies the regular file src to dst through a temporary file
// beside dst, renamed over it, so dst is never half written and a link at dst
// is replaced, not written through. The mode's permission bits and the mtime
// are src's.
func ingestCopy(src, dst string, fi fs.FileInfo) (err error) {
	in, err := os.Open(src)
	if err != nil {
		return fmt.Errorf("ingest: %w", err)
	}
	defer in.Close()
	tmp, err := os.CreateTemp(filepath.Dir(dst), "."+filepath.Base(dst)+".ingest-*")
	if err != nil {
		return fmt.Errorf("ingest: %w", err)
	}
	name := tmp.Name()
	defer func() {
		if err != nil {
			os.Remove(name)
		}
	}()
	if _, err = io.Copy(tmp, in); err != nil {
		tmp.Close()
		return fmt.Errorf("ingest: %w", err)
	}
	if err = tmp.Close(); err != nil {
		return fmt.Errorf("ingest: %w", err)
	}
	if err = os.Chmod(name, fi.Mode().Perm()); err != nil {
		return fmt.Errorf("ingest: %w", err)
	}
	if err = os.Chtimes(name, fi.ModTime(), fi.ModTime()); err != nil {
		return fmt.Errorf("ingest: %w", err)
	}
	if err = os.Rename(name, dst); err != nil {
		return fmt.Errorf("ingest: %w", err)
	}
	return nil
}

// matchesAny reports whether one of the replace patterns names rel.
func matchesAny(patterns []string, rel string) bool {
	for _, p := range patterns {
		if matchReplace(p, rel) {
			return true
		}
	}
	return false
}

// matchReplace reports whether the replace pattern names the path rel, a
// slash separated path relative to the cache. The pattern and the path are
// split on /; an element of the pattern that is ** matches zero or more
// elements of the path, and any other element matches one element by
// path.Match. So index/** names index/a/b, and a pattern that does not match
// the whole path names nothing.
func matchReplace(pattern, rel string) bool {
	return matchElements(strings.Split(pattern, "/"), strings.Split(rel, "/"))
}

// matchElements matches the pattern's elements against the path's, each from
// its first.
func matchElements(pat, names []string) bool {
	if len(pat) == 0 {
		return len(names) == 0
	}
	if pat[0] == "**" {
		for i := 0; i <= len(names); i++ {
			if matchElements(pat[1:], names[i:]) {
				return true
			}
		}
		return false
	}
	if len(names) == 0 {
		return false
	}
	ok, err := path.Match(pat[0], names[0])
	return err == nil && ok && matchElements(pat[1:], names[1:])
}
