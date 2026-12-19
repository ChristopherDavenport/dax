package coding

// How dax-coding's tools are carried out from another working directory (a
// created peer's workdir): the paths a call gives, which are relative to the
// session's directory, are relative to the peer's, and a command starts there.
// It is focus and not isolation: an absolute path, or one that climbs out of
// the directory, still names what it names, and the policy decides on the paths
// the call touches as they are in the workspace.

import (
	"encoding/json"
	"path"
	"path/filepath"
	"strings"
)

// inDir is the arguments of a call of tool made from dir, relative to the
// workspace's root. The paths of the file tools are joined to dir; a search
// with no path searches dir; bash and the background tool's start run their
// command there. Anything else, and arguments that are not an object, are
// returned as they are.
func inDir(dir, tool string, args json.RawMessage) json.RawMessage {
	if dir == "" || dir == "." {
		return args
	}
	var m map[string]json.RawMessage
	if err := json.Unmarshal(args, &m); err != nil || m == nil {
		return args
	}
	changed := false
	set := func(key string, v any) {
		b, _ := json.Marshal(v)
		m[key] = b
		changed = true
	}
	str := func(key string) (string, bool) {
		raw, ok := m[key]
		if !ok {
			return "", true
		}
		var s string
		if json.Unmarshal(raw, &s) != nil {
			return "", false
		}
		return s, true
	}
	switch tool {
	case "read", "write", "edit":
		if p, ok := str("path"); ok && p != "" {
			set("path", under(dir, p))
		}
	case "glob", "grep", "ls":
		p, ok := str("path")
		if !ok {
			return args
		}
		var paths []string
		if raw, has := m["paths"]; has {
			if json.Unmarshal(raw, &paths) != nil {
				return args
			}
		}
		if p != "" || len(paths) == 0 {
			set("path", under(dir, p))
		}
		if len(paths) > 0 {
			for i := range paths {
				paths[i] = under(dir, paths[i])
			}
			set("paths", paths)
		}
	case "bash":
		if c, ok := str("command"); ok && c != "" {
			set("command", startIn(dir, c))
		}
	case "background":
		if a, _ := str("action"); a == "start" {
			if c, ok := str("command"); ok && c != "" {
				set("command", startIn(dir, c))
			}
		}
	}
	if !changed {
		return args
	}
	out, err := json.Marshal(m)
	if err != nil {
		return args
	}
	return out
}

// under is p as a call made from dir names it: dir itself for no path, an
// absolute path as it is, and any other joined to dir and cleaned.
func under(dir, p string) string {
	switch {
	case p == "":
		return dir
	case filepath.IsAbs(p):
		return p
	}
	return path.Join(dir, filepath.ToSlash(p))
}

// startIn is command made to start in dir: cd there first. The directory is a
// clean path the session checked is one of the workspace's, and is quoted.
func startIn(dir, command string) string {
	return "cd " + shellQuote(dir) + " && " + command
}

// shellQuote is s as one shell word, in single quotes.
func shellQuote(s string) string {
	if s != "" && strings.Trim(s, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789_./-") == "" {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
