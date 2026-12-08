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

	"github.com/ChristopherDavenport/agenttool"
	"github.com/ChristopherDavenport/agentturn"
	"github.com/ChristopherDavenport/openresponses"
)

// frameLateResult is agentkit.WithLateResultFrame's function: a header
// naming the call, the tool, the task and how it ended, then what the
// task produced between deliveryFrame's markers, cut as a delivery is.
// Parts other than text, an image a tool returned, follow the frame.
func frameLateResult(late agentturn.LateResult) (openresponses.Item, error) {
	st := late.State
	header := fmt.Sprintf("[The late result of your call %s (%s), task %s: %s.]", late.CallID, late.Tool, st.ID, st.Status)
	var payload string
	var rest openresponses.Contents
	switch st.Status {
	case agenttool.TaskCompleted:
		if st.Result != nil {
			payload = st.Result.Output.Text
			for _, p := range st.Result.Output.Parts {
				if t, ok := p.(*openresponses.InputText); ok {
					payload += t.Text
					continue
				}
				rest = append(rest, p)
			}
		}
	case agenttool.TaskFailed:
		payload = st.Message
		if st.Err != nil {
			payload = st.Err.Error()
		}
	case agenttool.TaskCancelled:
		payload = "The task was cancelled before it produced a result."
		if st.Message != "" {
			payload = fmt.Sprintf("The task was cancelled (%s) before it produced a result.", st.Message)
		}
	}
	text := deliveryFrame.text("", clipLine(header, deliveryHeaderBytes), deliveryFrame.payload(payload, deliveryMaxBytes))
	if len(rest) == 0 {
		return openresponses.UserText(text), nil
	}
	return openresponses.UserMessage(append(openresponses.Contents{&openresponses.InputText{Text: text}}, rest...)...), nil
}
