package toolrender

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/ChristopherDavenport/agentconsole/toolview"
	"github.com/ChristopherDavenport/agentconsole/view"
)

// ---- read

// readRenderer shows a read as its path and the lines asked for, and
// once it has ended the lines it read, all of them, on its line, but
// for a read of the whole file, which is its path alone. A
// short read of a part of a file, a piece a person can take in at a
// glance, shows what it read with its line numbers, so the transcript
// has what the agent is working with. A longer one says how much it
// read, and a read of a whole file says that, however short the file:
// the path already names what was read.
type readRenderer struct{ paths }

func (r readRenderer) Head(c view.Call) (toolview.Line, bool) {
	a := parseArgs(c.Args)
	if !fits(c.Schema, "path", "offset", "limit") || a.str("path") == "" {
		return nil, false
	}
	head := toolview.Line{toolview.S(toolview.Emphasis, r.show(a.str("path")))}
	// Once it has ended, the lines it read, whatever was asked for: one
	// a cap cut short names where it stopped. A read of the whole file
	// names none: the path is all of it, and the body says so.
	if first, last, ok := readRange(c); ok {
		if wholeRead(c) {
			return head, true
		}
		if first == last {
			return append(head, toolview.S(toolview.Dim, fmt.Sprintf(":%d", first))), true
		}
		return append(head, toolview.S(toolview.Dim, fmt.Sprintf(":%d-%d", first, last))), true
	}
	from, n := a.num("offset"), a.num("limit")
	switch {
	case a.num("tail") > 0:
		head = append(head, toolview.S(toolview.Dim, fmt.Sprintf(" tail %d", a.num("tail"))))
	case from > 0 && n > 0:
		head = append(head, toolview.S(toolview.Dim, fmt.Sprintf(":%d-%d", from, from+n-1)))
	case from > 0:
		head = append(head, toolview.S(toolview.Dim, fmt.Sprintf(":%d-", from)))
	case n > 0:
		head = append(head, toolview.S(toolview.Dim, fmt.Sprintf(":1-%d", n)))
	}
	return head, true
}

// numbered is a line read wrote: its number, a tab and the text.
var numbered = regexp.MustCompile(`^ *\d+\t`)

// readRange is the first and the last line an ended read read, by the
// numbers it wrote, and whether it read any.
func readRange(c view.Call) (first, last int, ok bool) {
	if c.State != view.CallEnded {
		return 0, 0, false
	}
	for _, l := range lines(c.Output) {
		if !numbered.MatchString(l) {
			continue
		}
		num, _, _ := strings.Cut(l, "\t")
		n, err := strconv.Atoi(strings.TrimSpace(num))
		if err != nil {
			continue
		}
		if !ok {
			first, ok = n, true
		}
		last = n
	}
	return first, last, ok
}

func (r readRenderer) Body(c view.Call, expanded bool) ([]toolview.Line, bool) {
	if msg, failed := failure(c); failed {
		return errorLines(msg, expanded), true
	}
	if c.State != view.CallEnded || expanded {
		return nil, false
	}
	n, note := 0, ""
	var shown [][2]string // the number and the text of a short read's lines
	for _, l := range lines(c.Output) {
		switch {
		case numbered.MatchString(l):
			n++
			if len(shown) <= shortRead {
				num, text, _ := strings.Cut(l, "\t")
				shown = append(shown, [2]string{strings.TrimSpace(num), text})
			}
		case strings.HasPrefix(l, "... ("):
			// "... (lines 1-80 of 392; use offset=81)" or the byte cap.
			note = " " + strings.TrimPrefix(l, "... ")
		case strings.HasPrefix(l, "("):
			// "(file has 12 lines; offset 40 is past the end)"
			return []toolview.Line{dim(clip(l))}, true
		}
	}
	if wholeRead(c) {
		// The head names no lines; the count says how much it is.
		return []toolview.Line{dim("· whole file, " + plural(n, "line", "lines"))}, true
	}
	if n == 0 || n > shortRead {
		return []toolview.Line{dim("· " + plural(n, "line", "lines") + clip(note))}, true
	}
	// The numbers share a column, the width of the last one.
	width := len(shown[len(shown)-1][0])
	out := make([]toolview.Line, 0, len(shown)+1)
	for _, s := range shown {
		// A tab is drawn as four columns, so the indentation reads.
		text := strings.ReplaceAll(s[1], "\t", "    ")
		out = append(out, toolview.Line{
			toolview.S(toolview.Dim, fmt.Sprintf("%*s  ", width, s[0])),
			toolview.Code(toolview.Dim, syntaxOf(parseArgs(c.Args).str("path")), clip(text)),
		})
	}
	if note != "" {
		out = append(out, dim("…"+clip(note)))
	}
	return out, true
}

// Loud keeps a read on the screen: a short one is the one whose lines
// are drawn, and the client would fold it away with the calls that say
// nothing.
func (readRenderer) Loud() bool { return true }

// wholeRead reports whether an ended read read its whole file: from the
// top, with lines and with no note of more behind them.
func wholeRead(c view.Call) bool {
	if c.State != view.CallEnded || parseArgs(c.Args).num("offset") > 1 {
		return false
	}
	any := false
	for _, l := range lines(c.Output) {
		if strings.HasPrefix(l, "... (") {
			return false
		}
		any = any || numbered.MatchString(l)
	}
	return any
}

// ---- write

// writeRenderer shows a write as its path and the size of the content,
// and the content as added lines: its start collapsed, as an edit's
// diff is cut, and all of it behind ctrl+o.
type writeRenderer struct{ paths }

func (r writeRenderer) Head(c view.Call) (toolview.Line, bool) {
	a := parseArgs(c.Args)
	if !fits(c.Schema, "path", "content") || a.str("path") == "" {
		return nil, false
	}
	head := toolview.Line{toolview.S(toolview.Emphasis, r.show(a.str("path")))}
	if _, ok := a.fields["content"]; ok {
		head = append(head, toolview.S(toolview.Dim, " ("+plural(len(lines(a.str("content"))), "line", "lines")+")"))
	}
	return head, true
}

// Loud keeps a write on the screen, and so what it wrote: its output, "wrote 120 bytes to
// x.go", is one line, and the client would fold it away with the calls
// that say nothing.
func (writeRenderer) Loud() bool { return true }

func (r writeRenderer) Body(c view.Call, expanded bool) ([]toolview.Line, bool) {
	var out []toolview.Line
	if msg, failed := failure(c); failed {
		out = errorLines(msg, expanded)
	}
	a := parseArgs(c.Args)
	if !a.complete {
		return out, out != nil
	}
	// "wrote 120 bytes to x.go" says nothing the head does not; what was
	// written is the content.
	content := lines(a.str("content"))
	for i, l := range content {
		if !expanded {
			if i == collapsedLines {
				out = append(out, more(len(content)-i))
				break
			}
			l = clip(l)
		}
		out = append(out, toolview.Line{toolview.S(toolview.Added, "+ "), toolview.Code(toolview.Added, syntaxOf(a.str("path")), l)})
	}
	return out, true
}

// ---- edit

// editRenderer shows an edit as its path and the lines it adds and
// removes, and the change as a diff, so an edit under a permission shows
// what it would do.
type editRenderer struct{ paths }

func (r editRenderer) Head(c view.Call) (toolview.Line, bool) {
	a := parseArgs(c.Args)
	if !fits(c.Schema, "path", "old_string", "new_string") || a.str("path") == "" {
		return nil, false
	}
	head := toolview.Line{toolview.S(toolview.Emphasis, r.show(a.str("path")))}
	if at := editedAt(c); at != "" {
		head = append(head, toolview.S(toolview.Dim, ":"+at))
	}
	if a.complete {
		added, removed := counts(diff(lines(a.str("old_string")), lines(a.str("new_string"))))
		head = append(head,
			toolview.S(toolview.Plain, " "),
			toolview.S(toolview.Added, fmt.Sprintf("+%d", added)),
			toolview.S(toolview.Plain, " "),
			toolview.S(toolview.Removed, fmt.Sprintf("−%d", removed)))
	}
	return head, true
}

// editedAtRE finds, in the first line of an edit's output, the lines
// the new text is on: "edited x.go: lines 3-5", "...: line 3" or
// "...: removed text at line 3".
var editedAtRE = regexp.MustCompile(`^edited .*: (?:lines? |removed text at line )(\d+(?:-\d+)?)$`)

// editedAt is the line or lines an ended edit's new text is on, as its
// output names them, or "" when it does not (an output of an older dax
// says only "edited x.go").
func editedAt(c view.Call) string {
	if c.State != view.CallEnded {
		return ""
	}
	first, _, _ := strings.Cut(c.Output, "\n")
	if m := editedAtRE.FindStringSubmatch(first); m != nil {
		return m[1]
	}
	return ""
}

// Loud keeps an edit on the screen, and so its diff: the client would
// fold it away with the calls that say little. The diff is drawn from
// the arguments; the numbered lines of the output are the model's.
func (editRenderer) Loud() bool { return true }

func (r editRenderer) Body(c view.Call, expanded bool) ([]toolview.Line, bool) {
	var out []toolview.Line
	if msg, failed := failure(c); failed {
		out = errorLines(msg, expanded)
		if !expanded {
			return out, true
		}
	}
	a := parseArgs(c.Args)
	if !a.complete {
		return out, out != nil
	}
	return append(out, diffLines(diff(lines(a.str("old_string")), lines(a.str("new_string"))), expanded, syntaxOf(a.str("path")))...), true
}

// ---- glob, grep, ls

// globRenderer shows a glob as its pattern and where, and what it found
// as a count.
type globRenderer struct{ paths }

func (r globRenderer) Head(c view.Call) (toolview.Line, bool) {
	a := parseArgs(c.Args)
	if !fits(c.Schema, "pattern", "path") || a.str("pattern") == "" {
		return nil, false
	}
	head := toolview.Line{toolview.S(toolview.Emphasis, a.str("pattern"))}
	if p := a.str("path"); p != "" && p != "." {
		head = append(head, toolview.S(toolview.Dim, " in "), toolview.S(toolview.Plain, r.show(p)))
	}
	return head, true
}

func (r globRenderer) Body(c view.Call, expanded bool) ([]toolview.Line, bool) {
	return counted(c, expanded, "(no files match)", "no files match", func(ls []string) string {
		return plural(len(ls), "file", "files")
	})
}

// grepRenderer shows a grep as its pattern, where and how, and what it
// found as matches and files.
type grepRenderer struct{ paths }

func (r grepRenderer) Head(c view.Call) (toolview.Line, bool) {
	a := parseArgs(c.Args)
	if !fits(c.Schema, "pattern", "path", "include", "ignore_case") || a.str("pattern") == "" {
		return nil, false
	}
	head := toolview.Line{toolview.S(toolview.Emphasis, "/"+a.str("pattern")+"/")}
	var where []string
	if p := a.str("path"); p != "" && p != "." {
		where = append(where, r.show(p))
	}
	// With path left out, the tool searches paths alone.
	for _, p := range strs(a, "paths") {
		where = append(where, r.show(p))
	}
	if len(where) > 0 {
		head = append(head, toolview.S(toolview.Dim, " in "), toolview.S(toolview.Plain, strings.Join(where, ", ")))
	}
	var how []string
	if inc := a.str("include"); inc != "" {
		how = append(how, inc)
	}
	if exc := a.str("exclude"); exc != "" {
		how = append(how, "not "+exc)
	}
	if a.flag("ignore_case") {
		how = append(how, "-i")
	}
	if m := a.str("output_mode"); m != "" && m != "content" {
		how = append(how, m)
	}
	before, after := grepContext(a)
	switch {
	case before > 0 && before == after:
		how = append(how, fmt.Sprintf("-C %d", before))
	default:
		if before > 0 {
			how = append(how, fmt.Sprintf("-B %d", before))
		}
		if after > 0 {
			how = append(how, fmt.Sprintf("-A %d", after))
		}
	}
	if len(how) > 0 {
		head = append(head, toolview.S(toolview.Dim, " ("+strings.Join(how, ", ")+")"))
	}
	return head, true
}

// grepContext is the lines a grep asked for before and after each
// match: context, with before and after over it, as the tool takes them.
func grepContext(a args) (before, after int) {
	before, after = a.num("context"), a.num("context")
	if _, ok := a.fields["before"]; ok {
		before = a.num("before")
	}
	if _, ok := a.fields["after"]; ok {
		after = a.num("after")
	}
	return before, after
}

// match is a line grep wrote: a path, a line number and the text;
// contextLine is a line around one: path-N-text.
var (
	match       = regexp.MustCompile(`^(.+?):\d+:`)
	contextLine = regexp.MustCompile(`^(.+?)-\d+-`)
	countLine   = regexp.MustCompile(`^(.+):(\d+)$`)
)

func (r grepRenderer) Body(c view.Call, expanded bool) ([]toolview.Line, bool) {
	if _, failed := failure(c); !failed && c.State == view.CallEnded && !expanded &&
		strings.HasPrefix(strings.TrimSpace(c.Output), "(no matches") {
		// "(no matches)", or with a hint on the pattern after it.
		return []toolview.Line{dim("· no matches")}, true
	}
	a := parseArgs(c.Args)
	before, after := grepContext(a)
	return counted(c, expanded, "(no matches)", "no matches", func(ls []string) string {
		files := map[string]bool{}
		n := 0
		switch a.str("output_mode") {
		case "files":
			return plural(len(ls), "file", "files")
		case "count":
			for _, l := range ls {
				if m := countLine.FindStringSubmatch(l); m != nil {
					k, _ := strconv.Atoi(m[2])
					files[m[1]] = true
					n += k
				}
			}
		default:
			for _, l := range ls {
				m := match.FindStringSubmatchIndex(l)
				if m == nil {
					continue
				}
				// With context asked for, a line is a context line when
				// its -N- comes before any :N:.
				if before+after > 0 {
					if cl := contextLine.FindStringSubmatchIndex(l); cl != nil && cl[1] <= m[1] {
						continue
					}
				}
				files[l[m[2]:m[3]]] = true
				n++
			}
		}
		return plural(n, "match", "matches") + " in " + plural(len(files), "file", "files")
	})
}

// lsRenderer shows an ls as its directories and pattern, and what they
// hold as a count.
type lsRenderer struct{ paths }

func (r lsRenderer) Head(c view.Call) (toolview.Line, bool) {
	if !fits(c.Schema, "path") {
		return nil, false
	}
	a := parseArgs(c.Args)
	if !a.complete {
		return nil, false
	}
	var where []string
	if p := a.str("path"); p != "" || len(strs(a, "paths")) == 0 {
		where = append(where, r.show(p))
	}
	for _, p := range strs(a, "paths") {
		where = append(where, r.show(p))
	}
	head := toolview.Line{toolview.S(toolview.Emphasis, strings.Join(where, ", "))}
	if pat := a.str("pattern"); pat != "" {
		head = append(head, toolview.S(toolview.Dim, " ("+pat+")"))
	}
	return head, true
}

func (r lsRenderer) Body(c view.Call, expanded bool) ([]toolview.Line, bool) {
	return counted(c, expanded, "(empty)", "empty", func(ls []string) string {
		entries, dirs := 0, 0
		for _, l := range ls {
			switch {
			case strings.HasSuffix(l, "/:"):
				dirs++
			case l == "", l == "(empty)", strings.HasPrefix(l, "(no entries match "):
			default:
				entries++
			}
		}
		if dirs > 1 {
			return plural(entries, "entry", "entries") + " in " + plural(dirs, "directory", "directories")
		}
		return plural(entries, "entry", "entries")
	})
}

// stopped is the note glob and grep end on when they hit their limit,
// and filled the one grep ends on when its output reached its cap.
var (
	stopped = regexp.MustCompile(`^\.\.\. \(stopped at (\d+) `)
	filled  = regexp.MustCompile(`^\.\.\. \(stopped after (\d+) KiB `)
)

// counted is the body of a search: the failure, or, ended and collapsed,
// none (the tool's text for nothing found) as the word for it, or what
// count says of the output's lines, with the limit when the search
// stopped at it. Expanded, the client shows the output.
func counted(c view.Call, expanded bool, nothing, none string, count func([]string) string) ([]toolview.Line, bool) {
	if msg, failed := failure(c); failed {
		return errorLines(msg, expanded), true
	}
	if c.State != view.CallEnded || expanded {
		return nil, false
	}
	if strings.TrimSpace(c.Output) == nothing {
		return []toolview.Line{dim("· " + none)}, true
	}
	ls := lines(c.Output)
	note := ""
	if n := len(ls); n > 0 {
		if m := stopped.FindStringSubmatch(ls[n-1]); m != nil {
			ls, note = ls[:n-1], " (stopped at "+m[1]+")"
		} else if m := filled.FindStringSubmatch(ls[n-1]); m != nil {
			ls, note = ls[:n-1], " (stopped at "+m[1]+" KiB)"
		}
		if n := len(ls); n > 0 && ls[n-1] == "" {
			ls = ls[:n-1]
		}
	}
	return []toolview.Line{dim("· " + count(ls) + note)}, true
}

// ---- bash

// bashRenderer shows a command as the command, and what it printed as a
// count when it succeeded and its last lines when it failed.
type bashRenderer struct{ paths }

// Bare makes the head `$ <command>` stand in for the tool's name on the
// collapsed line, so a call reads `○ $ ls` and not `○ bash $ ls`.
func (bashRenderer) Bare() bool { return true }

func (r bashRenderer) Head(c view.Call) (toolview.Line, bool) {
	a := parseArgs(c.Args)
	cmd := a.str("command")
	if !fits(c.Schema, "command", "timeout_seconds") || strings.TrimSpace(cmd) == "" {
		return nil, false
	}
	ls := lines(strings.TrimSpace(cmd))
	dir, first := cdPrefix(ls[0])
	head := toolview.Line{toolview.S(toolview.Dim, "$ "), toolview.S(toolview.Emphasis, first)}
	if dir != "" {
		head = append(head, toolview.S(toolview.Dim, " (in "+r.show(dir)+")"))
	}
	if len(ls) > 1 {
		head = append(head, toolview.S(toolview.Dim, fmt.Sprintf(" (+%d lines)", len(ls)-1)))
	}
	if t := a.num("timeout_seconds"); t > 0 {
		head = append(head, toolview.S(toolview.Dim, fmt.Sprintf(" (timeout %ds)", t)))
	}
	return head, true
}

// leadingCd is a command line's leading `cd DIR &&` or `cd DIR;`, DIR
// a plain word or one quoted whole, and what follows it.
var leadingCd = regexp.MustCompile(`^cd\s+("[^"$` + "`" + `\\]+"|'[^']+'|[A-Za-z0-9_./+:@~-]+)\s*(?:&&|;)\s*(\S.*)$`)

// cdPrefix splits a command line that starts by changing directory,
// `cd DIR && go test ./...`, into the directory, unquoted, and the rest,
// so a line can name the command it runs rather than cd. After several
// such cds dir is the last. dir is "" when line starts with none.
func cdPrefix(line string) (dir, rest string) {
	rest = strings.TrimSpace(line)
	for {
		m := leadingCd.FindStringSubmatch(rest)
		if m == nil {
			return dir, rest
		}
		d := m[1]
		if len(d) >= 2 && (d[0] == '"' || d[0] == '\'') {
			d = d[1 : len(d)-1]
		}
		if dir != "" && !strings.HasPrefix(d, "/") && !strings.HasPrefix(d, "~") {
			d = dir + "/" + d
		}
		dir, rest = d, m[2]
	}
}

// status is the last line bash writes: "[exit N]" or "[killed after D]".
var status = regexp.MustCompile(`^\[(exit (-?\d+)|killed after .+)\]$`)

func (bashRenderer) Body(c view.Call, expanded bool) ([]toolview.Line, bool) {
	switch c.State {
	case view.CallRunning:
		// The client shows what the command is printing.
		return nil, false
	case view.CallEnded:
	default:
		// Before it runs, a command of several lines shows the rest of
		// them: under a permission, what would run is read in full.
		a := parseArgs(c.Args)
		ls := lines(strings.TrimSpace(a.str("command")))
		if !a.complete || len(ls) < 2 {
			return nil, true
		}
		var out []toolview.Line
		for i, l := range ls[1:] {
			if !expanded && i == collapsedLines {
				out = append(out, more(len(ls)-1-i))
				break
			}
			out = append(out, toolview.Line{toolview.S(toolview.Emphasis, "  "+l)})
		}
		return out, true
	}
	ls := lines(c.Output)
	var m []string
	if len(ls) > 0 {
		m = status.FindStringSubmatch(ls[len(ls)-1])
	}
	if m == nil {
		// No status line: the tool failed before the command ran, or
		// this is not the output bash writes. A command that printed
		// "Error: …" and exited has its status line, so it is read
		// here only after that.
		if msg, failed := failure(c); failed {
			return errorLines(msg, expanded), true
		}
		return nil, false
	}
	return finished(ls[:len(ls)-1], nil, m[1], m[2] == "0", expanded), true
}

// finished draws a command's end: its output lines and its status label
// ("[exit N]", "[killed after D]"). Expanded, the output and the label
// under it; collapsed, a success as a count of lines and a failure as its
// label and last lines. note, when set, is a dim line that goes before the
// output where the output is shown.
func finished(ls []string, note []toolview.Line, label string, ok, expanded bool) []toolview.Line {
	if expanded {
		out := append(note[:len(note):len(note)], toolview.Text(toolview.Plain, strings.Join(ls, "\n"))...)
		role := toolview.Dim
		if !ok {
			role = toolview.Error
		}
		return append(out, toolview.Line{toolview.S(role, label)})
	}
	if ok {
		if len(ls) == 0 {
			return nil
		}
		return []toolview.Line{dim("· " + plural(len(ls), "line", "lines") + " (ctrl+o)")}
	}
	out := []toolview.Line{{toolview.S(toolview.Error, label)}}
	out = append(out, note...)
	if n := len(ls) - tailLines; n > 0 {
		out = append(out, dim(fmt.Sprintf("… %d lines before", n)))
		ls = ls[n:]
	}
	for _, l := range ls {
		out = append(out, toolview.Line{toolview.S(toolview.Plain, clip(l))})
	}
	return out
}

// ---- fork, and the task and explore calls of older records

// agentRenderer shows a sub-agent's call as the first line of its
// brief. Its report is the call's answer (toolview.Answerer): the
// client draws it as markdown under the call's line, its first lines
// while collapsed, with the calls the sub-agent made behind a count.
// A failed call has no answer, and its body reports the failure.
type agentRenderer struct{ props []string }

// Answer is the sub-agent's report, which is markdown; a failure, an
// empty report, or a background start (whose output is a receipt and
// not a report) declines, so Body draws the call.
func (r agentRenderer) Answer(c view.Call) (string, bool) {
	if c.Late != nil {
		return lateAnswer(c)
	}
	if _, failed := failure(c); failed || c.Failed || c.State != view.CallEnded || !fits(c.Schema, r.props...) {
		return "", false
	}
	if parseArgs(c.Args).flag(backgroundArg) {
		return "", false
	}
	return c.Output, strings.TrimSpace(c.Output) != ""
}

// backgroundArg is the argument that starts a sub-agent in the
// background (ext/agents' dispatch).
const backgroundArg = "background"

// backgroundID is the task id a background start's output names, as
// workspace-mcp's tools/taskguide.Started writes it: "… is running as
// task 3f2a. …". An ID that a remote server chose and that holds more
// than a plain word is written quoted.
var backgroundID = regexp.MustCompile(`is running as task ("(?:[^"\\]|\\.)*"|\S+?)\.(?:\s|$)`)

func (r agentRenderer) Head(c view.Call) (toolview.Line, bool) {
	a := parseArgs(c.Args)
	in := strings.TrimSpace(a.str("input"))
	if !fits(c.Schema, r.props...) || in == "" {
		return nil, false
	}
	head := toolview.Line{toolview.S(toolview.Emphasis, clipTo(lines(in)[0], headRunes))}
	var how []string
	if ctx := a.str("context"); ctx == "fork" {
		how = append(how, "fork")
	}
	if ts, ok := a.fields["tools"].([]any); ok && len(ts) > 0 {
		// The tools a call gives its sub-agent in place of the default.
		how = append(how, toolList(ts))
	}
	switch m := a.str("model"); m {
	case "", "subagent":
	case "main":
		how = append(how, "main model")
	default:
		// A model the call names by its id, shown as foreign text.
		how = append(how, "model "+clipTo(m, modelRunes))
	}
	if strings.TrimSpace(a.str("instructions")) != "" {
		// The call wrote the sub-agent's own prompt (task's
		// instructions, while it was a tool); the text is in the expanded
		// call's arguments.
		how = append(how, "instructions given")
	}
	if a.flag(backgroundArg) {
		how = append(how, "background")
	}
	if len(how) > 0 {
		head = append(head, toolview.S(toolview.Dim, " ("+strings.Join(how, ", ")+")"))
	}
	return head, true
}

func (r agentRenderer) Body(c view.Call, expanded bool) ([]toolview.Line, bool) {
	if c.Late != nil {
		return lateBody(c, expanded)
	}
	if msg, failed := failure(c); failed {
		return errorLines(msg, expanded), true
	}
	if c.State == view.CallEnded && parseArgs(c.Args).flag(backgroundArg) {
		// The call returned at once with the sub-agent's id; its answer
		// comes later, as a message. Its id is what the model and the
		// person use to find it again.
		m := backgroundID.FindStringSubmatch(c.Output)
		if m == nil {
			return []toolview.Line{dim("started in the background")}, true
		}
		return []toolview.Line{{toolview.S(toolview.Dim, "↗ "), toolview.S(toolview.Emphasis, m[1]), toolview.S(toolview.Dim, " in background")}}, true
	}
	if c.State != view.CallEnded || expanded {
		return nil, false
	}
	var ls []string
	for _, l := range lines(c.Output) {
		if strings.TrimSpace(l) != "" {
			ls = append(ls, l)
		}
	}
	var out []toolview.Line
	for i, l := range ls {
		if i == reportLines {
			out = append(out, more(len(ls)-i))
			break
		}
		out = append(out, toolview.Line{toolview.S(toolview.Plain, clip(l))})
	}
	return out, true
}

// backgroundRow is one line of a list the tools write, and a process's
// report's first line: "[id] state: what".
var backgroundRow = regexp.MustCompile(`^\[([^\]]+)\] ([^:]+): (.*)$`)

// tableRow is one line of a list the tools write as "[id] state: what":
// the id, the state as the tool wrote it (elapsed time included), and
// what the item is (a brief, a command).
type tableRow struct{ id, state, what string }

// parseTable reads each of ls as a tableRow; ok is false when one is not
// a row.
func parseTable(ls []string) (rows []tableRow, ok bool) {
	for _, l := range ls {
		m := backgroundRow.FindStringSubmatch(l)
		if m == nil {
			return nil, false
		}
		rows = append(rows, tableRow{m[1], m[2], m[3]})
	}
	return rows, true
}

// drawTable draws rows as a table: the ids and the states in columns as
// wide as the widest, what each item is clipped to a line. Collapsed, a
// table past collapsedLines rows counts the rest.
func drawTable(rows []tableRow, expanded bool) []toolview.Line {
	idw, statew := 0, 0
	for _, r := range rows {
		idw = max(idw, utf8.RuneCountInString(r.id))
		statew = max(statew, utf8.RuneCountInString(r.state))
	}
	var out []toolview.Line
	for i, r := range rows {
		if !expanded && i == collapsedLines {
			out = append(out, more(len(rows)-i))
			break
		}
		out = append(out, toolview.Line{
			toolview.S(toolview.Emphasis, padRight(r.id, idw)+"  "),
			toolview.S(toolview.Dim, padRight(r.state, statew)+"  "),
			toolview.S(toolview.Plain, clip(r.what)),
		})
	}
	return out
}

// padRight is s padded with spaces to n runes.
func padRight(s string, n int) string {
	if k := n - utf8.RuneCountInString(s); k > 0 {
		return s + strings.Repeat(" ", k)
	}
	return s
}

// ---- dax-a2a's peers

// peerRenderer shows a call to a remote agent as the first line of the
// request, and the answer's first lines once it ends. A call that ended
// with the agent asking for input shows the question, which the model
// reads, rather than as a failure.
type peerRenderer struct{}

// needsInput is how tools/a2a's InputRequiredError begins.
const needsInput = "the agent needs more input"

// endedWaiting is what the first line of a result that is the agent's
// question says (tools/a2a); the lines after it, each marked "  | ", are
// the agent's words.
const endedWaiting = "ended its turn waiting for a reply."

// waitingQuestion is the agent's words in c's result, when the result is
// its question.
func waitingQuestion(c view.Call) (string, bool) {
	all := lines(c.Output)
	if len(all) == 0 || !strings.HasPrefix(all[0], `[agent "`) || !strings.Contains(all[0], endedWaiting) {
		return "", false
	}
	var said []string
	for _, l := range all[1:] {
		if rest, ok := strings.CutPrefix(l, "  | "); ok {
			said = append(said, rest)
		}
	}
	return strings.Join(said, "\n"), true
}

func (peerRenderer) Head(c view.Call) (toolview.Line, bool) {
	return agentRenderer{props: []string{"input"}}.Head(c)
}

// Answer is a late answer as markdown; an ordinary call's answer is drawn
// as lines by Body.
func (peerRenderer) Answer(c view.Call) (string, bool) {
	if c.Late == nil {
		return "", false
	}
	return lateAnswer(c)
}

func (peerRenderer) Body(c view.Call, expanded bool) ([]toolview.Line, bool) {
	if c.Late != nil {
		return lateBody(c, expanded)
	}
	if msg, failed := failure(c); failed {
		if q, ok := strings.CutPrefix(msg, needsInput); ok {
			q = strings.TrimSpace(strings.TrimPrefix(q, ":"))
			if q == "" || strings.HasPrefix(q, "before it can continue") {
				return []toolview.Line{dim("asks for more input")}, true
			}
			return asks(q, expanded), true
		}
	} else if q, ok := waitingQuestion(c); ok {
		if q == "" {
			return []toolview.Line{dim("asks for more input")}, true
		}
		return asks(q, expanded), true
	}
	return agentRenderer{props: []string{"input"}}.Body(c, expanded)
}

// asks is a peer's question q as a call's body.
func asks(q string, expanded bool) []toolview.Line {
	out := []toolview.Line{{toolview.S(toolview.Dim, "asks: "), toolview.S(toolview.Emphasis, clip(lines(q)[0]))}}
	if rest := lines(q)[1:]; len(rest) > 0 {
		if !expanded {
			return append(out, more(len(rest)))
		}
		for _, l := range rest {
			out = append(out, toolview.Line{toolview.S(toolview.Plain, l)})
		}
	}
	return out
}

// backgroundRenderer draws the background tool's call: a start as its
// command line as bash's head draws one; list as a table of the
// processes; output and stop as the process's state and the new output
// it returned, with the command and the bytes read in the head.
type backgroundRenderer struct{}

// Bare: every head names the tool itself ("background $ ls",
// "background stop 3"), so the client's name before it would say it twice.
func (backgroundRenderer) Bare() bool { return true }

func (backgroundRenderer) Head(c view.Call) (toolview.Line, bool) {
	a := parseArgs(c.Args)
	action := a.str("action")
	// The model is offered start alone (no id): a start needs no more.
	props := []string{"action", "command", "id"}
	if action == "start" {
		props = props[:2]
	}
	if !fits(c.Schema, props...) || action == "" {
		return nil, false
	}
	switch action {
	case "start":
		ls := lines(strings.TrimSpace(a.str("command")))
		return toolview.Line{toolview.S(toolview.Dim, "background $ "), toolview.S(toolview.Emphasis, ls[0])}, true
	case "output", "wait", "stop":
		head := toolview.Line{toolview.S(toolview.Dim, "background "), toolview.S(toolview.Emphasis, fmt.Sprintf("%s %d", action, a.num("id")))}
		if r, ok := reported(c); ok {
			head = append(head, toolview.S(toolview.Dim, " · "+clipTo(r.command, headRunes)),
				toolview.S(toolview.Dim, fmt.Sprintf(" (%d bytes)", r.read())))
		}
		return head, true
	}
	return toolview.Line{toolview.S(toolview.Dim, "background "), toolview.S(toolview.Emphasis, action)}, true
}

func (backgroundRenderer) Body(c view.Call, expanded bool) ([]toolview.Line, bool) {
	if c.Late != nil {
		if parseArgs(c.Args).str("action") != "start" {
			return nil, false
		}
		return processEnd(c, expanded)
	}
	if msg, failed := failure(c); failed {
		return errorLines(msg, expanded), true
	}
	if c.State != view.CallEnded {
		return nil, false
	}
	switch parseArgs(c.Args).str("action") {
	case "list":
		return processList(c.Output, expanded)
	case "output", "wait", "stop":
		r, ok := reported(c)
		if !ok {
			return nil, false
		}
		return r.body(expanded), true
	}
	return nil, false
}

// processList draws the list of processes as a table of id, state and
// command; ok is false for output that is not the list.
func processList(out string, expanded bool) ([]toolview.Line, bool) {
	ls := lines(out)
	if len(ls) == 0 || (len(ls) == 1 && ls[0] == "no processes") {
		return []toolview.Line{dim("no processes")}, true
	}
	rows, ok := parseTable(ls)
	if !ok {
		return nil, false
	}
	return drawTable(rows, expanded), true
}

// The notes a report ends or begins with, as the tool writes them.
const (
	noNewOutput = "[no new output]"
	unendedNote = "[stopped, but the workspace did not say it ended]"
)

// stillRunning is wait's note that its time passed with the process
// still running.
var stillRunning = regexp.MustCompile(`^\[still running after \d+s; .*\]$`)

// leftOut is a report's note that the first bytes of its new output were
// left out; the count is the first group.
var leftOut = regexp.MustCompile(`^\[(\d+) bytes of new output left out; the last \d+ follow\]$`)

// processReport is a process's report as output, wait and stop write it: its
// state line, then the new output it returned.
type processReport struct {
	id, state, command string
	left               int      // bytes of new output left out before text
	text               []string // the new output shown
	unended            bool     // stop's note that the process did not end
	waiting            string   // wait's note that the process still runs
}

// reported reads the report of an output, wait or stop call that ended; ok is
// false for any other output.
func reported(c view.Call) (processReport, bool) {
	if c.State != view.CallEnded {
		return processReport{}, false
	}
	ls := lines(c.Output)
	if len(ls) == 0 {
		return processReport{}, false
	}
	m := backgroundRow.FindStringSubmatch(ls[0])
	if m == nil {
		return processReport{}, false
	}
	r := processReport{id: m[1], state: m[2], command: m[3]}
	ls = ls[1:]
	if n := len(ls); n > 0 && ls[n-1] == unendedNote {
		r.unended = true
		ls = ls[:n-1]
	}
	if n := len(ls); n > 0 && stillRunning.MatchString(ls[n-1]) {
		r.waiting = ls[n-1]
		ls = ls[:n-1]
	}
	if len(ls) == 1 && ls[0] == noNewOutput {
		return r, true
	}
	if len(ls) > 0 {
		if cut := leftOut.FindStringSubmatch(ls[0]); cut != nil {
			r.left, _ = strconv.Atoi(cut[1])
			ls = ls[1:]
		}
	}
	r.text = ls
	return r, true
}

// read is the bytes of new output the call returned: those left out and
// those shown.
func (r processReport) read() int {
	return r.left + len(strings.Join(r.text, "\n"))
}

// body draws what a report returned: its state, the bytes left out, and
// the output shown, the newest lines alone when collapsed.
func (r processReport) body(expanded bool) []toolview.Line {
	out := []toolview.Line{dim(r.state)}
	if r.left > 0 {
		out = append(out, dim(fmt.Sprintf("… %d bytes left out", r.left)))
	}
	if len(r.text) == 0 && r.left == 0 {
		out = append(out, dim("no new output"))
	}
	if !expanded && len(r.text) > tailLines {
		out = append(out, more(len(r.text)-tailLines))
		r.text = r.text[len(r.text)-tailLines:]
	}
	for _, l := range r.text {
		if expanded {
			out = append(out, toolview.Line{toolview.S(toolview.Plain, l)})
		} else {
			out = append(out, toolview.Line{toolview.S(toolview.Plain, clip(l))})
		}
	}
	if r.unended {
		out = append(out, dim(unendedNote))
	}
	if r.waiting != "" {
		out = append(out, dim(r.waiting))
	}
	return out
}
