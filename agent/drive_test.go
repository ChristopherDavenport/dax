package agent

import (
	"context"
	"strings"
	"time"

	"github.com/ChristopherDavenport/agenttool"
	"github.com/ChristopherDavenport/agentturn"
	"github.com/ChristopherDavenport/openresponses"

	daxa2a "github.com/ChristopherDavenport/dax/ext/a2a"
)

// promptOn runs text on s as a front does, through its control, and waits
// for the messages it sent to peers to be answered and for the runs those
// answers start, with approve answering each call the policy asks about and
// each question a sub-agent's call puts (nil leaves both to the rules'
// defaults: calls refused, questions unasked, so a peer's permission in a
// session not under -p would wait). It returns how the run of text ended.
func promptOn(ctx context.Context, s *Session, text string, approve func(*openresponses.FunctionCall, string) bool) (*agentturn.RunEnd, error) {
	return drivePeers(ctx, s, rulesOf(approve), openresponses.UserText(text))
}

// drivePeers is Drive, waiting then as promptOn does, with what r replies to
// answered also between runs, where a task's question comes.
func drivePeers(ctx context.Context, s *Session, r Rules, items ...openresponses.Item) (*agentturn.RunEnd, error) {
	if reply := r.Reply; reply != nil {
		r.Reply = nil
		defer s.Answering()()
		defer s.Subscribe(func(_ context.Context, ev agentturn.Event) error {
			if q, ok := ev.(*agentturn.Question); ok {
				q := *q
				go func() { _ = s.Reply(ctx, q.ID, reply(q)) }()
			}
			return nil
		})()
	}
	end, err := Drive(ctx, s, r, items...)
	if err != nil || end.Reason != agentturn.ReasonDone {
		return end, err
	}
	return end, answeredPeers(ctx, s, r)
}

// answeredPeers waits until every message s sent to a peer has its answer
// and the session is idle, approving by r what a run the answer started
// stopped on.
func answeredPeers(ctx context.Context, s *Session, r Rules) error {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	for {
		if err := s.ag.WaitForIdle(ctx); err != nil {
			return err
		}
		if !messagesOut(s.ag.State().Transcript) {
			return s.ag.WaitForIdle(ctx)
		}
		if len(s.ag.State().Pending) > 0 {
			end, err := Drive(ctx, s, r)
			if err != nil || end.Reason != agentturn.ReasonDone {
				return err
			}
			continue
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(10 * time.Millisecond):
		}
	}
}

// messagesOut reports whether a message a agent_send call of transcript
// handed to a task has yet to be answered.
func messagesOut(transcript agentturn.Transcript) bool {
	sends, out := map[string]bool{}, map[string]bool{}
	for _, it := range transcript {
		switch v := it.(type) {
		case *openresponses.FunctionCall:
			sends[v.CallID] = v.Name == daxa2a.AgentSendTool
		case *openresponses.FunctionCallOutput:
			if _, late := openresponses.ItemLate(v); late {
				delete(out, v.CallID)
			} else if _, interim := openresponses.ItemInterim(v); interim && sends[v.CallID] {
				out[v.CallID] = true
			}
		}
	}
	return len(out) > 0
}

// noPrompt is what a model reads as a user message that a scripted model
// takes as no new prompt: what a peer says, the late result of a message or
// an event, and the session's notice that a provider is gone.
func noPrompt(text string) bool {
	if first, _, _ := strings.Cut(text, "\n"); strings.HasPrefix(first, "[Event from the agent \"") ||
		strings.HasPrefix(first, "[Event from dax, provider ") && strings.Contains(first, "\"provider.gone\"") {
		return true
	}
	rest, ok := strings.CutPrefix(text, "[The late result of your call \"")
	_, rest, ok2 := strings.Cut(rest, "\" (")
	return ok && ok2 && strings.HasPrefix(rest, "\""+daxa2a.AgentSendTool+"\")")
}

// waiting is a scripted model that ends its turn where the last it was told
// is that its message is being worked on: the answer wakes it.
type waiting struct{ openresponses.Streamer }

func (w waiting) CreateStream(ctx context.Context, req openresponses.Request, sink openresponses.EventSink) error {
	in := sentInput(req)
	if o, ok := in[len(in)-1].(*openresponses.FunctionCallOutput); ok && strings.Contains(o.Output.Text, "The answer follows when the task ends or waits.") {
		return openresponses.NewEmitter(sink, openresponses.NewResponse(req)).Complete()
	}
	return w.Streamer.CreateStream(ctx, req, sink)
}

// rulesOf is approve as an autonomous controller's rules.
func rulesOf(approve func(*openresponses.FunctionCall, string) bool) Rules {
	if approve == nil {
		return Rules{}
	}
	return Rules{
		Permit: func(c *openresponses.FunctionCall, reason string) PermitAnswer {
			return PermitAnswer{Allow: approve(c, reason)}
		},
		Reply: func(q agentturn.Question) agenttool.Answer {
			if q.Call != nil && approve(askedCall(q), q.Elicitation.Message) {
				return agenttool.Answer{Action: agenttool.ActionAccept}
			}
			return agenttool.Answer{Action: agenttool.ActionDecline}
		},
	}
}

// askedCall is the call a question is about as the model made it.
func askedCall(q agentturn.Question) *openresponses.FunctionCall {
	return &openresponses.FunctionCall{CallID: q.Call.CallID, Name: q.Call.Name, Arguments: string(q.Call.Args)}
}
