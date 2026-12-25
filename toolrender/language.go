package toolrender

import (
	"cmp"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/ChristopherDavenport/agentconsole/toolview"
	"github.com/ChristopherDavenport/agentconsole/view"
)

// Language are the renderers of dax-language's tools: a query as the place it
// asks about (definition a.go:12:5, hover a.go:12 Hello, rename a.go:12 Hello →
// World, symbols "Steer", diagnostics a.go) and language_server as its action and
// the server (start go .); the result as its first line and a count of the rest,
// all of it expanded, a failure as its message.
func Language(dir string) toolview.Renderers {
	p := paths{dir: dir}
	rs := toolview.Renderers{"language_server": languageServerRenderer{}}
	for _, t := range []string{"definition", "references", "hover", "rename"} {
		rs[t] = queryRenderer{tool: t, p: p}
	}
	rs["symbols"] = symbolsRenderer{p}
	rs["diagnostics"] = diagnosticsRenderer{p}
	return rs
}

// firstLineBody is the body of a call whose result is text: a failure's
// message, else the result's first line and a count of the lines after it, and
// all of it expanded.
func firstLineBody(c view.Call, expanded bool) ([]toolview.Line, bool) {
	if msg, failed := failure(c); failed {
		return errorLines(msg, expanded), true
	}
	if c.State != view.CallEnded {
		return nil, false
	}
	if expanded {
		return toolview.Text(toolview.Plain, c.Output), true
	}
	ls := lines(c.Output)
	if len(ls) == 0 {
		return []toolview.Line{dim("· nothing")}, true
	}
	out := []toolview.Line{{toolview.S(toolview.Plain, clip(ls[0]))}}
	if len(ls) > 1 {
		out = append(out, more(len(ls)-1))
	}
	return out, true
}

// place is "file:line:col", "file:line symbol" or "file:line", as a call gave.
func place(p paths, a args) string {
	s := p.show(a.str("file"))
	if n := a.num("line"); n > 0 {
		s += fmt.Sprintf(":%d", n)
	}
	switch {
	case a.num("column") > 0:
		s += fmt.Sprintf(":%d", a.num("column"))
	case a.str("symbol") != "":
		s += " " + clipTo(a.str("symbol"), 40)
	}
	return s
}

type queryRenderer struct {
	tool string
	p    paths
}

func (r queryRenderer) Head(c view.Call) (toolview.Line, bool) {
	a := parseArgs(c.Args)
	if !fits(c.Schema, "file", "line") || a.str("file") == "" {
		return nil, false
	}
	head := toolview.Line{toolview.S(toolview.Plain, r.tool+" "), toolview.S(toolview.Emphasis, place(r.p, a))}
	if n := a.str("new_name"); r.tool == "rename" && n != "" {
		head = append(head, toolview.S(toolview.Dim, " → "+clipTo(n, 40)))
	}
	return head, true
}

func (queryRenderer) Body(c view.Call, expanded bool) ([]toolview.Line, bool) {
	return firstLineBody(c, expanded)
}

type symbolsRenderer struct{ p paths }

func (r symbolsRenderer) Head(c view.Call) (toolview.Line, bool) {
	a := parseArgs(c.Args)
	switch {
	case !fits(c.Schema, "file", "query"):
		return nil, false
	case a.str("file") != "":
		return toolview.Line{toolview.S(toolview.Plain, "symbols "), toolview.S(toolview.Emphasis, r.p.show(a.str("file")))}, true
	case a.str("query") != "":
		return toolview.Line{toolview.S(toolview.Plain, "symbols "), toolview.S(toolview.Emphasis, fmt.Sprintf("%q", clipTo(a.str("query"), 60)))}, true
	}
	return nil, false
}

func (symbolsRenderer) Body(c view.Call, expanded bool) ([]toolview.Line, bool) {
	return firstLineBody(c, expanded)
}

type diagnosticsRenderer struct{ p paths }

func (r diagnosticsRenderer) Head(c view.Call) (toolview.Line, bool) {
	a := parseArgs(c.Args)
	if !fits(c.Schema, "file") {
		return nil, false
	}
	head := toolview.Line{toolview.S(toolview.Plain, "diagnostics")}
	if f := a.str("file"); f != "" {
		head = append(head, toolview.S(toolview.Plain, " "), toolview.S(toolview.Emphasis, r.p.show(f)))
	}
	return head, true
}

func (diagnosticsRenderer) Body(c view.Call, expanded bool) ([]toolview.Line, bool) {
	return firstLineBody(c, expanded)
}

type languageServerRenderer struct{}

func (languageServerRenderer) Head(c view.Call) (toolview.Line, bool) {
	a := parseArgs(c.Args)
	if !fits(c.Schema, "action") || a.str("action") == "" {
		return nil, false
	}
	words := []string{a.str("action")}
	if eco := a.str("ecosystem"); eco != "" {
		dir := a.str("dir")
		if dir == "" {
			dir = "."
		}
		words = append(words, eco, dir)
	}
	return toolview.Line{toolview.S(toolview.Plain, "language_server "), toolview.S(toolview.Emphasis, strings.Join(words, " "))}, true
}

func (languageServerRenderer) Body(c view.Call, expanded bool) ([]toolview.Line, bool) {
	return firstLineBody(c, expanded)
}

// Checks are the renderers of dax-check's tools: check as its name and, once it
// ended, its state (failed in the error style; and not definitive when it ran in
// place), check_status as each check's last run and whether the tree is still
// its tree, check_output as the run and command it reads and the first line and
// count of the output.
func Checks() toolview.Renderers {
	return toolview.Renderers{"check": checkRenderer{}, "check_status": checkStatusRenderer{}, "check_output": checkOutputRenderer{}}
}

type checkRenderer struct{}

func (checkRenderer) Head(c view.Call) (toolview.Line, bool) {
	a := parseArgs(c.Args)
	if !fits(c.Schema, "name") || a.str("name") == "" {
		return nil, false
	}
	return toolview.Line{toolview.S(toolview.Plain, "check "), toolview.S(toolview.Emphasis, clipTo(a.str("name"), 40))}, true
}

func (checkRenderer) Body(c view.Call, expanded bool) ([]toolview.Line, bool) {
	if msg, failed := failure(c); failed {
		return errorLines(msg, expanded), true
	}
	if c.State != view.CallEnded {
		return nil, false
	}
	var r struct {
		Check      string `json:"check"`
		Run        int    `json:"run"`
		State      string `json:"state"`
		Definitive *bool  `json:"definitive"`
		// NotDefinitive is why a run is not proof of its tree, when it says.
		NotDefinitive string `json:"not_definitive"`
		// Services are the services the run had, its own instances.
		Services []struct {
			Name        string `json:"name"`
			State       string `json:"state"`
			ExitCode    *int   `json:"exit_code"`
			OutOfMemory bool   `json:"out_of_memory"`
		} `json:"services"`
		// Tests is what the check's reader made of its output, when it has one.
		Tests *struct {
			Passed      int      `json:"passed"`
			Failed      int      `json:"failed"`
			Skipped     int      `json:"skipped"`
			Missing     []string `json:"missing"`
			MoreMissing int      `json:"more_missing"`
			// SkippedUnexpectedly are the person's tests reported skipped with no skip in their own body.
			SkippedUnexpectedly []string `json:"skipped_unexpectedly"`
			MoreSkipped         int      `json:"more_skipped"`
			Failures            []struct {
				Package string `json:"package"`
				Test    string `json:"test"`
			} `json:"failures"`
		} `json:"tests"`
	}
	if json.Unmarshal([]byte(c.Output), &r) != nil || r.State == "" {
		// A check that runs as a task answers in a sentence, until it ends.
		return firstLineBody(c, expanded)
	}
	text := fmt.Sprintf("%s: %s", clipTo(r.Check, 40), clipTo(r.State, 20))
	if r.Run > 0 {
		text += fmt.Sprintf(" (run %d)", r.Run)
	}
	if t := r.Tests; t != nil && t.Passed+t.Failed+t.Skipped+len(t.Missing)+len(t.SkippedUnexpectedly) > 0 {
		text = fmt.Sprintf("%s %s:", clipTo(r.Check, 40), clipTo(r.State, 20))
		if t.Failed > 0 {
			text += fmt.Sprintf(" %d failed,", t.Failed)
		}
		text += fmt.Sprintf(" %d passed", t.Passed)
		if t.Skipped > 0 {
			text += fmt.Sprintf(", %d skipped", t.Skipped)
		}
		if n := len(t.Missing) + t.MoreMissing; n > 0 {
			text += fmt.Sprintf(", %d did not run", n)
		}
		if n := len(t.SkippedUnexpectedly) + t.MoreSkipped; n > 0 {
			text += fmt.Sprintf(", %d skipped unexpectedly", n)
		}
		var names []string
		for _, f := range t.Failures {
			if len(names) == 3 {
				break
			}
			// A package that did not build, or a binary that ended early, has no test.
			names = append(names, clipTo(cmp.Or(f.Test, f.Package), 60))
		}
		if len(names) > 0 {
			text += ": " + strings.Join(names, ", ")
		}
	}
	if r.Definitive != nil && !*r.Definitive {
		text += ", not definitive"
		if r.NotDefinitive != "" {
			text += ": " + clipTo(spaced(r.NotDefinitive), 100)
		}
	}
	style := toolview.Dim
	if r.State != "passed" {
		style = toolview.Error
	}
	out := []toolview.Line{{toolview.S(style, text)}}
	if sl := servicesLine(r.Services); sl != "" {
		out = append(out, dim(sl))
	}
	if expanded {
		out = append(out, toolview.Text(toolview.Plain, c.Output)...)
	}
	return out, true
}

type checkStatusRenderer struct{}

func (checkStatusRenderer) Head(c view.Call) (toolview.Line, bool) {
	if !fits(c.Schema) {
		return nil, false
	}
	return toolview.Line{toolview.S(toolview.Plain, "check_status")}, true
}

func (checkStatusRenderer) Body(c view.Call, expanded bool) ([]toolview.Line, bool) {
	if msg, failed := failure(c); failed {
		return errorLines(msg, expanded), true
	}
	if c.State != view.CallEnded {
		return nil, false
	}
	var r struct {
		Checks []struct {
			Check string `json:"check"`
			// Origin says where a check not in the config comes from ("from workspace.md ...").
			Origin  string `json:"origin"`
			Running bool   `json:"running"`
			LastRun *struct {
				Run           int    `json:"run"`
				State         string `json:"state"`
				TreeIsRun     string `json:"tree_is_run"`
				Definitive    *bool  `json:"definitive"`
				NotDefinitive string `json:"not_definitive"`
			} `json:"last_run"`
		} `json:"checks"`
	}
	if json.Unmarshal([]byte(c.Output), &r) != nil || r.Checks == nil {
		return firstLineBody(c, expanded)
	}
	var out []toolview.Line
	for _, k := range r.Checks {
		text := clipTo(k.Check, 40) + ": "
		switch {
		case k.LastRun == nil:
			text += "not run"
		default:
			text += fmt.Sprintf("%s (run %d), tree is the run's: %s", clipTo(k.LastRun.State, 20), k.LastRun.Run, clipTo(k.LastRun.TreeIsRun, 20))
		}
		if k.LastRun != nil && k.LastRun.Definitive != nil && !*k.LastRun.Definitive {
			text += ", not definitive"
			if k.LastRun.NotDefinitive != "" {
				text += ": " + clipTo(spaced(k.LastRun.NotDefinitive), 100)
			}
		}
		if k.Running {
			text += ", running"
		}
		if k.Origin != "" {
			text += " [" + clipTo(spaced(k.Origin), 120) + "]"
		}
		out = append(out, dim(text))
	}
	if expanded {
		out = append(out, toolview.Text(toolview.Plain, c.Output)...)
	}
	return out, true
}

type checkOutputRenderer struct{}

func (checkOutputRenderer) Head(c view.Call) (toolview.Line, bool) {
	a := parseArgs(c.Args)
	if !fits(c.Schema, "run", "step", "command") || a.num("run") == 0 {
		return nil, false
	}
	return toolview.Line{toolview.S(toolview.Plain, "check_output "), toolview.S(toolview.Emphasis, fmt.Sprintf("%d %s %d", a.num("run"), clipTo(a.str("step"), 10), a.num("command")))}, true
}

func (checkOutputRenderer) Body(c view.Call, expanded bool) ([]toolview.Line, bool) {
	if msg, failed := failure(c); failed {
		return errorLines(msg, expanded), true
	}
	if c.State != view.CallEnded {
		return nil, false
	}
	var r struct {
		Expired bool   `json:"expired"`
		Why     string `json:"why"`
		Output  string `json:"output"`
	}
	if json.Unmarshal([]byte(c.Output), &r) != nil {
		return firstLineBody(c, expanded)
	}
	if r.Expired {
		return []toolview.Line{dim("· expired: " + clipTo(r.Why, 100))}, true
	}
	if expanded {
		return toolview.Text(toolview.Plain, r.Output), true
	}
	ls := lines(r.Output)
	if len(ls) == 0 {
		return []toolview.Line{dim("· no output")}, true
	}
	out := []toolview.Line{{toolview.S(toolview.Plain, clip(ls[0]))}}
	if len(ls) > 1 {
		out = append(out, more(len(ls)-1))
	}
	return out, true
}

// oneLine is s with its white space, line breaks included, made single spaces.
func spaced(s string) string { return strings.Join(strings.Fields(view.Clean(s)), " ") }
