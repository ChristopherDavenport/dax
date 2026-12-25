package boxcheck

// Project checks in place: the checks a project's own workspace.md files declare, run in
// the local directory as the user. Each run claims check:project:<16 hex of the file's
// hash> beside check:run:<name>; no shipped rule allows it, so the first run asks, and
// the person's grant is that subject, so a changed file asks again. The ask says what is
// about to run (the check's name, the file, directory, environment and every command, in
// full), since the call's own arguments are a name alone.

import (
	"context"
	"encoding/json"
	"fmt"
	"path"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/ChristopherDavenport/agentecosystem/project"
	"github.com/ChristopherDavenport/agenttool"
)

// ProjectSpec is the specifier of the subject of a run of a project's check, beside the
// hash: check(check:project:<hash>) allows that file's content, check(check:project:*)
// every project file's.
const ProjectSpec = "check:project:"

// MaxAskBytes bounds the whole text of an ask of a project check. The ask shows everything
// the grant covers and cuts nothing, so a check whose full text is longer is not offered
// in place at all (ProjectAsk says so).
const MaxAskBytes = 4096

// projectHash is the hash the claim of a check of n's file carries: the first 16 hex of
// the file's SHA-256, as the library's claim has it.
func projectHash(n project.Named) string {
	h := n.File.Hash
	if len(h) > 16 {
		h = h[:16]
	}
	return h
}

// ProjectSubject is the subject the run of n claims.
func ProjectSubject(n project.Named) string { return ProjectSpec + projectHash(n) }

// ProjectText is what an ask says of the run of n (see ProjectAsk), whatever its length.
func ProjectText(n project.Named) string {
	t, _ := ProjectAsk(n)
	return t
}

// ProjectAsk is what an ask says of the run of n: the check's name, the file it comes
// from, its directory, every environment entry and every build and run command in full.
// Each word is quoted when it is not plain, with control, bidirectional and other format
// characters written out (\u202e), so the argument boundaries are unambiguous and nothing
// in it can act on a terminal. Nothing is cut: ok says the text is within MaxAskBytes, and
// a check for which it is not must not be offered, since the grant covers more than the
// person could read.
func ProjectAsk(n project.Named) (text string, ok bool) {
	var b strings.Builder
	fmt.Fprintf(&b, "%s%s: runs the check %s declared by the project's %s, in this directory as you.", ProjectSpec, projectHash(n), strconv.Quote(n.Name), strconv.Quote(n.File.Path))
	dir := path.Join(n.Dir, n.Check.Dir)
	fmt.Fprintf(&b, " dir: %s;", askQuote(dir))
	if len(n.Check.Env) > 0 {
		keys := make([]string, 0, len(n.Check.Env))
		for k := range n.Check.Env {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		b.WriteString(" env:")
		for _, k := range keys {
			b.WriteString(" " + askQuote(k) + "=" + askQuote(n.Check.Env[k]))
		}
		b.WriteString(";")
	} else {
		b.WriteString(" env: none;")
	}
	for _, step := range []struct {
		name string
		cmds [][]string
	}{{"build", n.Check.Build}, {"run", n.Check.Run}} {
		fmt.Fprintf(&b, " %s:", step.name)
		if len(step.cmds) == 0 {
			b.WriteString(" none")
		}
		for _, argv := range step.cmds {
			parts := make([]string, len(argv))
			for j, a := range argv {
				parts[j] = askQuote(a)
			}
			b.WriteString(" [" + strings.Join(parts, " ") + "]")
		}
		b.WriteString(";")
	}
	return b.String(), b.Len() <= MaxAskBytes
}

// askQuote is a word as the ask shows it: bare when it is plain (printable, no space, quote,
// backslash or bracket), else in double quotes with everything else written out.
func askQuote(a string) string {
	if a != "" && utf8.ValidString(a) && !strings.ContainsFunc(a, func(r rune) bool {
		return !strconv.IsPrint(r) || r == ' ' || r == '"' || r == '\'' || r == '\\' || r == '[' || r == ']' || r == ';'
	}) {
		return a
	}
	return strconv.Quote(a)
}

// byName indexes the project's checks by the name they are offered under.
func byName(ps []project.Named) map[string]project.Named {
	m := make(map[string]project.Named, len(ps))
	for _, n := range ps {
		m[n.Name] = n
	}
	return m
}

// withAskText is the check tool t with the claim's project subject saying what will run
// (ProjectText): the same calls with the same arguments, so every rule matches as it did,
// and a Text of the claim that names a project's file. saw, when set, is told each claim
// with the check it names. A tool that is not check, or one with no project's check and no
// saw, is returned as it is.
func withAskText(t agenttool.Tool, ps map[string]project.Named, saw func(string, agenttool.Facts)) agenttool.Tool {
	if t.Name() != "check" || len(ps) == 0 && saw == nil || !agenttool.IsFactual(t) {
		return t
	}
	facts := func(ctx context.Context, args json.RawMessage) (agenttool.Facts, error) {
		f, _, err := agenttool.FactsOf(ctx, t, args)
		if err != nil {
			return f, err
		}
		if saw != nil {
			saw(nameOf(args), f)
		}
		n, ok := ps[nameOf(args)]
		if !ok {
			return f, nil
		}
		subject := ProjectSubject(n)
		calls := make([]agenttool.FactCall, len(f.Calls))
		copy(calls, f.Calls)
		for i, c := range calls {
			if c.Text == subject {
				calls[i].Text = ProjectText(n)
			}
		}
		f.Calls = calls
		return f, nil
	}
	return agenttool.NewFunc(t.Name(), t.Description(), t.Parameters(), t.Execute, agenttool.WithFacts(facts))
}

// nameOf is the check a call of check names, "" when its arguments do not say.
func nameOf(args json.RawMessage) string {
	var a struct {
		Name string `json:"name"`
	}
	if json.Unmarshal(args, &a) != nil {
		return ""
	}
	return a.Name
}
