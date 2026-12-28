package toolrender

import (
	"regexp"
	"strconv"
	"strings"

	"github.com/ChristopherDavenport/agentconsole/toolview"
	"github.com/ChristopherDavenport/agentconsole/view"
)

// Tasks is the renderer of dax-tasks' tasks: a line for each task that runs, what
// it is about first and its id last, where the model reads the id first.
func Tasks() toolview.Renderers {
	return toolview.Renderers{"tasks": tasksRenderer{}}
}

type tasksRenderer struct{}

// taskRow is a task's line of the list: its short id, how long it runs, and what
// follows.
var taskRow = regexp.MustCompile(`^  ("(?:[^"\\]|\\.)*"|\S+)  (?: *(\d+(?:s|m|h\d\dm))  )?(.*)$`)

// quotedText is a value of another's in a line.
var quotedText = regexp.MustCompile(`"(?:[^"\\]|\\.)*"`)

func (tasksRenderer) Head(c view.Call) (toolview.Line, bool) {
	ls := lines(strings.TrimRight(c.Output, "\n"))
	if c.State != view.CallEnded || c.Failed || !listsTasks(ls) {
		return nil, false
	}
	return dim(ls[0]), true
}

// listsTasks says a list is of this form: an older one, a line a task from its
// first, is drawn as the client does.
func listsTasks(ls []string) bool {
	return len(ls) > 0 && (ls[0] == "no tasks" || ls[0] == "nothing is running" || strings.HasSuffix(ls[0], " running"))
}

func (tasksRenderer) Body(c view.Call, expanded bool) ([]toolview.Line, bool) {
	ls := lines(strings.TrimRight(c.Output, "\n"))
	if c.State != view.CallEnded || c.Failed || !listsTasks(ls) {
		return nil, false
	}
	var out []toolview.Line
	for i, l := range ls[1:] {
		if !expanded && i == collapsedLines && len(ls)-1 > collapsedLines+1 {
			return append(out, more(len(ls)-1-i)), true
		}
		m := taskRow.FindStringSubmatch(l)
		if m == nil {
			out = append(out, dim(l))
			continue
		}
		what, rest, _ := strings.Cut(m[3], "  ")
		row := toolview.Line{toolview.S(toolview.Plain, clip(asIs(what)))}
		for _, s := range []string{m[2], asIs(rest), asIs(m[1])} {
			if s != "" {
				row = append(row, toolview.S(toolview.Dim, " · "+clip(s)))
			}
		}
		out = append(out, row)
	}
	return out, true
}

// asIs is s with its quoted values as they are, on one line.
func asIs(s string) string {
	return quotedText.ReplaceAllStringFunc(s, func(q string) string {
		if u, err := strconv.Unquote(q); err == nil {
			return strings.Join(strings.Fields(u), " ")
		}
		return q
	})
}
