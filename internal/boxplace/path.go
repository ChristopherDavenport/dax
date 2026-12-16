package boxplace

// This file is what keeps this machine from running a program out of a box's
// project, which a box may write.

import (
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
// entries CleanPath drops, DOCKER_CONFIG when it leads into one (docker runs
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
		at := resolved(p)
		return at == string(filepath.Separator) || filepath.IsAbs(home) && within(resolved(home), at)
	})
	if len(projects) == 0 {
		return "", nil
	}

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
				at = filepath.Join(dir, at)
			}
			leads = leadsInto(filepath.Clean(at), followedAsFar(at), projects)
		case strings.HasPrefix(name, "LD_"), strings.HasPrefix(name, "DYLD_"):
			leads = loadsHere(name, value) || slices.ContainsFunc(projects, func(p string) bool { return namesDir(value, filepath.Clean(p), resolved(p)) })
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
