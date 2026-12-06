package toolrender

import (
	"fmt"
	"strings"

	"github.com/ChristopherDavenport/agentconsole/toolview"
	"github.com/ChristopherDavenport/agentconsole/view"
)

// ToolSearch is the renderer of agentkit's tool_search, which loads
// deferred tools (dax-toolsearch registers it): the query, and the tools
// it loaded, their names collapsed to a few.
func ToolSearch() toolview.Renderers {
	return toolview.Renderers{"tool_search": toolSearchRenderer{}}
}

// noMessage is what a conversation search that matched nothing returns.
const noMessage = "No message in another conversation matched."

// toolSearchRenderer shows a keyword search as its query and a "select:"
// load as the names it asks for; its result is the count of what loaded
// and one line a tool, collapsed to the first few.
type toolSearchRenderer struct{}

func (toolSearchRenderer) Head(c view.Call) (toolview.Line, bool) {
	a := parseArgs(c.Args)
	q := strings.TrimSpace(a.str("query"))
	if !fits(c.Schema, "query") || q == "" {
		return nil, false
	}
	if names, ok := strings.CutPrefix(q, "select:"); ok {
		return toolview.Line{toolview.S(toolview.Plain, "load "), toolview.S(toolview.Emphasis, strings.TrimSpace(names))}, true
	}
	return toolview.Line{toolview.S(toolview.Emphasis, fmt.Sprintf("%q", q))}, true
}

func (toolSearchRenderer) Body(c view.Call, expanded bool) ([]toolview.Line, bool) {
	if msg, failed := failure(c); failed {
		return errorLines(msg, expanded), true
	}
	if c.State != view.CallEnded {
		return nil, false
	}
	ls := lines(c.Output)
	if len(ls) == 0 {
		return nil, false
	}
	out := []toolview.Line{dim(clip(ls[0]))}
	rest := ls[1:]
	for i, l := range rest {
		if !expanded && i == collapsedLines {
			out = append(out, more(len(rest)-i))
			break
		}
		if !expanded {
			l = clip(l)
		}
		out = append(out, toolview.Line{toolview.S(toolview.Plain, l)})
	}
	return out, true
}

// sessionSearchRenderer shows conversation_search as its query and the
// roles and dates it was limited to; its result as the count the tool
// wrote, the messages when expanded.
type sessionSearchRenderer struct{}

func (sessionSearchRenderer) Head(c view.Call) (toolview.Line, bool) {
	a := parseArgs(c.Args)
	if !fits(c.Schema, "query") || a.str("query") == "" {
		return nil, false
	}
	head := toolview.Line{toolview.S(toolview.Emphasis, fmt.Sprintf("%q", a.str("query")))}
	if rs := strs(a, "roles"); len(rs) > 0 {
		head = append(head, toolview.S(toolview.Dim, " in "+strings.Join(rs, ", ")))
	}
	switch s, e := a.str("start_date"), a.str("end_date"); {
	case s != "" && e != "":
		head = append(head, toolview.S(toolview.Dim, " · "+s+" to "+e))
	case s != "":
		head = append(head, toolview.S(toolview.Dim, " · from "+s))
	case e != "":
		head = append(head, toolview.S(toolview.Dim, " · until "+e))
	}
	return head, true
}

func (sessionSearchRenderer) Body(c view.Call, expanded bool) ([]toolview.Line, bool) {
	if msg, failed := failure(c); failed {
		return errorLines(msg, expanded), true
	}
	if c.State != view.CallEnded {
		return nil, false
	}
	if strings.TrimSpace(c.Output) == noMessage {
		return []toolview.Line{dim("· nothing found")}, true
	}
	if expanded {
		return toolview.Text(toolview.Plain, c.Output), true
	}
	// The first line is the count; the matched messages follow.
	ls := lines(c.Output)
	if len(ls) == 0 {
		return nil, false
	}
	out := []toolview.Line{dim(clip(ls[0]))}
	if n := len(ls) - 1; n > 0 {
		out = append(out, more(n))
	}
	return out, true
}
