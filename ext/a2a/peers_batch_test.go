package a2a_test

// An agent_create and the agent_send that follows it, written in one response.

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/ChristopherDavenport/openresponses"

	"github.com/ChristopherDavenport/dax/agent"
	daxa2a "github.com/ChristopherDavenport/dax/ext/a2a"
)

// Two create and send pairs of one response run alongside each other: the
// agents answer only when both have a request in.
func TestTwoCreateAndSendPairsRunAtOnce(t *testing.T) {
	t.Parallel()
	var both sync.WaitGroup
	both.Add(2)
	model := &roles{hook: func(ctx context.Context, _, _ string, _ []string) error {
		both.Done()
		met := make(chan struct{})
		go func() { both.Wait(); close(met) }()
		select {
		case <-met:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}, answers: map[string]func([]string) string{
		"A": func([]string) string { return "one answers" },
		"B": func([]string) string { return "two answers" },
	}}
	sess, _, _ := rolesSession(t, inOneResponse(model,
		made("one", "A", ""), sendAgent("one", "first"), made("two", "B", ""), sendAgent("two", "second")))
	out := answered(t, sess, agent.Rules{})
	if len(out) != 4 {
		t.Fatalf("outputs %q", out)
	}
	for i, want := range []string{"Created the agent one", "one answers", "Created the agent two", "two answers"} {
		if !strings.Contains(out[i], want) {
			t.Errorf("output %d = %q, want %q in it", i, out[i], want)
		}
	}
}

// A send written before its create is not helped: the agent does not exist when
// it runs.
func TestASendBeforeItsCreateFails(t *testing.T) {
	t.Parallel()
	sess, _, _ := rolesSession(t, inOneResponse(&roles{}, sendAgent("scout", "look"), made("scout", "S", "")))
	if out := answered(t, sess, agent.Rules{}); len(out) != 2 || !strings.Contains(out[0], `there is no agent "scout"`) || !strings.Contains(out[1], "Created the agent scout") {
		t.Errorf("outputs %q, want the send refused and the creation done", out)
	}
}

// A create the policy asks about (a model no entry names), followed by its send:
// approved, the send finds the agent; refused, it says there is no such agent.
func TestACreateTheUserIsAskedAboutAndItsSend(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		allow bool
		want  [2]string
	}{
		{"approved", true, [2]string{"Created the agent scout", "S says: "}},
		{"refused", false, [2]string{"the user denied this call", `there is no agent "scout"`}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			sess, _, _ := rolesSession(t, inOneResponse(&roles{}, made("scout", "S", `,"model":"some-other-model"`), sendAgent("scout", "look")))
			var mu sync.Mutex
			var asked []string
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			if _, err := driven(t, ctx, sess, agent.Rules{Permit: func(_ *openresponses.FunctionCall, reason string) agent.PermitAnswer {
				mu.Lock()
				defer mu.Unlock()
				asked = append(asked, reason)
				return agent.PermitAnswer{Allow: tc.allow}
			}}, openresponses.UserText("go")); err != nil {
				t.Fatal(err)
			}
			mu.Lock()
			defer mu.Unlock()
			if len(asked) != 1 || !strings.Contains(asked[0], "run an agent on model some-other-model") {
				t.Errorf("asked %q, want one question about the model", asked)
			}
			// A refusal may end the run, so the outputs are the whole transcript's.
			out := cameOf(sess)
			if len(out) != 2 || !strings.Contains(out[0], tc.want[0]) || !strings.Contains(out[1], tc.want[1]) {
				t.Errorf("outputs %q, want %q", out, tc.want)
			}
		})
	}
}

// A session may create 256 peers, and the 257th is refused, naming the limit.
func TestASessionMayCreate256Peers(t *testing.T) {
	t.Parallel()
	var calls [][2]string
	for i := range 257 {
		calls = append(calls, made(fmt.Sprintf("p%d", i), "P", ""))
	}
	sess, _, _ := rolesSession(t, inOneResponse(&roles{}, calls...))
	created, refused := 0, 0
	for _, o := range answered(t, sess, agent.Rules{}) {
		switch {
		case strings.Contains(o, "Created the agent"):
			created++
		case strings.Contains(o, "this session has created 256 agents, the most it may; send to one of them with "+daxa2a.AgentSendTool):
			refused++
		default:
			t.Errorf("output %.200q", o)
		}
	}
	if created != 256 || refused != 1 {
		t.Errorf("%d peers created and %d refused, want 256 and 1", created, refused)
	}
}
