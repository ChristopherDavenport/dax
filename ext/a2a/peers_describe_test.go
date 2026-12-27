//go:build oldroute

package a2a_test

import (
	"context"
	"strings"
	"sync"
	"testing"

	"github.com/ChristopherDavenport/openresponses"
)

// descSeen answers "done" and keeps the description of each tool of
// the main agent's first request.
type descSeen struct {
	mu    sync.Mutex
	descs map[string]string
}

func (s *descSeen) CreateStream(_ context.Context, req openresponses.Request, sink openresponses.EventSink) error {
	s.mu.Lock()
	if s.descs == nil {
		s.descs = map[string]string{}
		for _, t := range req.Tools {
			if f, ok := t.(*openresponses.FunctionTool); ok {
				s.descs[f.Name] = f.Description
			}
		}
	}
	s.mu.Unlock()
	return say(openresponses.NewEmitter(sink, openresponses.NewResponse(req)), "done")
}

// peer_create and peer_send say what a model needs to give a peer side
// work: the default tools, the looking tools for an investigation, what
// a peer sees, working at once, and reviewing a report; and they do not
// name task.
func TestPeerToolsSayWhatSideWorkNeeds(t *testing.T) {
	model := &descSeen{}
	catalogueRun(t, model, scriptedSub)
	model.mu.Lock()
	defer model.mu.Unlock()
	create, send := model.descs["peer_create"], model.descs["peer_send"]
	t.Logf("peer_create: %s", create)
	t.Logf("peer_send: %s", send)
	for _, want := range []string{
		"unless you name others in tools: read, write, edit, glob, grep, ls, bash",
		`only the tools that look: tools: ["read","glob","grep","ls","bash"]`,
		"It sees only what you send it",
		"Several peers may work at once; give them separate files",
		"Review what a peer reports before relying on it",
		"in the same response: the two run in that order",
	} {
		if !strings.Contains(create, want) {
			t.Errorf("peer_create's description lacks %q", want)
		}
	}
	if !strings.Contains(send, "Review a peer's report before relying on it") || !strings.Contains(send, "whole brief") {
		t.Errorf("peer_send's description = %q", send)
	}
	for name, d := range map[string]string{"peer_create": create, "peer_send": send} {
		if strings.Contains(d, "task") {
			t.Errorf("%s's description names task: %q", name, d)
		}
	}
}
