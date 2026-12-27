package a2a_test

// A created peer's model requests: they count toward the session's limits, and
// one that fails is retried.

import (
	"context"
	"io"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/ChristopherDavenport/agentturn"
	"github.com/ChristopherDavenport/openresponses"

	"github.com/ChristopherDavenport/dax/agent"
)

// cameOf is what each call of the main agent's came to, over all its runs.
func cameOf(s *agent.Session) []string {
	return outputs(&agentturn.RunEnd{Items: came(s.Agent().State().Transcript, 0)})
}

// spending is roles whose agents never finish, each answer costing 1000 tokens;
// asked counts them.
type spending struct {
	*roles
	asked *atomic.Int32
}

func (m spending) CreateStream(ctx context.Context, req openresponses.Request, sink openresponses.EventSink) error {
	if !roleMark.MatchString(req.Instructions) {
		return m.roles.CreateStream(ctx, req, sink)
	}
	m.asked.Add(1)
	resp := openresponses.NewResponse(req)
	resp.Usage = &openresponses.Usage{InputTokens: 1000, OutputTokens: 1, TotalTokens: 1001}
	em := openresponses.NewEmitter(sink, resp)
	c, err := em.FunctionCall("", "ls")
	if err != nil {
		return err
	}
	if err := c.Arguments(`{}`); err != nil {
		return err
	}
	if err := c.Close(); err != nil {
		return err
	}
	return em.Complete()
}

// A made agent's model calls are the session's spend: one that never finishes is
// stopped by the token limit and by the cost limit, as a sub-agent is (agent's
// TestASubagentsCallsCountTowardTheLimit).
func TestACreatedPeersCallsCountTowardTheSessionsLimit(t *testing.T) {
	t.Parallel()
	for name, set := range map[string]func(*agent.Options){
		"tokens": func(o *agent.Options) { o.MaxTokens = 4500 },
		"cost": func(o *agent.Options) {
			o.MaxCost = 4.5
			o.Price = func(_ string, u openresponses.Usage) (float64, bool) { return float64(u.InputTokens) / 1000, true }
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			model := spending{script(map[string][][2]string{"main": {made("builder", "B", ""), sendAgent("builder", "work")}}), new(atomic.Int32)}
			sess, _, _ := rolesSession(t, model, set)
			begun(t, sess)
			rest(t, sess)
			if n := model.asked.Load(); n < 3 || n > 6 {
				t.Errorf("the agent made %d model requests, want about five of the limit's 4500 tokens at 1000 each", n)
			}
			if got := cameOf(sess); len(got) != 2 || !strings.Contains(got[1], "guard refused") {
				t.Errorf("the message came to %q, want the agent stopped by the limit's guard", got)
			}
		})
	}
}

// A model request of a made agent that fails in a way worth another attempt is
// tried again, and the call returns the answer; one that is final is not tried
// again, and the call reports it.
func TestACreatedPeersFailedModelRequestIsRetried(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name     string
		err      error
		want     string
		requests int
	}{
		{"retryable", io.ErrUnexpectedEOF, "B says: ", 2},
		{"final", &openresponses.Error{StatusCode: 400, Message: "bad request"}, "bad request", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			model := &roles{calls: map[string][][2]string{"main": {made("builder", "B", ""), sendAgent("builder", "work")}}}
			failed := false
			model.hook = func(_ context.Context, role, _ string, _ []string) error {
				if role == "B" && !failed {
					failed = true
					return tc.err
				}
				return nil
			}
			sess, _, _ := rolesSession(t, model)
			if out := answered(t, sess, agent.Rules{}); len(out) != 2 || !strings.Contains(out[1], tc.want) {
				t.Errorf("the message came to %q, want %q in it", out, tc.want)
			}
			if got := model.of("B").requests; got != tc.requests {
				t.Errorf("the agent made %d model requests, want %d", got, tc.requests)
			}
		})
	}
}
