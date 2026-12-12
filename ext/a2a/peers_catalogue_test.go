package a2a_test

// Created peers under the model catalogue: peer_create offered only with
// a sub-agent default, its model argument as task's, an entry by its
// name, a role refused, and a peer recorded on a role built again.

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ChristopherDavenport/agentsession"
	"github.com/ChristopherDavenport/agentturn"
	"github.com/ChristopherDavenport/openresponses"

	"github.com/ChristopherDavenport/dax/agent"
	daxa2a "github.com/ChristopherDavenport/dax/ext/a2a"
	"github.com/ChristopherDavenport/dax/ext/agents"
	"github.com/ChristopherDavenport/dax/ext/coding"
	"github.com/ChristopherDavenport/dax/extension"
	"github.com/ChristopherDavenport/dax/policy"
)

// toolsSeen answers "done" and keeps the main agent's first request's
// tools: each name and its model property's description.
type toolsSeen struct {
	mu    sync.Mutex
	tools map[string]string
}

func (s *toolsSeen) CreateStream(_ context.Context, req openresponses.Request, sink openresponses.EventSink) error {
	s.mu.Lock()
	if s.tools == nil {
		s.tools = map[string]string{}
		for _, t := range req.Tools {
			f, ok := t.(*openresponses.FunctionTool)
			if !ok {
				continue
			}
			raw, _ := json.Marshal(f.Parameters)
			var schema struct {
				Properties map[string]struct {
					Description string `json:"description"`
				} `json:"properties"`
			}
			_ = json.Unmarshal(raw, &schema)
			s.tools[f.Name] = schema.Properties["model"].Description
		}
	}
	s.mu.Unlock()
	em := openresponses.NewEmitter(sink, openresponses.NewResponse(req))
	msg, err := em.Message(openresponses.PhaseFinalAnswer)
	if err != nil {
		return err
	}
	if err := msg.Text("done"); err != nil {
		return err
	}
	if err := msg.Close(); err != nil {
		return err
	}
	return em.Complete()
}

// catalogue is a sub-agent catalogue of two entries over the scripted
// model, fast the default.
var catalogue = agents.Options{Models: []agents.ModelEntry{
	{Name: "fast", Provider: "p", Model: "scripted", Use: "quick work", Default: true},
	{Name: "deep", Provider: "p", Model: "scripted", Use: "hard work"},
}}

// catalogueRun runs one turn of a session over model with sub as the
// sub-agent options of dax-a2a and of the extensions in extra.
func catalogueRun(t *testing.T, model openresponses.Streamer, sub agents.Options, extra ...extension.Extension) *agentturn.RunEnd {
	t.Helper()
	sess, err := agent.New(t.Context(), agent.Options{
		Model: "scripted", Streamer: model, Dir: t.TempDir(), UserDir: t.TempDir(),
		Store:      agentsession.NewMemoryStore(),
		Policy:     &policy.Settings{Builtin: true, Fallback: "ask", User: policy.Rules{Allow: []string{daxa2a.CreateTool, daxa2a.SendTool}}},
		Extensions: append([]extension.Extension{coding.New(0), daxa2a.New(daxa2a.Options{Subagent: sub})}, extra...),
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { sess.Close() })
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	end, err := agent.Drive(ctx, sess, agent.Rules{}, openresponses.UserText("go"))
	if err != nil || end.Reason != agentturn.ReasonDone {
		t.Fatalf("the run: %+v, %v", end, err)
	}
	return end
}

// With no sub-agent default there is no side unit to create, as there is
// no task: peer_create is not offered, and peer_send and peers stay for
// the configured peers. With one, peer_create's model argument says
// what task's says, byte for byte.
func TestPeerCreateFollowsTheSubagentDefault(t *testing.T) {
	cases := []struct {
		name   string
		sub    agents.Options
		create bool
		desc   string
	}{
		{name: "none", sub: agents.Options{}},
		{name: "a catalogue with no default", sub: agents.Options{Models: []agents.ModelEntry{{Name: "deep", Model: "scripted", Use: "hard work"}}}},
		{name: "a sub-agent model", sub: agents.Options{Model: "scripted"}, create: true,
			desc: "The model the sub-agent runs: scripted (default), the sub-agent model. Or a model id as the provider spells it, which asks the user first"},
		{name: "a catalogue", sub: catalogue, create: true,
			desc: "The model the sub-agent runs, by the name of one of these entries: deep (p): hard work; fast (p): quick work (default). Or a model id as the provider spells it, which asks the user first"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			model := &toolsSeen{}
			catalogueRun(t, model, tc.sub, agents.New(tc.sub))
			model.mu.Lock()
			defer model.mu.Unlock()
			t.Logf("tools: %v", model.tools)
			for _, name := range []string{daxa2a.SendTool, daxa2a.ListTool} {
				if _, ok := model.tools[name]; !ok {
					t.Errorf("%s is not offered, want it offered", name)
				}
			}
			desc, ok := model.tools[daxa2a.CreateTool]
			if ok != tc.create {
				t.Fatalf("%s offered = %v, want %v", daxa2a.CreateTool, ok, tc.create)
			}
			if !ok {
				return
			}
			if desc != tc.desc {
				t.Errorf("%s's model description = %q, want %q", daxa2a.CreateTool, desc, tc.desc)
			}
			if task, ok := model.tools["task"]; ok && task != desc {
				t.Errorf("task's model description = %q, peer_create's %q, want the same", task, desc)
			}
		})
	}
}

// A peer_create names an entry by its name, which runs without asking,
// or leaves the model out for the default; a role is refused, naming
// the entries.
func TestPeerCreateNamesAnEntryNotARole(t *testing.T) {
	cases := []struct {
		name, model, want string
	}{
		{name: "an entry", model: `"deep"`, want: "Created the peer reviewer on scripted"},
		{name: "the default", model: `""`, want: "Created the peer reviewer on scripted"},
		{name: "main", model: `"main"`, want: `model "main": there are no roles; name one of the entries deep, fast`},
		{name: "subagent", model: `"subagent"`, want: `model "subagent": there are no roles`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			model := &peerScript{calls: [][2]string{
				{daxa2a.CreateTool, `{"name":"reviewer","description":"reviews","model":` + tc.model + `}`},
			}}
			out := outputs(catalogueRun(t, model, catalogue))
			if len(out) != 1 || !strings.Contains(out[0], tc.want) {
				t.Errorf("peer_create = %q, want %q", out, tc.want)
			}
		})
	}
}

// A peer created before the catalogue, on a role, is built again on the
// resume on the model the role resolved to, not refused as a role.
func TestAPeerRecordedOnARoleIsBuiltAgain(t *testing.T) {
	store := agentsession.NewMemoryStore()
	dir, userDir := t.TempDir(), t.TempDir()
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	first, err := agent.New(t.Context(), peerOptions(&peerScript{}, store, dir, userDir))
	if err != nil {
		t.Fatal(err)
	}
	if end, err := agent.Drive(ctx, first, agent.Rules{}, openresponses.UserText("go")); err != nil || end.Reason != agentturn.ReasonDone {
		first.Close()
		t.Fatalf("the first session's run: %+v, %v", end, err)
	}
	def := daxa2a.Definition{Name: "reviewer", Description: "reviews", Instructions: "You are the " + peerMarker + " reviewer.", Model: "main", ResolvedModel: "scripted"}
	if _, err := first.Recorder().Annotate(ctx, daxa2a.PeerNS, def); err != nil {
		first.Close()
		t.Fatal(err)
	}
	mainID := first.ID()
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}

	model := &peerScript{calls: [][2]string{{daxa2a.SendTool, `{"peer":"reviewer","input":"one"}`}}}
	resumed, err := agent.Resume(t.Context(), peerOptions(model, store, dir, userDir), mainID)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { resumed.Close() })
	end, err := agent.Drive(ctx, resumed, agent.Rules{}, openresponses.UserText("go on"))
	if err != nil || end.Reason != agentturn.ReasonDone {
		t.Fatalf("the resumed session's run: %+v, %v", end, err)
	}
	out := outputs(end)
	if len(out) != 1 || !strings.Contains(out[0], "peer saw 1 user messages: [one]") {
		t.Errorf("peer_send to the peer recorded on main = %q, want its answer", out)
	}
}
