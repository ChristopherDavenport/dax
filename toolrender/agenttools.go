package toolrender

import (
	"regexp"
	"slices"
	"strings"

	"github.com/ChristopherDavenport/agentconsole/toolview"
	"github.com/ChristopherDavenport/agentconsole/view"
)

// ---- dax-a2a's agent tools: agents, agent_send, agent_read, agent_cancel,
// whose results are a2a-mcp's words; and the names of agent_create and
// agent_close (peertools.go)

const (
	agentCreateTool = "agent_create"
	agentCloseTool  = "agent_close"
	agentListTool   = "agents"
	agentSendTool   = "agent_send"
	agentReadTool   = "agent_read"
	agentCancelTool = "agent_cancel"
)

// agentLine is the first line of a result about an agent: its task and the
// task's state.
var agentLine = regexp.MustCompile(`^agent "(?:[^"\\]|\\.)*"; task (none|"(?:[^"\\]|\\.)*") (\S+); context `)

// What a2a-mcp says of a task that goes on, of a message to one that does, of
// what an agent said before its answer, and of a question; and what begins each
// line of an agent's own words.
const (
	agentGoesOn  = "The answer follows when the task ends or waits."
	agentJoined  = "Sent. The answer comes with the task already running."
	agentWorking = "While working it said"
	agentAsks    = "It asks, and waits for an answer"
	agentMark    = "  | "
)

// agentResult is what a result about an agent says.
type agentResult struct {
	// task and state are the first line's.
	task, state string
	// said are the agent's words, without those before its answer, and rest every
	// line after the first, unmarked. asks says the words are a question, and
	// goesOn and joined what became of a message (agentGoesOn, agentJoined).
	said, rest           string
	asks, goesOn, joined bool
}

// failed says the work, or the call, came to nothing.
func (r agentResult) failed() bool {
	return slices.Contains([]string{"failed", "rejected", "refused", "error", "unknown", "lost"}, r.state)
}

// readAgent reads out as a result about an agent; ok is false for any other text.
func readAgent(out string) (r agentResult, ok bool) {
	ls := lines(out)
	if len(ls) == 0 {
		return r, false
	}
	m := agentLine.FindStringSubmatch(ls[0])
	if m == nil {
		return r, false
	}
	r.task, r.state = m[1], m[2]
	var said, rest []string
	working := false
	for _, l := range ls[1:] {
		words, is := strings.CutPrefix(l, agentMark)
		rest = append(rest, words)
		switch {
		case !is:
			working = strings.HasPrefix(l, agentWorking)
			r.asks = r.asks || strings.HasPrefix(l, agentAsks)
			r.goesOn, r.joined = r.goesOn || l == agentGoesOn, r.joined || l == agentJoined
		case !working:
			said = append(said, words)
		}
	}
	r.said, r.rest = strings.Join(said, "\n"), strings.Join(rest, "\n")
	return r, true
}

// agentCallRenderer draws a call about one agent: the agent, the first line of
// the message or else the task named, and how many files go with it; below, what
// became of a message, running as a task or delivered into one, or the agent's
// answer or question.
type agentCallRenderer struct{}

func (agentCallRenderer) Head(c view.Call) (toolview.Line, bool) {
	a := parseArgs(c.Args)
	agent := strings.TrimSpace(a.str("agent"))
	if !fits(c.Schema, "agent", "task") || agent == "" {
		return nil, false
	}
	head := messageHead(agent, a.str("input"))
	if task := strings.TrimSpace(a.str("task")); task != "" && len(head) == 1 {
		head = append(head, toolview.S(toolview.Dim, " task "+clipTo(task, modelRunes)))
	}
	if n := len(strs(a, "files")); n > 0 {
		head = append(head, toolview.S(toolview.Dim, " + "+plural(n, "file", "files")))
	}
	return head, true
}

// Answer is a late answer as markdown, the agent's words alone.
func (agentCallRenderer) Answer(c view.Call) (string, bool) {
	if r, ok := readAgent(c.Output); ok {
		if r.asks || r.failed() {
			return "", false
		}
		c.Output = r.said
	}
	return lateAnswer(c)
}

func (agentCallRenderer) Body(c view.Call, expanded bool) ([]toolview.Line, bool) {
	r, ok := readAgent(c.Output)
	if !ok || c.State != view.CallEnded {
		return answerBody(c, expanded)
	}
	switch {
	case c.Failed || r.failed():
		return errorLines(strings.TrimSpace(r.rest), expanded), true
	case r.asks && r.said != "":
		return asks(r.said, expanded), true
	case r.goesOn:
		// The id is how the model and the person find the task again.
		return runningAs(r.task), true
	case r.joined:
		return []toolview.Line{dim(joinedWork)}, true
	}
	if c.Output = r.said; r.said == "" {
		c.Output = r.rest
		if c.Late != nil && r.rest != "" {
			// The client draws a late answer itself, through Answer, so lateBody
			// draws none. Here is no answer, only what a2a-mcp says of the task,
			// which is drawn as an ordinary call's output is.
			c.Late = nil
		}
	}
	return answerBody(c, expanded)
}

// answerBody is an agent's answer as an ordinary call's body: its first lines, and
// what a late end that is no answer says.
func answerBody(c view.Call, expanded bool) ([]toolview.Line, bool) {
	if c.Late != nil {
		return lateBody(c, expanded)
	}
	if msg, failed := failure(c); failed {
		return errorLines(msg, expanded), true
	}
	if c.State != view.CallEnded || expanded {
		return nil, false
	}
	ls := slices.DeleteFunc(lines(c.Output), func(l string) bool { return strings.TrimSpace(l) == "" })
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
