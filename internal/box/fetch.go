package box

// This file is an ecosystem's fetch section, as data: which hosts a fetch
// may reach, which manifests the download container is given, the commands
// that fetch with them, what comes back into the repository and what a
// fetch refuses. Nothing here runs a container or copies a file; the
// functions read and check the data, and the matching of manifest and stub
// names to a repository's paths.

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// Fetch is an entry's fetch section. The fetch runs its commands in a
// container that holds only the manifests and reaches only the hosts; the
// commands' caches are the staging directory's subdirectories, named by
// each cache's name. So `{staging}/<cache name>` is where a fetch must leave
// each cache, since the ingest copies that directory into the box's cache of
// the same name.
type Fetch struct {
	// Hosts are the DNS names, each with an optional port, that the
	// download container may reach.
	Hosts []string `json:"hosts"`
	// Manifests are the files, relative to the repository's root, that the
	// download container is given: a file name, or **/ and a file name.
	Manifests []string `json:"manifests"`
	// Stubs are file name patterns, **/ and a glob, whose matching files
	// are created empty in the download container, so a tool that needs
	// their presence (a crate's targets) runs without their contents.
	Stubs []string `json:"stubs,omitempty"`
	// Env are the variables set for the commands; {staging} in a value is
	// the staging directory.
	Env map[string]string `json:"env,omitempty"`
	// Run are the commands, in order, that fetch the package.
	Run []Step `json:"run"`
	// Back names the files that come back into the repository.
	Back Back `json:"back"`
	// Refuse names the files and contents that refuse a fetch.
	Refuse Refusal `json:"refuse,omitzero"`
	// Ingest, when given, replaces the copy of each staging cache into the
	// box's cache: commands that run in the ingest container, without network.
	Ingest [][]string `json:"ingest,omitempty"`
}

// Step is one command, or alternatives of which the first whose placeholders
// are satisfied runs. In JSON a step is an array of strings (one command) or
// an array of such arrays (alternatives).
type Step struct {
	// Alternatives are the commands, the first satisfied one run.
	Alternatives [][]string
}

// Back names what comes back into the repository from a fetch's scratch
// copy: whole files, and members of JSON files.
type Back struct {
	// Whole are the manifest patterns whose files come back whole.
	Whole []string `json:"whole,omitempty"`
	// JSONFields maps a manifest pattern to the members of its JSON file
	// that come back; the rest of the repository's file is kept.
	JSONFields map[string][]string `json:"json_fields,omitempty"`
}

// Refusal names what makes a fetch refuse: a file whose presence refuses, and
// strings whose presence in a named manifest refuses. The name is not Refuse,
// which is the function that writes a refusal to the daemon's client.
type Refusal struct {
	// Exists are manifest patterns whose presence refuses the fetch.
	Exists []string `json:"exists,omitempty"`
	// Contains maps a manifest pattern to the strings whose presence in its
	// file refuses the fetch.
	Contains map[string][]string `json:"contains,omitempty"`
}

// MarshalJSON writes one command as a flat array of strings, and
// alternatives as an array of such arrays.
func (s Step) MarshalJSON() ([]byte, error) {
	if len(s.Alternatives) == 1 {
		return json.Marshal(s.Alternatives[0])
	}
	return json.Marshal(s.Alternatives)
}

// UnmarshalJSON reads an array of strings as one command and an array of
// arrays of strings as alternatives. Any other value is an error.
func (s *Step) UnmarshalJSON(b []byte) error {
	b = bytes.TrimSpace(b)
	if len(b) == 0 || b[0] != '[' {
		return fmt.Errorf("a step: want a command (an array of strings) or alternatives (an array of such arrays), not %s", b)
	}
	var cmd []string
	if err := json.Unmarshal(b, &cmd); err == nil {
		s.Alternatives = [][]string{cmd}
		return nil
	}
	var alts [][]string
	if err := json.Unmarshal(b, &alts); err != nil {
		return fmt.Errorf("a step: want a command (an array of strings) or alternatives (an array of such arrays), not %s", b)
	}
	s.Alternatives = alts
	return nil
}

// Placeholders of a run command: {add} needs at least one add entry, and
// {add?} expands to nothing when there is none.
const (
	placeholderAdd      = "{add}"
	placeholderAddMaybe = "{add?}"
	placeholderStaging  = "{staging}"
)

// dnsLabel is one label of a host name: lower-case letters, digits and
// hyphens, not starting or ending with a hyphen.
var dnsLabel = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]*[a-z0-9])?$`)

// check refuses a fetch section the box cannot use. Its errors name the
// field and the value at fault.
func (f Fetch) check() error {
	if len(f.Hosts) == 0 {
		return errors.New("hosts: want at least one host")
	}
	for _, h := range f.Hosts {
		if err := checkHost(h); err != nil {
			return err
		}
	}
	if len(f.Manifests) == 0 {
		return errors.New("manifests: want at least one file")
	}
	for _, p := range f.Manifests {
		if err := checkManifest("manifests", p); err != nil {
			return err
		}
	}
	for _, p := range f.Stubs {
		if err := checkStub(p); err != nil {
			return err
		}
	}
	for _, k := range sortedNames(f.Env) {
		if !envName.MatchString(k) {
			return fmt.Errorf("env %q: want a variable name", k)
		}
		if err := checkEnvValue(k, f.Env[k]); err != nil {
			return err
		}
	}
	if len(f.Run) == 0 {
		return errors.New("run: want at least one step")
	}
	for i, s := range f.Run {
		if len(s.Alternatives) == 0 {
			return fmt.Errorf("run step %d: want a command or alternatives", i+1)
		}
		for _, cmd := range s.Alternatives {
			if err := checkRunCommand(cmd); err != nil {
				return err
			}
		}
	}
	for _, cmd := range f.Ingest {
		if err := checkIngestCommand(cmd); err != nil {
			return err
		}
	}
	for _, p := range f.Back.Whole {
		if err := checkManifest("back whole", p); err != nil {
			return err
		}
	}
	for _, p := range sortedNames(f.Back.JSONFields) {
		if err := checkManifest("back json_fields", p); err != nil {
			return err
		}
		for _, m := range f.Back.JSONFields[p] {
			if m == "" {
				return fmt.Errorf("back json_fields %q: want a non-empty member name", p)
			}
		}
	}
	for _, p := range f.Refuse.Exists {
		if err := checkManifest("refuse exists", p); err != nil {
			return err
		}
	}
	for _, p := range sortedNames(f.Refuse.Contains) {
		if err := checkManifest("refuse contains", p); err != nil {
			return err
		}
		for _, s := range f.Refuse.Contains[p] {
			if s == "" {
				return fmt.Errorf("refuse contains %q: want a non-empty string", p)
			}
		}
	}
	return nil
}

// checkHost refuses a host that is not a DNS name with an optional port: a
// wildcard, an IP address, a malformed label or port, or a port other than 80
// and 443, the only ones the fetch sidecar's proxy reaches.
func checkHost(h string) error {
	name := h
	if strings.Contains(h, ":") {
		n, p, err := net.SplitHostPort(h)
		if err != nil {
			return fmt.Errorf("hosts %q: want a DNS name with an optional :port: %v", h, err)
		}
		if v, err := strconv.ParseUint(p, 10, 16); err != nil || v == 0 {
			return fmt.Errorf("hosts %q: the port is 1 to 65535", h)
		}
		if p != "80" && p != "443" {
			return fmt.Errorf("hosts %q: port %s: the fetch sidecar reaches ports 80 and 443 only", h, p)
		}
		name = n
	}
	labels := strings.Split(name, ".")
	if len(labels) < 2 {
		return fmt.Errorf("hosts %q: want a DNS name with at least one dot", h)
	}
	for _, l := range labels {
		if !dnsLabel.MatchString(l) {
			return fmt.Errorf("hosts %q: want labels of lower-case letters, digits and inner hyphens, no wildcard", h)
		}
	}
	if net.ParseIP(name) != nil {
		return fmt.Errorf("hosts %q: want a DNS name, not an IP address", h)
	}
	return nil
}

// checkManifest refuses a pattern that is not a file name or **/ and a file
// name: a name with a wildcard, a separator or a dot element.
func checkManifest(field, p string) error {
	if !literalName(strings.TrimPrefix(p, "**/")) {
		return fmt.Errorf("%s %q: want a file name, or **/ and a file name, with no other wildcard and no /", field, p)
	}
	return nil
}

// checkStub refuses a stub pattern that is not **/ and a glob: the glob may
// hold *, but not ?, [, \ or /, and needs a character that is not *.
func checkStub(p string) error {
	glob, ok := strings.CutPrefix(p, "**/")
	if !ok || strings.ContainsAny(glob, `?[\/`) || strings.Trim(glob, "*") == "" {
		return fmt.Errorf("stubs %q: want **/ and a file name glob, which may hold * but not ?, [, \\ or /, and must hold a character that is not *", p)
	}
	return nil
}

// checkEnvValue refuses a value whose placeholder is not {staging}: after
// {staging} is taken out, no brace may remain.
func checkEnvValue(k, v string) error {
	rest := strings.ReplaceAll(v, placeholderStaging, "")
	if strings.ContainsAny(rest, "{}") {
		return fmt.Errorf("env %q value %q: the only placeholder is {staging}", k, v)
	}
	return nil
}

// checkRunCommand refuses a command with no program, a program that is not a
// literal, a brace that is not one of the two placeholders, more than one
// placeholder, or a placeholder not right after --.
func checkRunCommand(cmd []string) error {
	switch {
	case len(cmd) == 0:
		return errors.New("run: an empty command")
	case cmd[0] == "" || strings.ContainsAny(cmd[0], "{}"):
		return fmt.Errorf("run %q: the first element is the program, a literal", cmd)
	}
	places := 0
	for _, el := range cmd {
		if el == placeholderAdd || el == placeholderAddMaybe {
			places++
		}
	}
	if places > 1 {
		return fmt.Errorf("run %q: at most one of {add} and {add?} in a command", cmd)
	}
	for i, el := range cmd {
		switch {
		case el == placeholderAdd || el == placeholderAddMaybe:
			if i == 0 || cmd[i-1] != "--" {
				return fmt.Errorf("run %q: %s must come right after --", cmd, el)
			}
		case strings.ContainsAny(el, "{}"):
			return fmt.Errorf("run %q: %q is not a placeholder; the only ones are {add} and {add?}, each a whole element", cmd, el)
		}
	}
	return nil
}

// checkIngestCommand refuses an ingest command with no program or with a
// placeholder.
func checkIngestCommand(cmd []string) error {
	if len(cmd) == 0 || cmd[0] == "" {
		return errors.New("ingest: an empty command")
	}
	for _, el := range cmd {
		if strings.ContainsAny(el, "{}") {
			return fmt.Errorf("ingest %q: no placeholders in an ingest command", cmd)
		}
	}
	return nil
}

// literalName is a file name a pattern may name: non-empty, with no separator
// or wildcard, and not . or ..
func literalName(name string) bool {
	return name != "" && name != "." && name != ".." && !strings.ContainsAny(name, `/*?[\`)
}

// Choose returns the first alternative whose placeholders are satisfied,
// expanded with add: {add} takes each add entry as its own argument and is
// unsatisfied when add is empty, and {add?} takes the entries or nothing.
// add entries are not read, so an entry such as --git=x stays where the
// template puts it, after the --. With no alternative satisfied it returns
// false: the step is skipped.
func (s Step) Choose(add []string) ([]string, bool) {
	for _, alt := range s.Alternatives {
		if cmd, ok := expand(alt, add); ok {
			return cmd, true
		}
	}
	return nil, false
}

// expand is one command with its placeholder filled from add. A command with
// no placeholder is copied. ok is false when it holds {add} and add is empty.
func expand(cmd []string, add []string) (out []string, ok bool) {
	i := slices.IndexFunc(cmd, func(el string) bool {
		return el == placeholderAdd || el == placeholderAddMaybe
	})
	if i < 0 {
		return slices.Clone(cmd), true
	}
	if cmd[i] == placeholderAdd && len(add) == 0 {
		return nil, false
	}
	out = make([]string, 0, len(cmd)-1+len(add))
	out = append(out, cmd[:i]...)
	out = append(out, add...)
	out = append(out, cmd[i+1:]...)
	return out, true
}

// Commands returns the chosen command of each step in order, skipping the
// steps whose placeholders add does not satisfy.
func (f Fetch) Commands(add []string) [][]string {
	var out [][]string
	for _, s := range f.Run {
		if cmd, ok := s.Choose(add); ok {
			out = append(out, cmd)
		}
	}
	return out
}

// Environ returns the fetch's variables as NAME=value, sorted by name, with
// {staging} in each value replaced by staging.
func (f Fetch) Environ(staging string) []string {
	names := sortedNames(f.Env)
	env := make([]string, 0, len(names))
	for _, k := range names {
		env = append(env, k+"="+strings.ReplaceAll(f.Env[k], placeholderStaging, staging))
	}
	return env
}

// MatchManifest reports whether the manifest pattern names rel, a slash
// separated path relative to the repository's root. A name matches only the
// root file of that name; **/name matches a file of that name at any depth,
// the root included.
func MatchManifest(pattern, rel string) bool {
	if name, ok := strings.CutPrefix(pattern, "**/"); ok {
		return path.Base(rel) == name
	}
	return rel == pattern
}

// MatchStub reports whether the stub pattern **/glob matches rel: the last
// element of rel matches glob, at any depth. A pattern without the **/
// prefix matches nothing.
func MatchStub(pattern, rel string) bool {
	glob, ok := strings.CutPrefix(pattern, "**/")
	if !ok {
		return false
	}
	match, err := path.Match(glob, path.Base(rel))
	return err == nil && match
}
