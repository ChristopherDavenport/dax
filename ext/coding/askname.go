package coding

// This file is how dax-coding's ask for a file named like a secret is
// matched: *secret* of secretPaths is held against the file's own name and
// not, as a glob would, against every folder above it (LooksSecret, which
// says what a box's copy leaves out, is the wider one and stays so).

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

// secretFolder says whether a folder of this name, in lower case, is one
// secrets are kept in: everything below it asks, source and documents
// aside. It alone decides what a folder's name does.
func secretFolder(name string) bool {
	return name == "secret" || name == "secrets" || name == ".secret" || name == ".secrets"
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
// or for a folder above it. It asks when a folder on the way, or p itself,
// is a secretFolder, or p's last name holds "secret"; in any case,
// and not for a file with one of textExts. isDir says whether p is a
// folder, which asks only when it is, or is under, a secretFolder; a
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
	kept := slices.ContainsFunc(names, secretFolder)
	if !kept && !strings.Contains(last, "secret") {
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
				return ok && asksByName(p, func(p string) bool { return !elsewhere(args) && isDir(p) })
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
// its name. What asks for a folder below dir that secrets are kept in goes
// on asking: a pass lets that through only where dir is that folder or lies
// in it. A path in a read root or outside the workspace, and one not
// written as the workspace writes it, is passed by none.
func passes(dir, p string, isDir func(string) bool) bool {
	if !inWorkspace(dir) || !inWorkspace(p) || p != dir && !strings.HasPrefix(p, dir+"/") || !asksByName(p, isDir) {
		return false
	}
	below := strings.Split(strings.ToLower(strings.TrimPrefix(p, dir)), "/")
	if !isDir(p) {
		below = below[:len(below)-1]
	}
	return !slices.ContainsFunc(below, secretFolder)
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
// of the folder it is in, or of itself for a folder: none for the
// workspace's root, for a path outside it, for one that asks for more, or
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
	if slices.ContainsFunc(strings.Split(strings.ToLower(dir), "/"), secretFolder) {
		return "reading files in " + dir + "/ and the folders under it"
	}
	return `reading files named "secret" in ` + dir + "/ and the folders under it"
}
