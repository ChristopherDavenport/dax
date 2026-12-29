package agent

// A task's late result as the model reads it (agenttool RFC 0002, Part
// III, Trust): what the work produced is untrusted data, a program's
// output or a sub-agent's answer, so dax fences it in deliveryFrame, the
// frame of every input the session composes from outside text, as it
// fenced a background process's exit before tasks. agentturn keeps the
// rest whatever this returns: the call's callee trigger as the source,
// and the untrusted label with the call's own.

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/ChristopherDavenport/agenttool"
	"github.com/ChristopherDavenport/agentturn"
	tasktools "github.com/ChristopherDavenport/agentturn/tools/tasks"
	"github.com/ChristopherDavenport/openresponses"
)

// frameLateResult is agentkit.WithLateResultFrame's function: one header
// naming the call, the tool, the task, how it ended and, where that is known,
// after how long, then what the
// task produced between deliveryFrame's markers, cut as a delivery is.
// The output is the task's own, raw: the late output the record holds.
// Parts other than text, an image a tool returned, follow the frame.
//
// It is an offer built at every request from the late output as it
// stands, so the same item gives the same words until a restart.
func frameLateResult(late agentturn.LateResult) (openresponses.Item, error) {
	st := late.State
	var payload string
	var rest openresponses.Contents
	switch st.Status {
	case agenttool.TaskCompleted:
		if st.Result != nil {
			payload = st.Result.Output.Text
			for _, p := range st.Result.Output.Parts {
				if t, ok := lateText(p); ok {
					// A file is a part of its own: a blank line keeps it apart.
					if payload != "" && !strings.HasSuffix(payload, "\n\n") && !strings.HasPrefix(t, "\n\n") {
						payload = strings.TrimSuffix(payload, "\n") + "\n\n"
					}
					payload += t
					continue
				}
				rest = append(rest, p)
			}
		}
	case agenttool.TaskFailed:
		payload = st.Message
	case agenttool.TaskCancelled:
		payload = "The task was cancelled before it produced a result."
		if st.Message != "" {
			payload = fmt.Sprintf("The task was cancelled (%s) before it produced a result.", st.Message)
		}
	}
	// A status agenttool does not know is a server's own string: quoted.
	status := tasktools.Status(st.Status)
	// A completed task whose result says it is an error (a process that
	// exited non-zero) is told so, in the words agentturn's and
	// openresponses' frames use; a work error says "failed" already.
	isErr := st.Status == agenttool.TaskCompleted && st.Result != nil && st.Result.IsError
	// The header is outside the markers: the call's ID and the tool are a
	// model's and the task's ID may be a remote agent's or server's, so
	// each is quoted, and bounded so that the status and the closing
	// bracket stay within the header's cut.
	// A call compacted away has no tool name to give.
	call := quoted(late.CallID)
	if late.Tool != "" {
		call += " (" + quoted(late.Tool) + ")"
	}
	task := quoted(st.ID)
	header := fmt.Sprintf("[The late result of your call %s, task %s: %s.]", call, task, status+after(st)+withError(isErr))
	text := deliveryFrame.text("", clipLine(header, deliveryHeaderBytes), deliveryFrame.payload(payload, deliveryMaxBytes))
	if len(rest) == 0 {
		return openresponses.UserText(text), nil
	}
	return openresponses.UserMessage(append(openresponses.Contents{&openresponses.InputText{Text: text}}, rest...)...), nil
}

// quotedBytes is the most of one quoted value of a header: what %q over
// oneLine takes when nothing in the value needs escaping.
const quotedBytes = 133

// quoted is s as one quoted value of a header, %q over oneLine, cut
// further when its escapes would take it past quotedBytes.
func quoted(s string) string {
	q := strconv.Quote(oneLine(s))
	for n := 120; len(q) > quotedBytes && n > 0; n -= 8 {
		q = strconv.Quote(clipLine(s, n))
	}
	return q
}

// after is how long the task took, "" when it is not known (after a restart,
// and for a task found again after one) or was less than a second.
func after(st agenttool.TaskState) string {
	took := st.Updated.Sub(st.Created).Round(time.Second)
	if st.Created.IsZero() || took <= 0 {
		return ""
	}
	return " after " + took.String()
}

// withError is the words after a status for a result marked as an error.
func withError(isErr bool) string {
	if isErr {
		return ", with an error"
	}
	return ""
}

// lateText is the text of a part that is text.
func lateText(p openresponses.Content) (string, bool) {
	switch t := p.(type) {
	case *openresponses.InputText:
		return t.Text, true
	case *openresponses.Text:
		return t.Text, true
	case *openresponses.OutputText:
		return t.Text, true
	}
	return "", false
}
