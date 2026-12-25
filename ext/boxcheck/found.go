package boxcheck

// Checks found when check_status is asked about a dir (Local.Find), and a peer's dir.

import (
	"encoding/json"
	"path"
	"path/filepath"
	"strings"

	"github.com/ChristopherDavenport/agenttool"
)

// A found check's run claims check:found:<dir>:<kind>, or check:found:?:<name> when the
// name is not known yet.
const (
	foundSpec   = "check:found:"
	unknownSpec = foundSpec + "?:"
)

// see keeps the found subject that a claim of name has, for foundRule. A directory's
// replaces a ?. A second directory's leaves "" for good: every agent's engine writes
// here, and two may give one name to two directories.
func (l *Local) see(name string, f agenttool.Facts) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, c := range f.Calls {
		if !strings.HasPrefix(c.Text, foundSpec) {
			continue
		}
		was, ok := l.found[name]
		switch {
		case !ok || strings.HasPrefix(was, unknownSpec):
			if l.found == nil {
				l.found = map[string]string{}
			}
			l.found[name] = c.Text
		case was != c.Text && !strings.HasPrefix(c.Text, unknownSpec):
			l.found[name] = ""
		}
	}
}

// foundRule is the grant for a run of name: its directory's kind alone, or "" when there
// is no one directory. ok is false for a name never claimed as found.
func (l *Local) foundRule(name string) (rule string, ok bool) {
	l.mu.Lock()
	s, ok := l.found[name]
	l.mu.Unlock()
	if !ok || s == "" || strings.HasPrefix(s, unknownSpec) {
		return "", ok
	}
	return "check(" + s + ")", true
}

// inDir is a call made from a peer's working directory dir: a relative dir that
// check_status is given is joined to it.
func inDir(dir, tool string, args json.RawMessage) json.RawMessage {
	var m map[string]json.RawMessage
	var s string
	if dir == "" || dir == "." || tool != "check_status" || json.Unmarshal(args, &m) != nil ||
		json.Unmarshal(m["dir"], &s) != nil || s == "" || filepath.IsAbs(s) {
		return args
	}
	m["dir"], _ = json.Marshal(path.Join(dir, filepath.ToSlash(s)))
	out, err := json.Marshal(m)
	if err != nil {
		return args
	}
	return out
}
