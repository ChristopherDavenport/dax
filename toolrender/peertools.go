package toolrender

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/ChristopherDavenport/agentconsole/toolview"
	"github.com/ChristopherDavenport/agentconsole/view"
)

// ---- dax-a2a's agent_create, agent_close and agents

// createdTools is the tool list agent_create's output names: "It runs flash with
// the tools read, grep. …".
var createdTools = regexp.MustCompile(`(?m)^It runs \S+ with the tools (.*?)\.(?:\s|$)`)

// createRenderer draws an agent_create call: the agent's name, then its
// model and tools as the call gave them (or the count of the tools the
// output says it got), and the first line of its description below.
type createRenderer struct{}

func (createRenderer) Head(c view.Call) (toolview.Line, bool) {
	a := parseArgs(c.Args)
	name := strings.TrimSpace(a.str("name"))
	if !fits(c.Schema, "name", "description") || name == "" {
		return nil, false
	}
	head := toolview.Line{toolview.S(toolview.Emphasis, clipTo(name, modelRunes))}
	var how []string
	if m := strings.TrimSpace(a.str("model")); m != "" {
		how = append(how, "model "+clipTo(m, modelRunes))
	}
	if strings.TrimSpace(a.str("instructions")) != "" {
		how = append(how, "instructions given")
	}
	if ts, ok := a.fields["tools"].([]any); ok && len(ts) > 0 {
		how = append(how, toolList(ts))
	} else if m := createdTools.FindStringSubmatch(c.Output); m != nil && c.State == view.CallEnded {
		how = append(how, fmt.Sprintf("%d tools", len(strings.Split(m[1], ", "))))
	}
	if es, ok := a.fields["events"].([]any); ok && len(es) > 0 {
		how = append(how, "woken by "+strings.TrimPrefix(toolList(es), "tools "))
	}
	if as, ok := a.fields["agents"].([]any); ok && len(as) > 0 {
		how = append(how, "agents "+strings.TrimPrefix(toolList(as), "tools "))
	}
	if len(how) > 0 {
		head = append(head, toolview.S(toolview.Dim, " ("+strings.Join(how, ", ")+")"))
	}
	return head, true
}

func (createRenderer) Body(c view.Call, expanded bool) ([]toolview.Line, bool) {
	if msg, failed := failure(c); failed {
		return errorLines(msg, expanded), true
	}
	if c.State != view.CallEnded {
		return nil, false
	}
	d := strings.TrimSpace(parseArgs(c.Args).str("description"))
	if d == "" {
		return nil, false
	}
	ls := lines(d)
	out := []toolview.Line{{toolview.S(toolview.Plain, clip(ls[0]))}}
	if rest := len(ls) - 1; rest > 0 {
		if !expanded {
			return append(out, more(rest)), true
		}
		for _, l := range ls[1:] {
			out = append(out, toolview.Line{toolview.S(toolview.Plain, clip(l))})
		}
	}
	return out, true
}

// toolList is the tools a call names, the first four and a count of
// the rest, as a task's head shows them.
func toolList(ts []any) string {
	var names []string
	for _, t := range ts {
		if s, ok := t.(string); ok {
			names = append(names, clipTo(s, modelRunes))
		}
	}
	const show = 4
	if len(names) > show {
		names = append(names[:show:show], fmt.Sprintf("+%d", len(names)-show))
	}
	return "tools " + strings.Join(names, " ")
}

// messageHead is who a message is to, and its first line where it has one.
func messageHead(to, input string) toolview.Line {
	head := toolview.Line{toolview.S(toolview.Emphasis, clipTo(to, modelRunes))}
	if in := strings.TrimSpace(input); in != "" {
		head = append(head, toolview.S(toolview.Dim, ": "), toolview.S(toolview.Plain, clipTo(lines(in)[0], headRunes)))
	}
	return head
}

// joinedWork and runningAs are what became of a message whose answer comes
// later.
const joinedWork = "delivered into its working task"

func runningAs(task string) []toolview.Line {
	return []toolview.Line{{toolview.S(toolview.Dim, "↗ running as task "), toolview.S(toolview.Emphasis, clipTo(task, headRunes))}}
}

// closeRenderer draws an agent_close call: the agent's name, and drop work when the call
// set it, which loses the work its place holds; below, what became of the agent and its
// place, as the output says it, or why it was refused.
type closeRenderer struct{}

func (closeRenderer) Head(c view.Call) (toolview.Line, bool) {
	a := parseArgs(c.Args)
	name := strings.TrimSpace(a.str("name"))
	if !fits(c.Schema, "name") || name == "" {
		return nil, false
	}
	head := toolview.Line{toolview.S(toolview.Emphasis, clipTo(name, modelRunes))}
	if a.flag("drop_work") {
		head = append(head, toolview.S(toolview.Dim, " ("), toolview.S(toolview.Removed, "drop work"), toolview.S(toolview.Dim, ")"))
	}
	return head, true
}

func (closeRenderer) Body(c view.Call, expanded bool) ([]toolview.Line, bool) {
	if msg, failed := failure(c); failed {
		return errorLines(msg, expanded), true
	}
	if c.State != view.CallEnded || strings.TrimSpace(c.Output) == "" {
		return nil, false
	}
	ls := lines(strings.TrimRight(c.Output, "\n"))
	out := make([]toolview.Line, 0, len(ls))
	for i, l := range ls {
		if !expanded && i == collapsedLines {
			out = append(out, more(len(ls)-i))
			break
		}
		out = append(out, toolview.Line{toolview.S(toolview.Plain, clip(l))})
	}
	return out, true
}

// listRenderer draws the agents listing: each agent's line, its name in emphasis, and the lines under it; collapsed,
// the first of them.
type listRenderer struct{}

// listedAgent finds the agent a line of a listing is of, and what it says of it.
var listedAgent = regexp.MustCompile(`^agent "([^"]+)"(?:, for "(?:[^"\\]|\\.)*")?(?:: (.+))?$`)

func (listRenderer) Head(c view.Call) (toolview.Line, bool) {
	if c.State != view.CallEnded {
		return nil, false
	}
	names := map[string]bool{}
	for _, l := range lines(c.Output) {
		if m := listedAgent.FindStringSubmatch(l); m != nil {
			names[m[1]] = true
		}
	}
	if len(names) == 0 {
		return nil, false
	}
	return toolview.Line{toolview.S(toolview.Dim, plural(len(names), "agent", "agents"))}, true
}

func (listRenderer) Body(c view.Call, expanded bool) ([]toolview.Line, bool) {
	if msg, failed := failure(c); failed {
		return errorLines(msg, expanded), true
	}
	if c.State != view.CallEnded || strings.TrimSpace(c.Output) == "" {
		return nil, false
	}
	ls := lines(strings.TrimRight(c.Output, "\n"))
	var out []toolview.Line
	for i, l := range ls {
		if !expanded && i == collapsedLines {
			out = append(out, more(len(ls)-i))
			break
		}
		if m := listedAgent.FindStringSubmatch(l); m != nil {
			line := toolview.Line{toolview.S(toolview.Dim, "agent "), toolview.S(toolview.Emphasis, clipTo(m[1], modelRunes))}
			if m[2] != "" {
				line = append(line, toolview.S(toolview.Dim, ": "+clip(m[2])))
			}
			out = append(out, line)
			continue
		}
		out = append(out, toolview.Line{toolview.S(toolview.Plain, clip(l))})
	}
	return out, true
}
