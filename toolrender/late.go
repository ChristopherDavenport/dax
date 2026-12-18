package toolrender

import (
	"regexp"
	"strconv"
	"strings"

	"github.com/ChristopherDavenport/agentconsole/toolview"
	"github.com/ChristopherDavenport/agentconsole/view"
	"github.com/ChristopherDavenport/agentsession"
)

// A late result is the true result of a call whose work went on in the
// background, recorded later as a second output of the call. The client
// hands the call's renderer a copy of the call with Late set, the late
// output as its Output, State ended and no Background. These helpers draw
// it as the tool's ordinary result would be drawn.

// waitingOn begins the output of a sub-agent, fork or peer that stopped on
// a call nobody could approve (ext/agents' LateResult).
const waitingOn = "[waiting on:"

// lateAnswer is a completed late output as the markdown answer of a
// sub-agent, a fork or a peer. A failed or cancelled end, one that waits
// on a call and an empty answer decline: lateBody draws them.
func lateAnswer(c view.Call) (string, bool) {
	if c.Late == nil || c.Late.Status != agentsession.LateCompleted || c.Failed || c.State != view.CallEnded {
		return "", false
	}
	if strings.HasPrefix(strings.TrimSpace(c.Output), waitingOn) {
		return "", false
	}
	return c.Output, strings.TrimSpace(c.Output) != ""
}

// lateBody draws a late output that is not an answer: the error of a
// failed one, a short line for a cancelled one and for one that waits on a
// call, and a completed one that is marked as an error. An answer is declined here too, so the client draws it itself
// through Answer, or in plain text if it has none.
func lateBody(c view.Call, expanded bool) ([]toolview.Line, bool) {
	switch c.Late.Status {
	case agentsession.LateFailed:
		if strings.TrimSpace(c.Output) == "" {
			return []toolview.Line{{toolview.S(toolview.Error, "failed")}}, true
		}
		return errorLines(strings.TrimSpace(c.Output), expanded), true
	case agentsession.LateCancelled:
		return []toolview.Line{dim("cancelled")}, true
	}
	text := strings.TrimSpace(c.Output)
	if rest, ok := strings.CutPrefix(text, waitingOn); ok {
		rest = strings.TrimSpace(strings.TrimSuffix(rest, "]"))
		if rest == "" {
			return []toolview.Line{dim("waiting on a call")}, true
		}
		ls := lines(rest)
		out := []toolview.Line{{toolview.S(toolview.Dim, "waiting on: "), toolview.S(toolview.Emphasis, clip(ls[0]))}}
		if len(ls) > 1 {
			if !expanded {
				return append(out, more(len(ls)-1)), true
			}
			for _, l := range ls[1:] {
				out = append(out, toolview.Line{toolview.S(toolview.Plain, l)})
			}
		}
		return out, true
	}
	// A completed task whose result says it is an error: a sub-agent's or
	// a peer's work that failed, drawn as the error it is.
	if c.Failed && text != "" {
		return errorLines(text, expanded), true
	}
	return nil, false
}

// processEnd is the late output of a background process: its state line
// as workspace-mcp's lateResult writes it, then the output it had not yet
// shown:
//
//	[1] exited 3 after 2s: make test
//	[no unread output]
//
// or "[K bytes of unread output left out; the last M follow]" and the
// tail, or the tail alone. It is drawn as bash draws a finished command,
// with the status as "exit 3 after 2s". ok is false for text that is
// not that, and the client draws it plain.
func processEnd(c view.Call, expanded bool) ([]toolview.Line, bool) {
	switch c.Late.Status {
	case agentsession.LateFailed:
		// The tool's own failure, not a status line.
		if strings.TrimSpace(c.Output) == "" {
			return nil, false
		}
		return errorLines(strings.TrimSpace(c.Output), expanded), true
	case agentsession.LateCancelled:
		return []toolview.Line{dim("cancelled")}, true
	}
	ls := lines(c.Output)
	if len(ls) == 0 {
		return nil, false
	}
	m := processExit.FindStringSubmatch(ls[0])
	if m == nil {
		return nil, false
	}
	status, _ := strconv.Atoi(m[2])
	label := "exit " + m[2]
	if status < 0 {
		label = "killed by signal"
	}
	label = label + " after " + m[3]
	// The command is the state line's rest, and a wait error follows it in
	// parentheses.
	if cmd := oneLine(parseArgs(c.Args).str("command")); cmd != "" {
		if rest, ok := strings.CutPrefix(m[4], cmd); ok {
			if e := strings.TrimSpace(rest); strings.HasPrefix(e, "(") && strings.HasSuffix(e, ")") {
				label += ": " + clipTo(e[1:len(e)-1], headRunes)
			}
		}
	}
	ls = ls[1:]
	var note []toolview.Line
	switch {
	case len(ls) > 0 && ls[0] == noUnread:
		ls = ls[1:]
	case len(ls) > 0 && unreadLeftOut.MatchString(ls[0]):
		n := unreadLeftOut.FindStringSubmatch(ls[0])[1]
		note = []toolview.Line{dim("… " + n + " bytes left out")}
		ls = ls[1:]
	}
	return finished(ls, note, label, status == 0 && !c.Failed, expanded), true
}

// noUnread and unreadLeftOut are the notes a process's late output carries
// where a report's say "[no new output]" and "bytes of new output".
const noUnread = "[no unread output]"

var (
	// processExit is the first line of a process's late output: its id,
	// status, duration and command.
	processExit   = regexp.MustCompile(`^\[(\d+)\] exited (-?\d+) after (\S+): (.*)$`)
	unreadLeftOut = regexp.MustCompile(`^\[(\d+) bytes of unread output left out; the last \d+ follow\]$`)
)

// oneLine is a command as workspace-mcp's state line shows it: its words
// on one line, cut at 120 bytes with an ellipsis.
func oneLine(c string) string {
	c = strings.Join(strings.Fields(c), " ")
	if len(c) > 120 {
		c = c[:120] + "…"
	}
	return c
}
