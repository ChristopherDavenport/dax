package coding

// This file is how dax-coding's ask for a file named like a secret is
// matched: by the file's own name and what each folder above it does
// (secretFolder; for a write, only the folders secrets are kept in), and not as a glob over the whole path, *secret*, would
// (LooksSecret, which says what a box's copy leaves out, is that wider one
// and stays so).

import (
	"context"
	"encoding/json"
	"io/fs"
	pathpkg "path"
	"slices"
	"strings"
	"unicode"

	"github.com/ChristopherDavenport/agentpolicy"

	"github.com/ChristopherDavenport/workspace-mcp/rules"

	"github.com/ChristopherDavenport/dax/extension"
	"github.com/ChristopherDavenport/dax/tool"
)

// namedSpec is the specifier of that ask, Read(named:secret) and, in
// acceptEdits, Edit(named:secret) (asksByName).
const namedSpec = "named:secret"

// folderAsks is what a folder's name does to what is in it and under it,
// source and documents aside.
type folderAsks int

const (
	// asksNone: the folder's name does nothing.
	asksNone folderAsks = iota
	// asksFiles: every file under it asks to be read, and no folder for
	// being there.
	asksFiles
	// asksAll: every file and folder under it asks, and the folder itself.
	asksAll
)

// secretFolder is what a folder of this name, in lower case, does: one
// secrets are kept in asks for all of it, and one whose name merely holds
// the word (k8s-secrets, secrets.bak) for its files. It alone decides what a
// folder's name does.
func secretFolder(name string) folderAsks {
	switch {
	case name == "secret" || name == "secrets" || name == ".secret" || name == ".secrets":
		return asksAll
	case strings.Contains(name, "secret"):
		return asksFiles
	}
	return asksNone
}

// namedFolder says whether any of names, a path's in lower case, is a folder
// whose name does something.
func namedFolder(names []string) bool {
	return slices.ContainsFunc(names, func(n string) bool { return secretFolder(n) != asksNone })
}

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
// or for a folder above it (secretFolder): it asks when its own name holds
// "secret", or it stands under a folder that asks; in any case, and not for
// a file with one of textExts. A folder whose name merely holds the word
// counts for a read alone (reads), not for a write. isDir says whether p is a folder, which asks
// only when it is, or is under, a folder that asks for all of it; a path it
// cannot tell of is a file.
func asksByName(p string, reads bool, isDir func(string) bool) bool {
	name, ok := strings.CutPrefix(p, tool.RefPrefix)
	if !ok {
		name, ok = strings.CutPrefix(p, outsidePrefix)
	}
	if ok {
		isDir = func(string) bool { return false }
	}
	names := strings.Split(strings.ToLower(strings.TrimRight(name, "/")), "/")
	last := names[len(names)-1]
	kept := slices.ContainsFunc(names, func(n string) bool { return secretFolder(n) == asksAll })
	under := reads && namedFolder(names[:len(names)-1])
	if !kept && !under && !strings.Contains(last, "secret") {
		return false
	}
	if textExts[strings.TrimPrefix(pathpkg.Ext(last), ".")] {
		// A folder under one of them, named like source, is still under it.
		return kept && isDir(p)
	}
	return kept || !isDir(p)
}

// statIn is what stands at a claim's path in the session's workspace, read
// there and never on this machine but as the workspace is it; nil for
// nothing it can see.
func statIn(env extension.ToolEnv) func(string) fs.FileInfo {
	return func(p string) fs.FileInfo {
		if env.Workspace == nil || !fs.ValidPath(p) {
			return nil
		}
		fi, err := fs.Stat(env.Workspace.FS(), p)
		if err != nil {
			return nil
		}
		return fi
	}
}

// dirIn says whether a claim's path is a folder, by statIn: anything it
// cannot see is not one.
func dirIn(env extension.ToolEnv) func(string) bool {
	stat := statIn(env)
	return func(p string) bool {
		fi := stat(p)
		return fi != nil && fi.IsDir()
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
				return ok && asksByName(p, slices.Contains(lifts, name), func(p string) bool { return !elsewhere(args) && isDir(p) })
			}
			if dir, ok := strings.CutPrefix(spec, passSpec); ok {
				p, ok := pathArg(args)
				// A pass lets reads through, of the session's workspace alone.
				return ok && slices.Contains(lifts, name) && !elsewhere(args) && passes(dir, p, isDir) && !otherwiseAsks(path, args)
			}
			return path(spec, args)
		}}
	}
	return out
}

// passSpec is the specifier of a pass, Read(secret-names-in:app/cfg): the
// reads under the folder that ask for a name (extension.Pass).
const passSpec = "secret-names-in:"

// passes says whether the claim's path p is dir or under it and asks for
// its name. A folder secrets are kept in below dir goes on asking: a pass
// lets that through only where dir is that folder or lies in it. A folder
// below dir whose name merely holds the word goes on asking too, unless
// dir's path has such a name itself. A path in a read root or outside the
// workspace, and one not written as the workspace writes it, is passed by
// none.
func passes(dir, p string, isDir func(string) bool) bool {
	if !inWorkspace(dir) || !inWorkspace(p) || p != dir && !strings.HasPrefix(p, dir+"/") || !asksByName(p, true, isDir) {
		return false
	}
	below := strings.Split(strings.ToLower(strings.TrimPrefix(p, dir)), "/")
	if !isDir(p) {
		below = below[:len(below)-1]
	}
	named := namedFolder(strings.Split(strings.ToLower(dir), "/"))
	return !slices.ContainsFunc(below, func(n string) bool {
		does := secretFolder(n)
		return does == asksAll || does == asksFiles && !named
	})
}

// askingFolder is the folder a pass is offered for, of a file in dir or of
// the folder dir: the nearest at or above dir whose name holds the word, so
// that one yes settles what that name asks about, and dir where none does.
// The names decide it, so an agent's choice of path cannot widen it.
func askingFolder(dir string) string {
	names := strings.Split(dir, "/")
	for i := len(names) - 1; i >= 0; i-- {
		if secretFolder(strings.ToLower(names[i])) != asksNone {
			return strings.Join(names[:i+1], "/")
		}
	}
	return dir
}

// inWorkspace says whether p is a path below the workspace's root, as a
// claim writes one: not the root, which no pass is for.
func inWorkspace(p string) bool {
	return p != "." && fs.ValidPath(p) && !strings.HasPrefix(p, tool.RefPrefix) && !strings.HasPrefix(p, outsidePrefix)
}

// otherwiseAsks says whether args, as path matches a specifier, is asked
// about for more than its name: a .env or a key is, in any folder.
func otherwiseAsks(path agentpolicy.Matcher, args json.RawMessage) bool {
	return slices.ContainsFunc(askSpecs(), func(spec string) bool { return spec != namedSpec && path(spec, args) })
}

// pass is dax-coding's "yes, for this folder, this session", for the ask
// of a name alone.
func pass() *extension.Pass {
	return &extension.Pass{Asks: []string{namedSpec}, Rule: passRule, Words: passWords}
}

// passRule offers, for a read of a file that asks for its name, the pass
// of the folder that asks (askingFolder), else of the folder it is in, or
// of itself for a folder: none for the workspace's root, for a path outside it, for one that asks for more, or
// for one where nothing stands, which would let the model choose how far
// up the folder offered is.
func passRule(env extension.ToolEnv) func(ctx context.Context, name string, args json.RawMessage) string {
	stat := statIn(env)
	match := matchers(env)["read"].Match
	return func(_ context.Context, name string, args json.RawMessage) string {
		if !slices.Contains(lifts, name) {
			return ""
		}
		p, ok := pathArg(args)
		if !ok {
			return ""
		}
		fi := stat(p)
		if fi == nil {
			return ""
		}
		dir := p
		if !fi.IsDir() {
			dir = pathpkg.Dir(p)
		}
		dir = askingFolder(dir)
		// A folder's name is shown to the person, who decides by it.
		if strings.ContainsFunc(dir, func(r rune) bool { return !unicode.IsPrint(r) }) || !match(passSpec+dir, args) {
			return ""
		}
		rule := "Read(" + passSpec + dir + ")"
		if r, err := agentpolicy.ParseRules(rule); err != nil || len(r) != 1 || r[0].Spec != passSpec+dir {
			return ""
		}
		return rule
	}
}

// passWords is what the person reads for a pass's rule, "" for a rule that
// is no pass of dax-coding's: one of a tool that does not read, or of
// anything but a folder below the workspace's root.
func passWords(rule string) string {
	r, err := agentpolicy.ParseRules(rule)
	if err != nil || len(r) != 1 || !slices.Contains(lifts, strings.ToLower(r[0].Tool)) {
		return ""
	}
	dir, ok := strings.CutPrefix(r[0].Spec, passSpec)
	if !ok || !inWorkspace(dir) {
		return ""
	}
	names := strings.Split(strings.ToLower(dir), "/")
	switch {
	case slices.ContainsFunc(names, func(n string) bool { return secretFolder(n) == asksAll }):
		return "reading files in " + dir + "/ and the folders under it"
	case namedFolder(names):
		return "reading files in " + dir + "/ and the folders under it, except secrets/ folders"
	}
	return `reading files named "secret" in ` + dir + "/ and the folders under it"
}
