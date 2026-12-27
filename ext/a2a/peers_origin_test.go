package a2a

// What a nested peer's run takes from the call that sent it its message
// (peers_loops.go, originOf).

import (
	"context"
	"testing"

	"github.com/ChristopherDavenport/agentkit"
	"github.com/ChristopherDavenport/agentpolicy"
	"github.com/ChristopherDavenport/agenttool"
	"github.com/ChristopherDavenport/agentturn"
	"github.com/ChristopherDavenport/agentturn/session"

	"github.com/ChristopherDavenport/dax/extension"
)

// kitEnv is an Env that has a kit and nothing else.
type kitEnv struct{ extension.Env }

func (kitEnv) Kit() *agentkit.Kit { return &agentkit.Kit{} }

func (kitEnv) Log(string, ...any) {}

func (kitEnv) SharedTasks(context.Context, func(string) bool) []extension.SharedTask { return nil }

// noTasks is a Tasks that starts nothing.
type noTasks struct{ agenttool.Tasks }

// A nested peer's run context is the request's with the creating
// conversation's recorder, run, session and grant scope on it, and
// nothing else of the call that sent the message: no call, elicitor,
// tasks or transcript of it.
func TestANestedPeersContextCarriesOnlyTheCreatingConversationsIdentity(t *testing.T) {
	t.Parallel()
	rec := &session.Recorder{}
	origin := agentkit.ContextWithRecorder(context.Background(), rec)
	origin = agentturn.ContextWithRunID(origin, "run-of-origin")
	origin = session.ContextWithSessionID(origin, "session-of-origin")
	origin = agentpolicy.ContextWithGrantScope(origin, "scope-of-origin")
	origin = agenttool.WithCall(origin, agenttool.Call{ID: "call-of-origin"})
	origin = agenttool.ContextWithElicitor(origin, func(context.Context, agenttool.Elicitation) (agenttool.Answer, error) {
		return agenttool.Answer{}, nil
	})
	origin = agenttool.ContextWithTasks(origin, noTasks{})
	origin = agentturn.ContextWithTranscript(origin, agentturn.Transcript{})

	// has are the values of a call that must not reach the peer.
	has := map[string]func(context.Context) bool{
		"a call":       func(ctx context.Context) bool { _, ok := agenttool.CallFrom(ctx); return ok },
		"an elicitor":  func(ctx context.Context) bool { _, ok := agenttool.ElicitorFrom(ctx); return ok },
		"tasks":        func(ctx context.Context) bool { _, ok := agenttool.TasksFrom(ctx); return ok },
		"a transcript": func(ctx context.Context) bool { _, ok := agentturn.TranscriptFromContext(ctx); return ok },
	}
	for what, on := range has {
		if !on(origin) {
			t.Fatalf("the origin context lacks %s, so the test proves nothing of it", what)
		}
	}

	c := &peerSet{hub: &hub{env: kitEnv{}}, key: "main"}
	p := &peer{c: c, name: "bee"}
	c.origins = map[string]context.Context{c.ownerOf(SpawnIDGen("bee", 0, "main")): origin}

	got := p.originOf(context.Background(), SpawnIDGen("bee", 0, "main"))
	for what, on := range has {
		if on(got) {
			t.Errorf("the nested peer's context has %s of the origin's", what)
		}
	}
	if r := agentkit.RecorderFromContext(got); r != rec {
		t.Errorf("recorder = %p, want the creating conversation's %p", r, rec)
	}
	if id := agentturn.RunIDFromContext(got); id != "run-of-origin" {
		t.Errorf("run ID = %q, want the origin's", id)
	}
	if id := session.SessionIDFromContext(got); id != "session-of-origin" {
		t.Errorf("session ID = %q, want the origin's", id)
	}
	if s := agentpolicy.GrantScopeFromContext(got); s != "scope-of-origin" {
		t.Errorf("grant scope = %q, want the origin's", s)
	}
}
