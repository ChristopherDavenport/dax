package language

// The language tools from a peer's working directory: the file a query names, and
// the directory language_server names, are relative to it, so the claim the policy
// reads (language_server:start:go:<dir>) and the server asked are the ones for the
// path as the workspace has it.

import (
	"encoding/json"
	"path"
	"path/filepath"
)

// inDir is the arguments of a call of tool made from dir, relative to the
// workspace's root. Other tools, and arguments that are not an object, are as they are.
func inDir(dir, tool string, args json.RawMessage) json.RawMessage {
	if dir == "" || dir == "." {
		return args
	}
	var m map[string]json.RawMessage
	if err := json.Unmarshal(args, &m); err != nil || m == nil {
		return args
	}
	under := func(key string, empty bool) bool {
		raw, ok := m[key]
		if !ok {
			return false
		}
		var s string
		if json.Unmarshal(raw, &s) != nil {
			return false
		}
		switch {
		case s == "" && !empty:
			return false
		case s == "":
			s = dir
		case !filepath.IsAbs(s):
			s = path.Join(dir, filepath.ToSlash(s))
		default:
			return false
		}
		m[key], _ = json.Marshal(s)
		return true
	}
	changed := false
	switch tool {
	case "definition", "references", "hover", "rename", "symbols", "diagnostics":
		// A name alone is looked for in the project the agent works in.
		byName := m["file"] == nil && (m["symbol"] != nil || m["query"] != nil)
		if byName {
			m["file"] = json.RawMessage(`""`)
		}
		changed = under("file", byName)
	case "language_server":
		// A directory means something with an ecosystem alone: none is every server.
		var eco string
		if raw, ok := m["ecosystem"]; ok {
			_ = json.Unmarshal(raw, &eco)
		}
		if eco != "" {
			if _, ok := m["dir"]; !ok {
				m["dir"], _ = json.Marshal("")
			}
			changed = under("dir", true)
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
