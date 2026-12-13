package box

// This file is the ecosystems: what a language needs in a box, as data. An
// entry names the files that make it apply in a repository, the host
// directories the box overlays (its caches), the variables the box sets
// for offline work, the version the box runs and the pins a repository may
// ask for. Nothing here names a language: the shipped entries are
// ecosystems.json, and the box host config's `ecosystems` adds to them or
// replaces them by name. Nothing here mounts or runs anything in a box; the
// functions resolve and check what a box will be given.

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
)

//go:embed ecosystems.json
var shippedEcosystems []byte

// ecosystemName is a name an entry or a cache has: the pattern a unit's
// name has, lower case with inner hyphens, starting with a letter.
var ecosystemName = regexp.MustCompile(`^[a-z][a-z0-9-]*$`)

// Ecosystem is one language's entry (session-box.md, section 4).
type Ecosystem struct {
	// Detect are file names whose presence in a repository's directory
	// makes the entry apply there.
	Detect []string `json:"detect"`
	// Caches are the host directories the box overlays.
	Caches []Cache `json:"caches"`
	// Env are the offline variables set in the box.
	Env map[string]string `json:"env"`
	// Version is the command that prints the entry's toolchain version, run
	// on the host and in the box.
	Version []string `json:"version"`
	// Pins are the files in a repository that ask for a toolchain.
	Pins []Pin `json:"pins"`
	// Fetch is the entry's fetch section (fetch.go), nil when it has none.
	Fetch *Fetch `json:"fetch,omitempty"`
}

// Cache is one host directory an entry overlays into the box.
type Cache struct {
	// Name keys the cache within its entry, for fetch.
	Name string `json:"name"`
	// Dir is where the cache lives on the host.
	Dir CacheDir `json:"dir"`
	// At is where the box sees the cache, by default the same path as Dir.
	At string `json:"at,omitempty"`
	// Env, when given, names the variable set to the cache's path in the box.
	Env string `json:"env,omitempty"`
	// Replace lists paths within the cache that an ingest overwrites rather
	// than keeps.
	Replace []string `json:"replace,omitempty"`
	// ReadRoot makes the cache a read root of the box's execute: read, grep
	// and glob may follow a dependency into it.
	ReadRoot bool `json:"read_root,omitempty"`
}

// CacheDir is where a cache lives on the host: a literal path, or a command
// that prints one. In JSON a string is Path, and an array of strings is
// Command.
type CacheDir struct {
	Path    string
	Command []string
}

// MarshalJSON writes Command as an array when it is set, else Path as a
// string.
func (d CacheDir) MarshalJSON() ([]byte, error) {
	if d.Command != nil {
		return json.Marshal(d.Command)
	}
	return json.Marshal(d.Path)
}

// UnmarshalJSON reads a JSON string as Path and an array of strings as
// Command; any other value is an error.
func (d *CacheDir) UnmarshalJSON(b []byte) error {
	b = bytes.TrimSpace(b)
	switch {
	case len(b) > 0 && b[0] == '"':
		var p string
		if err := json.Unmarshal(b, &p); err != nil {
			return err
		}
		*d = CacheDir{Path: p}
	case len(b) > 0 && b[0] == '[':
		var c []string
		if err := json.Unmarshal(b, &c); err != nil {
			return err
		}
		*d = CacheDir{Command: c}
	default:
		return fmt.Errorf("dir: want a path (a JSON string) or a command (an array of strings), not %s", b)
	}
	return nil
}

// Pin is a file in a repository that asks for a toolchain: its first group
// of Match is the version asked for.
type Pin struct {
	// File is the file's path, relative to the repository.
	File string `json:"file"`
	// Match is an RE2 expression whose first group is the version.
	Match string `json:"match"`
	// Version, when given, is the command whose output the version is
	// compared with, in place of the entry's version output.
	Version []string `json:"version,omitempty"`
}

// Ecosystems is the ecosystems a box host config makes: the shipped entries
// with h.Ecosystems added, replacing shipped ones by name, and removing a
// shipped one where its entry is null. Every entry of the result is checked,
// and the first error is returned, naming the entry.
func Ecosystems(h HostConfig) (map[string]Ecosystem, error) {
	var shipped struct {
		Ecosystems map[string]*Ecosystem `json:"ecosystems"`
	}
	if err := json.Unmarshal(shippedEcosystems, &shipped); err != nil {
		return nil, fmt.Errorf("ecosystems.json: %w", err)
	}
	out := make(map[string]Ecosystem, len(shipped.Ecosystems))
	for name, e := range shipped.Ecosystems {
		if e == nil {
			return nil, fmt.Errorf("ecosystems.json %q: null", name)
		}
		out[name] = *e
	}
	for _, name := range sortedNames(h.Ecosystems) {
		if e := h.Ecosystems[name]; e != nil {
			out[name] = *e
		} else {
			delete(out, name)
		}
	}
	for _, name := range sortedNames(out) {
		if err := checkEcosystem(name, out[name]); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// checkEcosystem refuses an entry the box cannot use: a name that is not a
// name, a cache that is not one, a path that is not absolute and clean, a
// variable docker would misread, a command with no program, or a pattern
// that does not compile.
func checkEcosystem(name string, e Ecosystem) error {
	field := fmt.Sprintf("ecosystems %q", name)
	if !ecosystemName.MatchString(name) {
		return fmt.Errorf("ecosystems %q: want lower-case letters, digits and inner hyphens, starting with a letter", name)
	}
	for _, d := range e.Detect {
		if !plainPath(d) {
			return fmt.Errorf("%s detect %q: want a plain relative name", field, d)
		}
	}
	seen := map[string]bool{}
	for _, c := range e.Caches {
		if err := checkCacheSpec(field, c); err != nil {
			return err
		}
		if seen[c.Name] {
			return fmt.Errorf("%s cache %q: the name is used twice", field, c.Name)
		}
		seen[c.Name] = true
	}
	for _, k := range sortedNames(e.Env) {
		if !envName.MatchString(k) {
			return fmt.Errorf("%s env %q: want a variable name", field, k)
		}
	}
	if e.Version != nil {
		if err := checkArgv(field+" version", e.Version); err != nil {
			return err
		}
	}
	if e.Fetch != nil {
		if err := e.Fetch.check(); err != nil {
			return fmt.Errorf("%s fetch: %w", field, err)
		}
	}
	for _, p := range e.Pins {
		if !plainPath(p.File) {
			return fmt.Errorf("%s pin %q: want a plain relative file name", field, p.File)
		}
		re, err := regexp.Compile(p.Match)
		if err != nil {
			return fmt.Errorf("%s pin %q match: %w", field, p.File, err)
		}
		if re.NumSubexp() < 1 {
			return fmt.Errorf("%s pin %q match %q: want a group for the version", field, p.File, p.Match)
		}
		if p.Version != nil {
			if err := checkArgv(fmt.Sprintf("%s pin %q version", field, p.File), p.Version); err != nil {
				return err
			}
		}
	}
	return nil
}

// checkCacheSpec refuses a cache whose name, directory, place, variable or
// replace patterns the box cannot use.
func checkCacheSpec(entry string, c Cache) error {
	field := fmt.Sprintf("ecosystems %q cache %q", entry, c.Name)
	switch {
	case c.Name == "":
		return fmt.Errorf("ecosystems %q cache: give a name", entry)
	case !ecosystemName.MatchString(c.Name):
		return fmt.Errorf("%s: want lower-case letters, digits and inner hyphens, starting with a letter", field)
	}
	switch {
	case c.Dir.Path != "" && c.Dir.Command != nil:
		return fmt.Errorf("%s dir: give a path or a command, not both", field)
	case c.Dir.Path == "" && c.Dir.Command == nil:
		return fmt.Errorf("%s dir: give a path or a command", field)
	case c.Dir.Command != nil:
		if err := checkArgv(field+" dir", c.Dir.Command); err != nil {
			return err
		}
	case !filepath.IsAbs(c.Dir.Path) || filepath.Clean(c.Dir.Path) != c.Dir.Path:
		return fmt.Errorf("%s dir %q: want an absolute, clean path", field, c.Dir.Path)
	}
	if c.At != "" && (!filepath.IsAbs(c.At) || filepath.Clean(c.At) != c.At) {
		return fmt.Errorf("%s at %q: want an absolute, clean path", field, c.At)
	}
	if c.Env != "" && !envName.MatchString(c.Env) {
		return fmt.Errorf("%s env %q: want a variable name", field, c.Env)
	}
	for _, r := range c.Replace {
		if !relativePattern(r) {
			return fmt.Errorf("%s replace %q: want a relative pattern with no .. element", field, r)
		}
	}
	return nil
}

// checkArgv refuses a command with no program.
func checkArgv(field string, argv []string) error {
	if len(argv) == 0 || argv[0] == "" {
		return fmt.Errorf("%s: want a command whose first element is the program", field)
	}
	return nil
}

// plainPath is a relative, clean path with no .. element: a file name in a
// repository, not a way out of it.
func plainPath(p string) bool {
	return p != "" && p != "." && !filepath.IsAbs(p) && filepath.Clean(p) == p && !slices.Contains(strings.Split(p, "/"), "..")
}

// relativePattern is a relative glob with no .. element.
func relativePattern(p string) bool {
	return p != "" && !filepath.IsAbs(p) && !slices.Contains(strings.Split(p, "/"), "..")
}

// HostRun runs argv on the host in dir, with exactly env as its
// environment, and returns its stdout. Its error carries the command's
// stderr.
type HostRun func(ctx context.Context, dir string, env []string, argv []string) (stdout string, err error)

// hostRunTimeout bounds one host command: a cache's directory or a version.
const hostRunTimeout = 30 * time.Second

// RunOnHost runs a command on this machine: the production HostRun.
var RunOnHost HostRun = func(ctx context.Context, dir string, env []string, argv []string) (string, error) {
	if len(argv) == 0 {
		return "", errors.New("no command to run")
	}
	ctx, cancel := context.WithTimeout(ctx, hostRunTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Dir = dir
	cmd.Env = env
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		if msg := strings.TrimSpace(stderr.String()); msg != "" {
			return "", fmt.Errorf("%s: %w: %s", argv[0], err, msg)
		}
		return "", fmt.Errorf("%s: %w", argv[0], err)
	}
	return stdout.String(), nil
}

// MinimalEnv is the environment a host command runs under: HOME and PATH,
// and the names an entry's env and its caches' env name, each with its
// value from lookup. A name lookup does not have is left out. The result is
// sorted, and each name appears once.
func MinimalEnv(e Ecosystem, lookup func(string) (string, bool)) []string {
	names := []string{"HOME", "PATH"}
	for k := range e.Env {
		names = append(names, k)
	}
	for _, c := range e.Caches {
		if c.Env != "" {
			names = append(names, c.Env)
		}
	}
	slices.Sort(names)
	names = slices.Compact(names)
	var env []string
	for _, n := range names {
		if v, ok := lookup(n); ok {
			env = append(env, n+"="+v)
		}
	}
	slices.Sort(env)
	return env
}

// ResolvedCache is a cache as this host has it: the host directory the box's
// overlay lowers from, where the box sees it, and the variable that names it.
// Missing is set when the host directory does not exist; the box then gets
// an empty lower directory, so the cache still mounts.
type ResolvedCache struct {
	Name     string
	Host     string
	At       string
	Env      string
	Replace  []string
	ReadRoot bool
	Missing  bool
}

// ResolveCaches resolves each of e's caches on this host. A cache whose dir
// is a command runs it under run, in an empty directory of its own, with
// env, and takes its output as the path. Errors name the cache: the caller
// that knows the entry's name adds it.
func ResolveCaches(ctx context.Context, run HostRun, e Ecosystem, env []string) ([]ResolvedCache, error) {
	out := make([]ResolvedCache, 0, len(e.Caches))
	for _, c := range e.Caches {
		host, err := cacheHost(ctx, run, c, env)
		if err != nil {
			return nil, err
		}
		at := host
		if c.At != "" {
			at = filepath.Clean(c.At)
		}
		_, err = os.Stat(host)
		missing := errors.Is(err, fs.ErrNotExist)
		if err != nil && !missing {
			return nil, fmt.Errorf("cache %q host %q: %w", c.Name, host, err)
		}
		out = append(out, ResolvedCache{
			Name:     c.Name,
			Host:     host,
			At:       at,
			Env:      c.Env,
			Replace:  slices.Clone(c.Replace),
			ReadRoot: c.ReadRoot,
			Missing:  missing,
		})
	}
	return out, nil
}

// cacheHost is a cache's host directory, cleaned: its literal path, or what
// its command prints, which must be one absolute line.
func cacheHost(ctx context.Context, run HostRun, c Cache, env []string) (string, error) {
	if c.Dir.Command == nil {
		return filepath.Clean(c.Dir.Path), nil
	}
	out, err := runEmpty(ctx, run, c.Dir.Command, env)
	if err != nil {
		return "", fmt.Errorf("cache %q dir: %w", c.Name, err)
	}
	line := strings.TrimSpace(out)
	switch {
	case line == "":
		return "", fmt.Errorf("cache %q dir: the command printed no path", c.Name)
	case strings.Contains(line, "\n"):
		return "", fmt.Errorf("cache %q dir: the command printed more than one line", c.Name)
	case !filepath.IsAbs(line):
		return "", fmt.Errorf("cache %q dir %q: want an absolute path", c.Name, line)
	}
	return filepath.Clean(line), nil
}

// runEmpty runs argv under run in a new empty directory, removed afterwards,
// and returns its stdout. Such a command never runs in the project, so the
// project's configuration cannot choose what it does.
func runEmpty(ctx context.Context, run HostRun, argv []string, env []string) (string, error) {
	dir, err := os.MkdirTemp("", "box-ecosystem-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(dir)
	return run(ctx, dir, env, argv)
}

// credentialNames are the entries a host directory must not directly hold:
// the credentials of the tools a box does not need.
var credentialNames = []string{".ssh", ".gnupg", ".docker", ".aws", "credentials.toml", ".npmrc", filepath.Join(".config", "gh")}

// CheckCache refuses a cache a box must not overlay, for its host directory
// and its place in the box alike: the home directory or one of its
// ancestors, and a path that equals, contains or lies inside one of the
// forbidden paths (the project and every repository's git directory). The
// host directory must also not directly hold a credential, unless it is
// missing.
func CheckCache(c ResolvedCache, home string, forbidden []string) error {
	home = filepath.Clean(home)
	for _, p := range []struct{ field, path string }{{"host", c.Host}, {"at", c.At}} {
		if p.path == "" {
			continue
		}
		path := filepath.Clean(p.path)
		where := fmt.Sprintf("cache %q %s %q", c.Name, p.field, path)
		if atOrWithin(path, home) {
			return fmt.Errorf("%s: it is the home directory or one of its ancestors", where)
		}
		for _, f := range forbidden {
			if f == "" {
				continue
			}
			if atOrWithin(f, path) || atOrWithin(path, f) {
				return fmt.Errorf("%s: it is, holds or lies in %q, the project or a repository's git directory", where, f)
			}
		}
	}
	if c.Missing {
		return nil
	}
	for _, name := range credentialNames {
		_, err := os.Lstat(filepath.Join(c.Host, name))
		switch {
		case err == nil:
			return fmt.Errorf("cache %q host %q: it holds %s, credentials", c.Name, c.Host, name)
		case !errors.Is(err, fs.ErrNotExist):
			return fmt.Errorf("cache %q host %q: %w", c.Name, c.Host, err)
		}
	}
	return nil
}

// atOrWithin reports whether p is parent or lies inside it, comparing whole path
// elements: /a/bc is not within /a/b.
func atOrWithin(parent, p string) bool {
	rel, err := filepath.Rel(parent, p)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel)
}

// Detect reports whether one of e's detect names exists in dir.
func Detect(dir string, e Ecosystem) bool {
	for _, name := range e.Detect {
		if _, err := os.Stat(filepath.Join(dir, name)); err == nil {
			return true
		}
	}
	return false
}

// pinFileLimit bounds how much of a pinned file is read: a pin is a line
// near the top of its file.
const pinFileLimit = 64 << 10

// PinWarnings names each pin of e whose file is in repoDir and asks for a
// version the box does not have. The pin's version is its first group. It
// is compared with the output of the pin's own version command when it has
// one, run like a cache's command, else with versionOut, the entry's version
// output. name is the entry's name, for the warning. A pin whose command
// fails is a warning too.
func PinWarnings(ctx context.Context, name string, run HostRun, repoDir string, e Ecosystem, versionOut string, env []string) []string {
	var warnings []string
	for _, p := range e.Pins {
		data, err := readHead(filepath.Join(repoDir, p.File), pinFileLimit)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			warnings = append(warnings, fmt.Sprintf("%s: cannot read it: %v", p.File, err))
			continue
		}
		re, err := regexp.Compile(p.Match)
		if err != nil {
			warnings = append(warnings, fmt.Sprintf("%s: its match does not compile: %v", p.File, err))
			continue
		}
		m := re.FindSubmatch(data)
		if len(m) < 2 || m[1] == nil {
			continue
		}
		want := string(m[1])
		out := versionOut
		if p.Version != nil {
			o, err := runEmpty(ctx, run, p.Version, env)
			if err != nil {
				warnings = append(warnings, fmt.Sprintf("%s: the box's version command for it failed: %v", p.File, err))
				continue
			}
			out = o
		}
		if !strings.Contains(out, want) {
			warnings = append(warnings, fmt.Sprintf("%s asks for %s %s, the box has %s", p.File, name, want, firstLine(out)))
		}
	}
	return warnings
}

// readHead reads at most limit bytes of the file at path.
func readHead(path string, limit int64) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return io.ReadAll(io.LimitReader(f, limit))
}

// firstLine is the first line of s, without its surrounding space.
func firstLine(s string) string {
	line, _, _ := strings.Cut(strings.TrimSpace(s), "\n")
	return line
}
