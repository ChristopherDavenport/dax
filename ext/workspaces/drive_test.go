package workspaces_test

// A message to a peer is answered later: its call returns at once with a task,
// and the answer comes as the call's late result. So a scripted peer that sent
// one ends its turn, and reads the answer as what the call returned, and an
// order waits for the answers and the runs they start.

import (
	"context"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ChristopherDavenport/agentturn"
	"github.com/ChristopherDavenport/openresponses"

	"github.com/ChristopherDavenport/dax/agent"
)

// sentTo is in the output of an agent_send that handed its message to a task.
const sentTo = "The answer follows when the task ends or waits."

// making and closing begin what a call that makes or closes a workspace returns,
// in the place of its result, which follows as a message's answer does.
const (
	making  = "Making the workspace "
	closing = "Closing the workspace "
)

// lateSend is an agent_send's late result as its frame words it: the call, and
// what it holds.
var lateSend = regexp.MustCompile(`(?s)^\[The late result of your call "([^"]+)" \("agent_send"\).*?<<<delivered-data\n(.*)\ndelivered-data>>>`)

// sentInput is the input a model is sent, with each message's late result in
// the place of what its call returned.
func sentInput(req openresponses.Request) (openresponses.Items, error) {
	presented, _, err := openresponses.Present(req, "test")
	if err != nil {
		return nil, err
	}
	answers := map[string]string{}
	for _, it := range presented.Input {
		if m, ok := it.(*openresponses.Message); ok && m.Role == openresponses.RoleUser {
			if late := lateSend.FindStringSubmatch(m.Text()); late != nil {
				answers[late[1]] = late[2]
			}
		}
	}
	var out openresponses.Items
	for _, it := range presented.Input {
		switch v := it.(type) {
		case *openresponses.Message:
			if v.Role == openresponses.RoleUser && lateSend.MatchString(v.Text()) {
				continue
			}
		case *openresponses.FunctionCallOutput:
			if answer, ok := answers[v.CallID]; ok {
				o := *v
				o.Output.Text = answer
				it = &o
			}
		}
		out = append(out, it)
	}
	return out, nil
}

// answered waits until every call of s whose output holds one of going, sentTo's
// or a workspace's, has its late result and s is idle, approving by r what a run a
// late result started stopped on.
func answered(t *testing.T, ctx context.Context, s *agent.Session, r agent.Rules, going ...string) {
	t.Helper()
	for {
		if err := s.Agent().WaitForIdle(ctx); err != nil {
			t.Fatal(err)
		}
		out := map[string]bool{}
		for _, it := range s.State().Transcript {
			o, ok := it.(*openresponses.FunctionCallOutput)
			if !ok {
				continue
			}
			if _, late := openresponses.ItemLate(o); late {
				delete(out, o.CallID)
			} else if slices.ContainsFunc(going, func(g string) bool { return strings.Contains(o.Output.Text, g) }) {
				out[o.CallID] = true
			}
		}
		if len(out) == 0 {
			return
		}
		if len(s.State().Pending) > 0 {
			end, err := agent.Drive(ctx, s, r)
			if err != nil || end.Reason != agentturn.ReasonDone {
				t.Fatalf("approving what an answer's run stopped on: %v, %+v", err, end)
			}
			continue
		}
		select {
		case <-ctx.Done():
			t.Fatalf("messages were never answered: %v", out)
		case <-time.After(10 * time.Millisecond):
		}
	}
}

// outputs are what the calls of items answered: each call's late result in the
// transcript where it has one.
func outputs(transcript agentturn.Transcript, items openresponses.Items) []string {
	late := map[string]string{}
	for _, it := range transcript {
		if o, ok := it.(*openresponses.FunctionCallOutput); ok {
			if _, is := openresponses.ItemLate(o); is {
				late[o.CallID] = o.Output.Text
			}
		}
	}
	var out []string
	for _, it := range items {
		if o, ok := it.(*openresponses.FunctionCallOutput); ok {
			if _, is := openresponses.ItemLate(o); is {
				continue
			}
			if answer, ok := late[o.CallID]; ok {
				out = append(out, answer)
			} else {
				out = append(out, o.Output.Text)
			}
		}
	}
	return out
}
