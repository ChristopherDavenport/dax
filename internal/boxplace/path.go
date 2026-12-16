package boxplace

// This file is what keeps this machine from running a program out of a box's
// project, which a box may write.

import (
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

// Environment is a process's environment, as LeaveProjects reads and changes
// it.
type Environment struct {
	Environ  func() []string
	Setenv   func(name, value string) error
	Unsetenv func(name string) error
}

// OSEnvironment is this process's environment.
func OSEnvironment() Environment {
	return Environment{Environ: os.Environ, Setenv: os.Setenv, Unsetenv: os.Unsetenv}
}

// LeaveProjects takes out of env what would have this process, or a program it
// starts, run something of projects, the directories a box may write: the PATH
// entries CleanPath drops, DOCKER_CONFIG when its way passes one (docker runs
// its plugins from it), and each LD_* and DYLD_* variable that names one or
// the working directory. dir is that directory, where a relative DOCKER_CONFIG
// leads. A PATH with nothing left is systemPath. Every other variable is kept.
// It returns the line that says what was left out, "" when nothing was.
//
// A project that is / or holds the home directory is not one: no box is made
// over it, and most of the PATH is in it.
func LeaveProjects(env Environment, dir string, projects ...string) (string, error) {
	vars := map[string]string{}
	for _, kv := range env.Environ() {
		name, value, _ := strings.Cut(kv, "=")
		vars[name] = value
	}
	home := vars["HOME"]
	projects = slices.DeleteFunc(slices.Clone(projects), func(p string) bool {
		if p == "" {
			return true
		}
		at := projectAt(p)
		return at.followed == string(filepath.Separator) || filepath.IsAbs(home) && at.holds(resolved(home))
	})
	if len(projects) == 0 {
		return "", nil
	}
	of := projectsAt(projects)

	var said []string
	if path, ok := vars["PATH"]; ok {
		kept, left := CleanPath(path, projects...)
		none := kept == ""
		if none {
			// A shell takes an empty PATH for the working directory.
			kept = systemPath
		}
		if err := env.Setenv("PATH", kept); err != nil {
			return "", err
		}
		if len(left) > 0 {
			quoted := make([]string, len(left))
			for i, entry := range left {
				quoted[i] = strconv.Quote(entry)
			}
			said = append(said, "left out of PATH "+strings.Join(quoted, ", "))
		}
		if none {
			said = append(said, "nothing is left of PATH, so it is "+systemPath)
		}
	}

	var unset []string
	for name, value := range vars {
		var leads bool
		switch {
		case name == "DOCKER_CONFIG" && value != "":
			at := value
			if !filepath.IsAbs(at) {
				// Not joined, which would take a ".." before the links.
				at = dir + string(filepath.Separator) + at
			}
			leads = passes(at, of)
		case strings.HasPrefix(name, "LD_"), strings.HasPrefix(name, "DYLD_"):
			leads = loadsHere(name, value) || namesDir(value, of)
		}
		if leads {
			unset = append(unset, name)
		}
	}
	slices.Sort(unset)
	for _, name := range unset {
		if err := env.Unsetenv(name); err != nil {
			return "", err
		}
	}
	if len(unset) > 0 {
		said = append(said, "unset "+strings.Join(unset, ", "))
	}

	if len(said) == 0 {
		return "", nil
	}
	return "box: a box may write the project, so nothing is looked up there: " + strings.Join(said, "; "), nil
}

// systemPath is the PATH in place of one with nothing left.
const systemPath = "/usr/bin:/bin"

// loadsHere reports whether the loader's variable name, at value, has it load
// from the working directory: a relative path, or in a search path an entry
// that is empty or a bare name. A bare name elsewhere (LD_PRELOAD=x.so) is
// looked up in the search path.
func loadsHere(name, value string) bool {
	if value == "" {
		return false
	}
	if strings.HasSuffix(name, "_PATH") {
		entries := strings.Split(strings.ReplaceAll(value, ";", ":"), ":")
		return slices.ContainsFunc(entries, func(e string) bool { return !filepath.IsAbs(e) })
	}
	return slices.ContainsFunc(strings.FieldsFunc(value, func(r rune) bool { return r == ':' || r == ' ' }), func(e string) bool {
		return strings.Contains(e, "/") && !filepath.IsAbs(e)
	})
}

// CleanPath is path, a PATH, with nothing in it that is looked up in projects,
// the directories a box may write: the entries that are absolute and whose way
// does not pass any of them (passes). Each is given as path names it, so that
// a profile's link leads where the profile does at the time. left are the
// entries dropped for being empty, relative or a project's. kept is "" with
// none left.
func CleanPath(path string, projects ...string) (kept string, left []string) {
	of := projectsAt(projects)
	var keep []string
	for _, entry := range filepath.SplitList(path) {
		if !filepath.IsAbs(entry) || passes(entry, of) {
			left = append(left, entry)
			continue
		}
		keep = append(keep, entry)
	}
	return strings.Join(keep, string(filepath.ListSeparator)), left
}

// A project is a directory a box may write: named as it was given, followed
// with its links followed, and info the directory itself, nil when it is not
// there.
type project struct {
	named, followed string
	info            fs.FileInfo
}

func projectAt(p string) project {
	at := project{named: filepath.Clean(p), followed: resolved(p)}
	if fi, err := os.Stat(p); err == nil {
		at.info = fi
	}
	return at
}

func projectsAt(paths []string) []project {
	out := make([]project, len(paths))
	for i, p := range paths {
		out[i] = projectAt(p)
	}
	return out
}

// is reports whether at, a path, is the project's directory or under its name.
// The directory itself is compared too, since it has other names: in another
// case on a disk that does not tell them apart, through a bind mount, or under
// macOS's /System/Volumes/Data.
func (p project) is(at string) bool {
	if within(at, p.followed) {
		return true
	}
	if p.info == nil {
		return false
	}
	fi, err := os.Stat(at)
	return err == nil && os.SameFile(fi, p.info)
}

// holds reports whether followed, a path with its links followed, is the
// project or is under it, by any of the project's names.
func (p project) holds(followed string) bool {
	for at := filepath.Clean(followed); ; at = filepath.Dir(at) {
		if p.is(at) {
			return true
		}
		if at == filepath.Dir(at) {
			return false
		}
	}
}

// passes reports whether the way to path, which is absolute, goes into one of
// projects: a box can change what it writes, so a link in a project decides
// where the way goes even when it ends outside. The way is taken as the system
// takes it, and as it is with path cleaned first, which is how Go joins a PATH
// entry to a program's name.
func passes(path string, projects []project) bool {
	clean := filepath.Clean(path)
	// By name, for a project that is not there to be compared.
	if slices.ContainsFunc(projects, func(p project) bool { return within(clean, p.named) }) {
		return true
	}
	return walks(path, projects) || clean != path && walks(clean, projects)
}

// maxLinks is the most links walks follows, more than any system does.
const maxLinks = 255

// walks follows path one name and one link at a time, and reports whether a
// step of it is in one of projects. What is not there is taken by its name: a
// box cannot make it outside a project. A way of more than maxLinks links is
// not known to stay out, so it is said to pass.
func walks(path string, projects []project) bool {
	volume := filepath.VolumeName(path)
	root := volume + string(filepath.Separator)
	names := func(p string) []string { return strings.Split(filepath.ToSlash(p), "/") }
	at, rest, links := root, names(path[len(volume):]), 0
	for len(rest) > 0 {
		name := rest[0]
		rest = rest[1:]
		switch name {
		case "", ".":
			continue
		case "..":
			// at has no link in it, so its parent is the one its name says.
			at = filepath.Dir(at)
			continue
		}
		next := filepath.Join(at, name)
		if slices.ContainsFunc(projects, func(p project) bool { return p.is(next) }) {
			return true
		}
		to, err := os.Readlink(next)
		if err != nil {
			at = next
			continue
		}
		if links++; links > maxLinks {
			return true
		}
		if filepath.IsAbs(to) {
			at = root
			to = to[len(filepath.VolumeName(to)):]
		}
		rest = append(names(to), rest...)
	}
	return false
}
