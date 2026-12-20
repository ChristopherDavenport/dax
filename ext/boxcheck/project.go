package boxcheck

// Project checks in place: the checks a project's own workspace.md files declare, run in
// the local directory as the user. Each run claims check:project:<16 hex of the file's
// hash> beside check:run:<name>; no shipped rule allows it, so the first run asks, and
// the person's grant is that subject, so a changed file asks again. The ask says what is
// about to run (the check's name, the file it came from and its commands), since the
// call's own arguments are a name alone.

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/ChristopherDavenport/agentecosystem/project"
	"github.com/ChristopherDavenport/agenttool"
)

// ProjectSpec is the specifier of the subject of a run of a project's check, beside the
// hash: check(check:project:<hash>) allows that file's content, check(check:project:*)
// every project file's.
const ProjectSpec = "check:project:"

// Bounds on what an ask says of a project check.
const (
	askCommands     = 8    // commands named
	askCommandBytes = 200  // each command line
	askTotalBytes   = 1500 // the whole text
)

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

// ProjectText is what an ask says of the run of n: the check's name, the file it comes
// from and the commands it runs, cleaned of control and bidirectional characters and
// bounded. It is the project's own words, so it says so.
func ProjectText(n project.Named) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s%s: runs the check %q declared by the project's %s, in this directory as you; its commands:", ProjectSpec, projectHash(n), askClean(n.Name, 60), askClean(n.File.Path, 120))
	var cmds [][]string
	cmds = append(cmds, n.Check.Build...)
	cmds = append(cmds, n.Check.Run...)
	for i, argv := range cmds {
		if i == askCommands {
			fmt.Fprintf(&b, " [and %d more]", len(cmds)-i)
			break
		}
		parts := make([]string, len(argv))
		for j, a := range argv {
			parts[j] = askQuote(a)
		}
		line := askClean(strings.Join(parts, " "), askCommandBytes)
		if b.Len()+len(line)+4 > askTotalBytes {
			fmt.Fprintf(&b, " [and %d more]", len(cmds)-i)
			break
		}
		b.WriteString(" [" + line + "]")
	}
	if n.Check.Dir != "" {
		fmt.Fprintf(&b, " in %s", askClean(n.Check.Dir, 80))
	}
	return b.String()
}

// askQuote is an argument as the ask shows it: bare when it is plain, else quoted.
func askQuote(a string) string {
	if a != "" && !strings.ContainsFunc(a, func(r rune) bool { return unicode.IsSpace(r) || r == '"' || r == '\'' }) {
		return a
	}
	return fmt.Sprintf("%q", a)
}

// askClean is s with every control, format and line-break character dropped, cut at max
// bytes on a rune boundary with an ellipsis.
func askClean(s string, max int) string {
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || r == '\u2028' || r == '\u2029' {
			return -1
		}
		return r
	}, strings.ToValidUTF8(s, ""))
	if len(s) <= max {
		return s
	}
	cut := max
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut] + "…"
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
// and a Text of the claim that names a project's file. A tool that is not check, or a check
// with no project's, is returned as it is.
func withAskText(t agenttool.Tool, ps map[string]project.Named) agenttool.Tool {
	if t.Name() != "check" || len(ps) == 0 || !agenttool.IsFactual(t) {
		return t
	}
	facts := func(ctx context.Context, args json.RawMessage) (agenttool.Facts, error) {
		f, _, err := agenttool.FactsOf(ctx, t, args)
		if err != nil {
			return f, err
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
