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
	"github.com/ChristopherDavenport/openresponses"

	"github.com/ChristopherDavenport/dax/extension"
	"github.com/ChristopherDavenport/dax/internal/foreign"
)

// lateAnswerBytes is the most of a sub-agent's or a peer message's answer
// the model is sent (the record holds the whole): what a background job's
// answer was cut at before late results were recorded raw.
const lateAnswerBytes = 16 << 10

// frameLateResult is agentkit.WithLateResultFrame's function: one header
// naming the call, the tool, the task and how it ended, then what the
// task produced between deliveryFrame's markers, cut as a delivery is.
// The output is the task's own, raw: the late output the record holds.
// When the result still carries the job's extension.LateDetails (the
// process that ran the job lives; after a restart it does not), the
// header says as well what it was, how it ended and after how long, and
// the job's own note; without them it is the plain header. Parts other
// than text, an image a tool returned, follow the frame.
//
// It is an offer built at every request from the late output as it
// stands, so the same item gives the same words until a restart.
func frameLateResult(late agentturn.LateResult) (openresponses.Item, error) {
	st := late.State
	var payload string
	var rest openresponses.Contents
	var details extension.LateDetails
	var haveDetails bool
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
			details, haveDetails = extension.LateDetailsOf(st.Result)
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
	status := foreign.Status(st.Status)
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
	header := fmt.Sprintf("[The late result of your call %s, task %s: %s.]", call, task, status+withError(isErr))
	max := deliveryHeaderBytes
	if haveDetails {
		// The task is completed, whatever the work ended in (a work
		// error is the result of a completed task): the outcome is what
		// the header says it ended in.
		switch details.Outcome {
		case extension.LateFailed:
			status = "failed"
			isErr = false
		case extension.LateNeedsApproval:
			status = "stopped"
		}
		header = fmt.Sprintf("[The late result of your call %s, task %s: %s.", call, task, status+withError(isErr))
		header += " " + lateSentence(details)
		if details.Note != "" {
			header += " " + details.Note
		}
		header += "]"
		max = 2 * deliveryHeaderBytes
	}
	limit := deliveryMaxBytes
	if haveDetails {
		// What a sub-agent's or a peer's answer was cut at before the
		// record held it whole: the model is sent as much as it was.
		limit = lateAnswerBytes
	}
	text := deliveryFrame.text("", clipLine(header, max), deliveryFrame.payload(payload, limit))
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

// withError is the words after a status for a result marked as an error.
func withError(isErr bool) string {
	if isErr {
		return ", with an error"
	}
	return ""
}

// lateSentence says what ran, how it ended and after how long, and for
// work that stopped on a call nobody could approve, how to have it asked.
func lateSentence(d extension.LateDetails) string {
	what := "It"
	switch {
	case d.Kind == extension.LatePeerMessage && d.Peer != "":
		what = fmt.Sprintf("It was a message to the peer %s, conversation %s, and it", d.Peer, d.Conversation)
	case d.Kind != "" && d.Name != "":
		what = fmt.Sprintf("It was the %s %s, and it", d.Name, d.Kind)
	}
	verb := "finished"
	switch d.Outcome {
	case extension.LateFailed:
		verb = "failed"
	case extension.LateNeedsApproval:
		verb = "stopped"
	}
	s := fmt.Sprintf("%s %s after %s", what, verb, (time.Duration(d.DurationMS) * time.Millisecond).Round(time.Second))
	if d.Outcome == extension.LateNeedsApproval {
		s += ": it needs approval for a call, and nobody answered"
		if d.ForegroundHint != "" {
			s += "; " + d.ForegroundHint + ", or allow the call"
		}
	}
	return s + "."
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
