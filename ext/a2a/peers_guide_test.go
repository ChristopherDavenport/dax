package a2a_test

import (
	"context"
	"strings"
	"testing"

	"github.com/ChristopherDavenport/agentsession"
	"github.com/ChristopherDavenport/openresponses"

	"github.com/ChristopherDavenport/dax/agent"
	daxa2a "github.com/ChristopherDavenport/dax/ext/a2a"
	"github.com/ChristopherDavenport/dax/ext/agents"
	"github.com/ChristopherDavenport/dax/extension"
	"github.com/ChristopherDavenport/dax/policy"
)

// NoCreate, dax's agents setting off, leaves peer_create out, whatever
// the sub-agent default, and keeps peer_send and peers.
func TestNoCreateLeavesPeerCreateOut(t *testing.T) {
	model := &toolsSeen{}
	sess, err := agent.New(t.Context(), agent.Options{
		Model: "scripted", Streamer: model, Dir: t.TempDir(), UserDir: t.TempDir(),
		Store:      agentsession.NewMemoryStore(),
		Policy:     &policy.Settings{Builtin: true, Fallback: "ask"},
		Extensions: []extension.Extension{daxa2a.New(daxa2a.Options{Subagent: scriptedSub, NoCreate: true})},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()
	if _, err := agent.Drive(context.Background(), sess, agent.Rules{}, openresponses.UserText("go")); err != nil {
		t.Fatal(err)
	}
	model.mu.Lock()
	defer model.mu.Unlock()
	if _, ok := model.tools[daxa2a.CreateTool]; ok {
		t.Errorf("%s is offered under NoCreate", daxa2a.CreateTool)
	}
	for _, name := range []string{daxa2a.SendTool, daxa2a.ListTool} {
		if _, ok := model.tools[name]; !ok {
			t.Errorf("%s is not offered, want it offered", name)
		}
	}
}

// The guide says what the session can do with peers: the whole of it
// when a peer can be created, how to carry on a conversation when the
// peers are the configured ones alone, and nothing with neither.
func TestTheGuideFollowsThePeersTheSessionHas(t *testing.T) {
	const (
		create     = "let peers do the reading"
		create2    = "peer_create, then peer_send to its default conversation"
		configured = "Peers are agents you hold a conversation with."
		converse   = "Name the conversation when you keep several with one peer"
	)
	remote := []daxa2a.Remote{{Name: "staging", URL: "https://agents.example"}}
	noDefault := agents.Options{Models: []agents.ModelEntry{{Name: "deep", Model: "m", Use: "hard work"}}}
	for _, tc := range []struct {
		name      string
		opts      daxa2a.Options
		want, not []string
	}{
		{name: "a sub-agent model", opts: daxa2a.Options{Subagent: scriptedSub}, want: []string{create, create2, converse}, not: []string{configured}},
		{name: "a catalogue with a default", opts: daxa2a.Options{Subagent: catalogue}, want: []string{create, converse}, not: []string{configured}},
		{name: "configured peers and creation", opts: daxa2a.Options{Subagent: scriptedSub, Remotes: remote}, want: []string{create, converse}, not: []string{configured}},
		{name: "configured peers alone", opts: daxa2a.Options{Remotes: remote}, want: []string{configured, converse}, not: []string{create, create2, "peer_create"}},
		{name: "configured peers, creation off", opts: daxa2a.Options{Subagent: scriptedSub, Remotes: remote, NoCreate: true}, want: []string{configured, converse}, not: []string{create, create2, "peer_create"}},
		{name: "none", opts: daxa2a.Options{}},
		{name: "a catalogue with no default", opts: daxa2a.Options{Subagent: noDefault}},
		{name: "creation off", opts: daxa2a.Options{Subagent: scriptedSub, NoCreate: true}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := daxa2a.New(tc.opts).Instructions
			if len(tc.want) == 0 && got != "" {
				t.Errorf("a guide with no peers to be had:\n%s", got)
			}
			for _, want := range tc.want {
				if !strings.Contains(got, want) {
					t.Errorf("the guide lacks %q:\n%s", want, got)
				}
			}
			for _, not := range tc.not {
				if strings.Contains(got, not) {
					t.Errorf("the guide carries %q:\n%s", not, got)
				}
			}
		})
	}
}

// peer_create and the guide to it are offered together, by the options
// the extension was made with. A sub-agent model the session alone
// names, as a front's /new after a resume leaves it, offers neither.
func TestPeerCreateAndItsGuideAreOfferedTogether(t *testing.T) {
	for _, tc := range []struct {
		name   string
		sub    agents.Options
		live   string
		create bool
	}{
		{name: "a sub-agent model in the options", sub: scriptedSub, create: true},
		{name: "one the session alone names", live: "scripted"},
		{name: "both", sub: scriptedSub, live: "other", create: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			model := &toolsSeen{}
			sess, err := agent.New(t.Context(), agent.Options{
				Model: "scripted", Streamer: model, Dir: t.TempDir(), UserDir: t.TempDir(),
				Store: agentsession.NewMemoryStore(), SubagentModel: tc.live,
				Policy:     &policy.Settings{Builtin: true, Fallback: "ask"},
				Extensions: []extension.Extension{daxa2a.New(daxa2a.Options{Subagent: tc.sub})},
			})
			if err != nil {
				t.Fatal(err)
			}
			defer sess.Close()
			if _, err := agent.Drive(t.Context(), sess, agent.Rules{}, openresponses.UserText("go")); err != nil {
				t.Fatal(err)
			}
			model.mu.Lock()
			defer model.mu.Unlock()
			if _, ok := model.tools[daxa2a.CreateTool]; ok != tc.create {
				t.Errorf("%s offered %v, want %v", daxa2a.CreateTool, ok, tc.create)
			}
			if got := strings.Contains(sess.Agent().Config().Instructions, "let peers do the reading"); got != tc.create {
				t.Errorf("the guide to creating peers is there %v, want %v", got, tc.create)
			}
		})
	}
}
