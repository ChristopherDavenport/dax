package dax

// A message to a peer is answered later: its call returns at once with a task,
// and the answer comes as the call's late result. These put the answer where
// the call's own output was, for a test that reads what a send answered.

import (
	"context"
	"encoding/json"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ChristopherDavenport/agentturn"
	"github.com/ChristopherDavenport/openresponses"

	"github.com/ChristopherDavenport/dax/agent"
	daxa2a "github.com/ChristopherDavenport/dax/ext/a2a"
)

// agentAnswers is in the output of an agent_send that handed its message to a task.
const agentAnswers = "The answer follows when the task ends or waits."

// contextIn is the first context of a created peer's that text names.
func contextIn(t *testing.T, text string) string {
	t.Helper()
	at := regexp.MustCompile(`peer_\w+_c[0-9a-f]{16}`).FindString(text)
	if at == "" {
		t.Fatalf("no context in %q", text)
	}
	return at
}

// answeredInput is a request's input as the loop holds it, with each
// message's late result in the place of what its call returned. The late
// results of other tasks stay as they are.
func answeredInput(req openresponses.Request) openresponses.Items {
	answers := sendAnswers(agentturn.Transcript(req.Input))
	var out openresponses.Items
	for _, it := range req.Input {
		if o, ok := it.(*openresponses.FunctionCallOutput); ok {
			if answer, ok := answers[o.CallID]; ok {
				if _, late := openresponses.ItemLate(o); late {
					continue
				}
				answered := *o
				answered.Output.Text = answer
				it = &answered
			}
		}
		out = append(out, it)
	}
	return out
}

// unanswered reports whether the last of input is a send's own output, so that
// its answer is still to come.
func unanswered(input openresponses.Items) bool {
	if len(input) == 0 {
		return false
	}
	o, ok := input[len(input)-1].(*openresponses.FunctionCallOutput)
	return ok && strings.Contains(o.Output.Text, agentAnswers)
}

// sendAnswers are the late results of transcript's agent_send
// calls, by call.
func sendAnswers(transcript agentturn.Transcript) map[string]string {
	sends, answers := map[string]bool{}, map[string]string{}
	for _, it := range transcript {
		switch v := it.(type) {
		case *openresponses.FunctionCall:
			sends[v.CallID] = v.Name == daxa2a.AgentSendTool
		case *openresponses.FunctionCallOutput:
			if _, late := openresponses.ItemLate(v); late && sends[v.CallID] {
				answers[v.CallID] = v.Output.Text
			}
		}
	}
	return answers
}

// waitAnswered waits until a message sess sent to a peer has its answer and
// sess is at rest, with whoever answers its questions already there.
func waitAnswered(t *testing.T, sess *agent.Session) {
	t.Helper()
	for deadline := time.Now().Add(20 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		if len(sendAnswers(sess.State().Transcript)) > 0 && !sess.State().Running {
			return
		}
		if time.Now().After(deadline) {
			b, _ := json.Marshal(sess.State().Transcript)
			t.Fatalf("the message was not answered: %s", b)
		}
	}
}

// driveAnswered is agent.Drive, waiting then for the answers to the messages
// the run sent and the runs they start, with r's replies to what is asked also
// between runs, where a task's question comes. The end is the first run's.
func driveAnswered(t *testing.T, ctx context.Context, sess *agent.Session, r agent.Rules, items ...openresponses.Item) (*agentturn.RunEnd, error) {
	t.Helper()
	if reply := r.Reply; reply != nil {
		r.Reply = nil
		var one sync.Mutex
		defer sess.Answering()()
		defer sess.Subscribe(func(_ context.Context, ev agentturn.Event) error {
			if q, ok := ev.(*agentturn.Question); ok {
				go func(q agentturn.Question) {
					one.Lock()
					defer one.Unlock()
					_ = sess.Reply(ctx, q.ID, reply(q))
				}(*q)
			}
			return nil
		})()
	}
	end, err := agent.Drive(ctx, sess, r, items...)
	if err != nil || end.Reason != agentturn.ReasonDone {
		return end, err
	}
	if err := sess.Agent().WaitForTasks(ctx); err != nil {
		return end, err
	}
	return end, sess.Agent().WaitForIdle(ctx)
}

// sendOutput is what the one message of sess was answered.
func sendOutput(t *testing.T, sess *agent.Session) string {
	t.Helper()
	answers := sendAnswers(sess.State().Transcript)
	if len(answers) != 1 {
		b, _ := json.Marshal(sess.State().Transcript)
		t.Fatalf("%d messages were answered, want one: %s", len(answers), b)
	}
	for _, a := range answers {
		return a
	}
	return ""
}

// lastRead is a model that keeps the last user message it was sent, as sent: a
// late result in its frame.
type lastRead struct {
	openresponses.Streamer
	mu   sync.Mutex
	read string
}

func (m *lastRead) CreateStream(ctx context.Context, req openresponses.Request, sink openresponses.EventSink) error {
	for _, it := range sentInput(req) {
		if msg, ok := it.(*openresponses.Message); ok && msg.Role == openresponses.RoleUser {
			m.mu.Lock()
			m.read = msg.Text()
			m.mu.Unlock()
		}
	}
	return m.Streamer.CreateStream(ctx, req, sink)
}

func (m *lastRead) text() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.read
}
