package agent

import (
	"os"
	"path/filepath"
	"strings"

	workspace "github.com/ChristopherDavenport/agentworkspace"
)

// ReadRootOptions is the option that has a workspace.Local over dir
// offer roots as read roots (workspace.WithReadRoots), keeping only
// those it can serve: a root that is not an existing directory, or
// that is dir, above it or inside it, or a follow dir, above one or
// inside one, is left out with one note through log. NewLocal refuses
// the rest of what it refuses (a home, a secret directory) by itself.
// None for none.
func ReadRootOptions(dir string, roots, follow []string, log func(format string, args ...any)) []workspace.LocalOption {
	if len(roots) == 0 {
		return nil
	}
	if log == nil {
		log = func(string, ...any) {}
	}
	taken := spellings(append([]string{dir}, follow...)...)
	var keep []string
	for _, r := range roots {
		fi, err := os.Stat(r)
		switch {
		case err != nil || !fi.IsDir():
			log("read root %s left out: it is not an existing directory", r)
		case overlapsAny(spellings(r), taken):
			log("read root %s left out: it is the workspace or a follow_links dir, above one or inside one", r)
		default:
			keep = append(keep, r)
		}
	}
	if len(keep) == 0 {
		return nil
	}
	return []workspace.LocalOption{workspace.WithReadRoots(keep...)}
}

// spellings is each of ps cleaned, and with its links resolved where
// they resolve.
func spellings(ps ...string) []string {
	var out []string
	for _, p := range ps {
		if p == "" {
			continue
		}
		if abs, err := filepath.Abs(p); err == nil {
			p = abs
		}
		out = append(out, filepath.Clean(p))
		if r, err := filepath.EvalSymlinks(p); err == nil {
			out = append(out, r)
		}
	}
	return out
}

// overlapsAny reports whether any of a is any of b, above it or inside
// it.
func overlapsAny(a, b []string) bool {
	within := func(p, base string) bool {
		return p == base || base == "/" || strings.HasPrefix(p, base+"/")
	}
	for _, x := range a {
		for _, y := range b {
			if within(x, y) || within(y, x) {
				return true
			}
		}
	}
	return false
}
