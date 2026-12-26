package agents_test

import (
	"context"
	"time"

	"github.com/ChristopherDavenport/agenttool"
	"github.com/ChristopherDavenport/agentturn"
	"github.com/ChristopherDavenport/openresponses"

	"github.com/ChristopherDavenport/dax/agent"
)

// prompt runs text on s as a front does, through its control, and waits for
// the tasks its messages to peers started and the runs their late results
// start, with approve answering each call the policy asks about and each
// question a sub-agent's call puts (nil leaves both to the rules' defaults:
// calls refused, questions unasked, so a session not under -p would wait).
// It returns how the run of text ended.
func prompt(ctx context.Context, s *agent.Session, text string, approve func(*openresponses.FunctionCall, string) bool) (*agentturn.RunEnd, error) {
	var r agent.Rules
	if approve != nil {
		r.Permit = func(c *openresponses.FunctionCall, reason string) agent.PermitAnswer {
			return agent.PermitAnswer{Allow: approve(c, reason)}
		}
		r.Reply = func(q agentturn.Question) agenttool.Answer {
			if q.Call != nil && approve(&openresponses.FunctionCall{CallID: q.Call.CallID, Name: q.Call.Name, Arguments: string(q.Call.Args)}, q.Elicitation.Message) {
				return agenttool.Answer{Action: agenttool.ActionAccept}
			}
			return agenttool.Answer{Action: agenttool.ActionDecline}
		}
	}
	return finished(ctx, s, r, text)
}

// finished is prompt with the rules r: what they reply to is answered also
// between runs, where a task's question comes.
func finished(ctx context.Context, s *agent.Session, r agent.Rules, text string) (*agentturn.RunEnd, error) {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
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
	end, err := agent.Drive(ctx, s, r, openresponses.UserText(text))
	for last := end; err == nil && last.Reason == agentturn.ReasonDone; {
		if err = s.Agent().WaitForTasks(ctx); err != nil {
			break
		}
		if err = s.Agent().WaitForIdle(ctx); err != nil {
			break
		}
		if len(s.Agent().State().Pending) > 0 {
			// A run the agent started itself stopped on a call to approve.
			last, err = agent.Drive(ctx, s, r)
			continue
		}
		if len(s.Agent().Tasks()) == 0 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	return end, err
}
