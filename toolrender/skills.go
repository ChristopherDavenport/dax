package toolrender

import (
	"fmt"
	"strings"

	"github.com/ChristopherDavenport/agentconsole/toolview"
	"github.com/ChristopherDavenport/agentconsole/view"
)

// Skills are the renderers of dax-skills' tools: the skill tool as the
// skill it read and the file of it, and skill_manage as the skill it
// writes or deletes.
func Skills() toolview.Renderers {
	return toolview.Renderers{
		"skill":        skillRenderer{},
		"skill_manage": skillManageRenderer{},
	}
}

// skillRenderer shows a read of a skill as its name, and the file read
// when it is not the instructions. Collapsed, the first line of what it
// read and a count of the rest; expanded, all of it.
type skillRenderer struct{}

func (skillRenderer) Head(c view.Call) (toolview.Line, bool) {
	a := parseArgs(c.Args)
	if !fits(c.Schema, "name") || a.str("name") == "" {
		return nil, false
	}
	head := toolview.Line{toolview.S(toolview.Emphasis, a.str("name"))}
	if p := a.str("path"); p != "" {
		head = append(head, toolview.S(toolview.Dim, " · "+p))
	}
	return head, true
}

func (skillRenderer) Body(c view.Call, expanded bool) ([]toolview.Line, bool) {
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
	if expanded {
		return toolview.Text(toolview.Plain, c.Output), true
	}
	out := []toolview.Line{{toolview.S(toolview.Plain, clip(ls[0]))}}
	if n := len(ls) - 1; n > 0 {
		out = append(out, more(n))
	}
	return out, true
}

// skillManageRenderer shows a write or a delete of a learned skill as
// the action and the skill's name, and its size. The client keeps the
// tool's one-line result, since a write is loud; expanded, a write shows
// the description and the instructions it wrote.
type skillManageRenderer struct{}

func (skillManageRenderer) Loud() bool { return true }

func (skillManageRenderer) Head(c view.Call) (toolview.Line, bool) {
	a := parseArgs(c.Args)
	action := a.str("action")
	if !fits(c.Schema, "action", "name") || action == "" || a.str("name") == "" {
		return nil, false
	}
	head := toolview.Line{toolview.S(toolview.Plain, action+" "), toolview.S(toolview.Emphasis, a.str("name"))}
	if (action == "create" || action == "update") && a.complete {
		head = append(head, toolview.S(toolview.Dim, fmt.Sprintf(" (%d bytes)", len(a.str("instructions")))))
	}
	return head, true
}

func (skillManageRenderer) Body(c view.Call, expanded bool) ([]toolview.Line, bool) {
	if msg, failed := failure(c); failed {
		return errorLines(msg, expanded), true
	}
	if c.State != view.CallEnded || !expanded {
		return nil, false
	}
	a := parseArgs(c.Args)
	var out []toolview.Line
	if d := strings.TrimSpace(a.str("description")); d != "" {
		out = append(out, toolview.Text(toolview.Dim, d)...)
	}
	if in := strings.TrimSpace(a.str("instructions")); in != "" {
		out = append(out, toolview.Text(toolview.Plain, in)...)
	}
	if out == nil {
		return nil, false
	}
	return out, true
}
