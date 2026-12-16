package boxplace

// This file is what keeps this machine from running a program out of a box's
// project, which a box may write.

import (
	"io/fs"
	"maps"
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
// its plugins from it), from each of the loader's search paths (searchPath) the
// entries that are empty, relative or a project's, and each other LD_* and
// DYLD_* variable that names a project or a relative path. dir is the working
// directory, where a relative DOCKER_CONFIG leads. A PATH with nothing left is
// systemPath, and a search path with nothing left is unset. Every other
// variable is kept. It returns the line that says what was left out, "" when
// nothing was.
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
			said = append(said, "left out of PATH "+quoted(left))
		}
		if none {
			said = append(said, "nothing is left of PATH, so it is "+systemPath)
		}
	}

	var unset []string
	for _, name := range slices.Sorted(maps.Keys(vars)) {
		value := vars[name]
		var leads bool
		switch {
		case name == "DOCKER_CONFIG" && value != "":
			at := value
			if !filepath.IsAbs(at) {
				// Not joined, which would take a ".." before the links.
				at = dir + string(filepath.Separator) + at
			}
			leads = passes(at, of)
		case !strings.HasPrefix(name, "LD_") && !strings.HasPrefix(name, "DYLD_"):
		case searchPath(name):
			if value == "" {
				continue
			}
			entries := strings.Split(strings.ReplaceAll(value, ";", ":"), ":")
			kept, left := keepOut(entries, of)
			switch {
			case len(left) == 0:
			case len(kept) == 0:
				leads = true
			default:
				if err := env.Setenv(name, strings.Join(kept, ":")); err != nil {
					return "", err
				}
				said = append(said, "left out of "+name+" "+quoted(left))
			}
		case name == "LD_RUN_PATH" || name == "LD_DEBUG_OUTPUT":
			// A linker's list and a log's name: nothing is loaded by them.
			leads = namesDir(value, of)
		default:
			leads = loadsHere(value) || namesDir(value, of)
		}
		if leads {
			unset = append(unset, name)
		}
	}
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

// quoted is entries as the line says them.
func quoted(entries []string) string {
	out := make([]string, len(entries))
	for i, entry := range entries {
		out[i] = strconv.Quote(entry)
	}
	return strings.Join(out, ", ")
}

// searchPath reports whether the loader's variable name lists directories it
// looks for libraries in. LD_RUN_PATH is a linker's.
func searchPath(name string) bool {
	return strings.HasSuffix(name, "_PATH") && name != "LD_RUN_PATH"
}

// loadsHere reports whether value, of a loader's variable that is no search
// path, has it load a relative path, which leads to the working directory. A
// bare name (LD_PRELOAD=x.so) is looked up in the search path.
func loadsHere(value string) bool {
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
	keep, left := keepOut(filepath.SplitList(path), projectsAt(projects))
	return strings.Join(keep, string(filepath.ListSeparator)), left
}

// keepOut parts the entries of a search path: left are those that are empty,
// relative or whose way passes one of projects, and keep the others.
func keepOut(entries []string, projects []project) (keep, left []string) {
	for _, entry := range entries {
		if !filepath.IsAbs(entry) || passes(entry, projects) {
			left = append(left, entry)
			continue
		}
		keep = append(keep, entry)
	}
	return keep, left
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
