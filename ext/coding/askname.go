package coding

// This file is how dax-coding's ask for a file named like a secret is
// matched: *secret* of secretPaths is held against the file's own name and
// not, as a glob would, against every folder above it (LooksSecret, which
// says what a box's copy leaves out, is the wider one and stays so).

import (
	"encoding/json"
	"io/fs"
	pathpkg "path"
	"slices"
	"strings"

	"github.com/ChristopherDavenport/agentpolicy"

	"github.com/ChristopherDavenport/workspace-mcp/rules"

	"github.com/ChristopherDavenport/dax/extension"
	"github.com/ChristopherDavenport/dax/tool"
)

// namedSpec is the specifier of that ask, Read(named:secret) and, in
// acceptEdits, Edit(named:secret) (asksByName).
const namedSpec = "named:secret"

// secretFolders are the names a folder is kept secrets under: everything
// below one asks, source and documents aside.
var secretFolders = []string{"secret", "secrets", ".secret", ".secrets"}

// textExts are the extensions of source code and documents, which do not
// ask for their names: a Go package named secrets is common. Values are
// kept in txt, json, yaml, toml, ini, conf, env, xml, sh, sql, csv, log
// and in a file with no extension, so none of those is here.
var textExts = map[string]bool{
	"go": true, "mod": true, "sum": true, "rs": true, "py": true, "js": true, "jsx": true, "ts": true, "tsx": true,
	"java": true, "kt": true, "scala": true, "c": true, "h": true, "cc": true, "cpp": true, "hpp": true, "cs": true,
	"rb": true, "php": true, "swift": true, "md": true, "rst": true, "adoc": true, "html": true, "css": true,
}

// Subjects a claim gives that are no name in the workspace: a path in a
// read root (tool.RefPrefix), and one outside the workspace, which the
// library marks with this prefix (its sentinel).
const outsidePrefix = "$(...) "

// asksByName says whether the file at p, a claim's path, asks for its name
// or for a folder above it. It asks when a folder on the way, or p itself,
// is one of secretFolders, or p's last name holds "secret"; in any case,
// and not for a file with one of textExts. isDir says whether p is a
// folder, which asks only when it is, or is under, one of secretFolders; a
// path it cannot tell of is a file.
func asksByName(p string, isDir func(string) bool) bool {
	name, ok := strings.CutPrefix(p, tool.RefPrefix)
	if !ok {
		name, ok = strings.CutPrefix(p, outsidePrefix)
	}
	if ok {
		isDir = func(string) bool { return false }
	}
	names := strings.Split(strings.ToLower(strings.TrimRight(name, "/")), "/")
	last := names[len(names)-1]
	kept := slices.ContainsFunc(names, func(n string) bool { return slices.Contains(secretFolders, n) })
	if !kept && !strings.Contains(last, "secret") {
		return false
	}
	if textExts[strings.TrimPrefix(pathpkg.Ext(last), ".")] {
		// A folder under one of them, named like source, is still under it.
		return kept && isDir(p)
	}
	return kept || !isDir(p)
}

// dirIn says whether a claim's path is a folder of the session's
// workspace, read there and never on this machine but as the workspace is
// it. Anything it cannot see is not one.
func dirIn(env extension.ToolEnv) func(string) bool {
	return func(p string) bool {
		if env.Workspace == nil || !fs.ValidPath(p) {
			return false
		}
		fi, err := fs.Stat(env.Workspace.FS(), p)
		return err == nil && fi.IsDir()
	}
}

// pathArg is a claim's path, as the library's ci: rules read it.
func pathArg(args json.RawMessage) (string, bool) {
	var a map[string]json.RawMessage
	var p string
	if json.Unmarshal(args, &a) != nil || json.Unmarshal(a["path"], &p) != nil {
		return "", false
	}
	return p, true
}

// elsewhere says args are a claim of a file of another workspace than the
// session's (tool.WorkspaceArg).
func elsewhere(args json.RawMessage) bool {
	var a map[string]json.RawMessage
	if json.Unmarshal(args, &a) != nil {
		return false
	}
	_, ok := a[tool.WorkspaceArg]
	return ok
}

// matchers are how dax-coding's rules match: the library's, and for the
// file tools the specifiers of this package besides.
func matchers(env extension.ToolEnv) map[string]agentpolicy.ToolMatcher {
	out := rules.Matchers("bash", "background", "read", "write", "edit", "glob", "grep", "ls")
	isDir := dirIn(env)
	for _, name := range []string{"read", "write", "edit", "glob", "grep", "ls"} {
		path := out[name].Match
		out[name] = agentpolicy.ToolMatcher{Match: func(spec string, args json.RawMessage) bool {
			if spec == namedSpec {
				p, ok := pathArg(args)
				// Nothing here says what is a folder in another workspace, so a
				// path of one is taken as a file, which asks.
				return ok && asksByName(p, func(p string) bool { return !elsewhere(args) && isDir(p) })
			}
			return path(spec, args)
		}}
	}
	return out
}
