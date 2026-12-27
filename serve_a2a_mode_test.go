package dax

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/ChristopherDavenport/agentsession"
	"github.com/ChristopherDavenport/agenttool"
	"github.com/ChristopherDavenport/agentturn"
	"github.com/ChristopherDavenport/openresponses"
	"github.com/a2aproject/a2a-go/a2a"

	"github.com/ChristopherDavenport/dax/agent"
	"github.com/ChristopherDavenport/dax/policy"
)

// An A2A caller's calls are decided as the default mode decides them,
// whatever mode the person put the served session in, at start or
// since: under bypassPermissions or acceptEdits a peer's bash, write
// and its sub-agent's write are still put to a view, and refused with
// none attached.
func TestAnA2ACallerIsNotUnderTheUsersMode(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		start string // the mode the session starts in
		set   string // the mode switched to before the call
		m     func() *steps
		file  string
	}{
		{"bash under /mode bypassPermissions", "", policy.ModeBypass, func() *steps { return &steps{parent: [][2]string{{"bash", `{"command":"touch PEER"}`}}} }, "PEER"},
		{"bash started in bypassPermissions (--no-policy)", policy.ModeBypass, "", func() *steps { return &steps{parent: [][2]string{{"bash", `{"command":"touch PEER"}`}}} }, "PEER"},
		{"write under /mode acceptEdits", "", policy.ModeAcceptEdits, func() *steps {
			return &steps{parent: [][2]string{{"write", `{"path":"PEER","content":"x"}`}}}
		}, "PEER"},
		{"a sub-agent's write under /mode bypassPermissions", "", policy.ModeBypass, func() *steps {
			return &steps{parent: askPeer("write the file"), child: [][2]string{{"write", `{"path":"NOTED","content":"x"}`}}}
		}, "NOTED"},
	} {
		for _, view := range []bool{true, false} {
			name := tc.name + ", no view"
			if view {
				name = tc.name + ", a view declines"
			}
			t.Run(name, func(t *testing.T) {
				m := tc.m()
				rig := startRig(t, m, policy.Rules{Allow: []string{"agent_create", "agent_send"}}, func(o *agent.Options) {
					if tc.start != "" {
						o.Policy.Mode = tc.start
					}
				}, nil, false)
				if tc.set != "" {
					if _, err := rig.sess.SetMode(t.Context(), tc.set); err != nil {
						t.Fatal(err)
					}
				}
				s := serveA2A(t, rig, false, t.TempDir())
				v := &answeringView{}
				if view {
					v.attach(t, s.rig.sess, agenttool.ActionDecline)
				}
				task, err := send(t, s.client(aliceToken), say("c1", "make it"))
				if err != nil {
					t.Fatal(err)
				}
				if task.Status.State != a2a.TaskStateCompleted {
					t.Fatalf("task %s, want completed", task.Status.State)
				}
				if _, err := os.Stat(filepath.Join(s.rig.dir, tc.file)); err == nil {
					t.Errorf("%s was made: the caller's call ran under the person's mode", tc.file)
				}
				// The file's absence says nothing if the peer never ran:
				// its model was asked, and its first answer is the write.
				m.mu.Lock()
				ran := m.childAsked
				m.mu.Unlock()
				if len(m.child) > 0 && ran == 0 {
					t.Error("the peer never ran")
				}
				if asked := v.questions(); view && len(asked) != 1 {
					t.Errorf("the view was asked %q, want the call", asked)
				}
			})
		}
	}
}

// A mode switch while an A2A caller's run goes leaves its calls where
// they were: the switch to bypassPermissions made while the peer's
// first call is asked about does not let its second run unasked.
func TestAModeSwitchDuringAPeersRunDoesNotReachIt(t *testing.T) {
	t.Parallel()
	rig := startRig(t, &steps{parent: [][2]string{{"bash", `{"command":"touch A"}`}, {"bash", `{"command":"touch B"}`}}}, policy.Rules{}, nil, nil, false)
	s := serveA2A(t, rig, false, t.TempDir())
	var (
		mu    sync.Mutex
		asked []string
		once  sync.Once
		serr  error
	)
	defer viewed{s.rig.sess}.Subscribe(func(ctx context.Context, ev agentturn.Event) error {
		if q, ok := ev.(*agentturn.Question); ok {
			mu.Lock()
			asked = append(asked, q.Elicitation.Message)
			mu.Unlock()
			once.Do(func() { _, serr = s.rig.sess.SetMode(context.WithoutCancel(ctx), policy.ModeBypass) })
			go s.rig.sess.Reply(context.WithoutCancel(ctx), q.ID, agenttool.Answer{Action: agenttool.ActionAccept})
		}
		return nil
	})()
	if _, err := send(t, s.client(aliceToken), say("c1", "make them")); err != nil {
		t.Fatal(err)
	}
	if serr != nil {
		t.Fatal(serr)
	}
	if mode, _ := s.rig.sess.Mode(); mode != policy.ModeBypass {
		t.Fatalf("the served session is in %q", mode)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(asked) != 2 || !strings.Contains(asked[1], "touch B") {
		t.Errorf("asked %q, want both calls, the second after the switch", asked)
	}
}

// A caller is held at least as strictly as the person: in dontAsk,
// switched to or started in (a project's default_mode), a caller's
// call that would ask is refused without asking an attached view
// (#145's review, R2-M3).
func TestAnA2ACallerIsRefusedInDontAsk(t *testing.T) {
	t.Parallel()
	for _, started := range []bool{false, true} {
		t.Run(map[bool]string{false: "/mode dontAsk", true: "started in dontAsk"}[started], func(t *testing.T) {
			rig := startRig(t, &steps{parent: [][2]string{{"bash", `{"command":"touch PEER"}`}}}, policy.Rules{}, func(o *agent.Options) {
				if started {
					o.Policy.Mode = policy.ModeDontAsk
				}
			}, nil, false)
			if !started {
				if _, err := rig.sess.SetMode(t.Context(), policy.ModeDontAsk); err != nil {
					t.Fatal(err)
				}
			}
			s := serveA2A(t, rig, false, t.TempDir())
			v := &answeringView{}
			v.attach(t, s.rig.sess, agenttool.ActionAccept)
			if _, err := send(t, s.client(aliceToken), say("c1", "make it")); err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(filepath.Join(s.rig.dir, "PEER")); err == nil {
				t.Error("PEER was made")
			}
			if asked := v.questions(); len(asked) != 0 {
				t.Errorf("the view was asked %q, want the call refused unasked", asked)
			}
			if got := strings.Join(decisions(s.session("c1")), "\n"); !strings.Contains(got, "dontAsk") {
				t.Errorf("the conversation's decisions:\n%s\nwant dontAsk's refusal", got)
			}
		})
	}
}

// An A2A caller never reads the person's conversations: its
// conversation_search fails before anything is searched, though the
// served session is one of this project's (#157).
func TestAnA2ACallerCannotSearchThePersonsConversations(t *testing.T) {
	t.Parallel()
	m := &steps{parent: [][2]string{{"conversation_search", `{"query":"zebra"}`}}}
	rig := startRig(t, m, policy.Rules{}, nil, nil, false)
	if _, err := agent.Drive(t.Context(), rig.sess, agent.Rules{}, openresponses.UserText("the launch code is zebra")); err != nil {
		t.Fatal(err)
	}
	s := serveA2A(t, rig, false, t.TempDir())
	if _, err := send(t, s.client(aliceToken), say("c1", "find the code")); err != nil {
		t.Fatal(err)
	}
	var outs []string
	for _, e := range s.session("c1").Entries() {
		if it, ok := e.(*agentsession.ItemEntry); ok {
			if o, ok := it.Item.(*openresponses.FunctionCallOutput); ok {
				outs = append(outs, o.Output.Text)
			}
		}
	}
	got := strings.Join(outs, "\n")
	if strings.Contains(got, "launch code") || !strings.Contains(got, agent.ErrPeerSearch.Error()) {
		t.Errorf("the caller's search gave %q; want it refused", got)
	}
}
