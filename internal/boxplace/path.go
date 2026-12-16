package boxplace

// This file is what keeps this machine from running a program out of a box's
// project, which a box may write.

import (
	"path/filepath"
	"strings"
)

// CleanPath is path, a PATH, with nothing in it that is looked up in projects,
// the directories a box may write: the entries that are absolute and, as named
// and with their links followed, outside every one of them. Each is given with
// its links followed, so that one changed later does not lead there, and one
// that cannot be followed is not given. left are the entries dropped for being
// empty, relative or in a project, as path names them. kept is "" with none
// left.
func CleanPath(path string, projects ...string) (kept string, left []string) {
	var keep []string
	for _, entry := range filepath.SplitList(path) {
		if !filepath.IsAbs(entry) {
			left = append(left, entry)
			continue
		}
		at, err := filepath.EvalSymlinks(entry)
		to := at
		if err != nil {
			// What of it is there says whether it is the project's.
			to = followedAsFar(entry)
		}
		if leadsInto(filepath.Clean(entry), to, projects) {
			left = append(left, entry)
			continue
		}
		if err == nil {
			keep = append(keep, at)
		}
	}
	return strings.Join(keep, string(filepath.ListSeparator)), left
}

// leadsInto reports whether a path, named as name and followed as to, is in
// one of projects, by the project's own name or with its links followed.
func leadsInto(name, to string, projects []string) bool {
	for _, project := range projects {
		named, followed := filepath.Clean(project), resolved(project)
		if within(name, named) || within(name, followed) || within(to, followed) {
			return true
		}
	}
	return false
}
