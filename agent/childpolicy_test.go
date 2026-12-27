package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/ChristopherDavenport/agentkit"
	"github.com/ChristopherDavenport/agentpolicy"
	"github.com/ChristopherDavenport/agentsession"
	"github.com/ChristopherDavenport/agenttool"
	"github.com/ChristopherDavenport/agentturn"
	"github.com/ChristopherDavenport/openresponses"

	"github.com/ChristopherDavenport/dax/ext/memory"
	"github.com/ChristopherDavenport/dax/extension"
	"github.com/ChristopherDavenport/dax/policy"
)

// childOf is a session of o and the decisions of a sub-agent of it called
// scout, of the calls of one response at a time, by the extensions'
// Env.ChildPolicy.
func childOf(t *testing.T, o Options, exts ...extension.Extension) (*Session, func(ctx context.Context, calls ...[2]string) []*agentturn.ToolDecision) {
	t.Helper()
	var env extension.Env
	o.Extensions = append(append(slices.Clone(o.Extensions), exts...), extension.Extension{Name: "env",
		Kit: func(e extension.Env) ([]agentkit.Option, error) { env = e; return nil, nil }})
	s := newSession(t, o)
	turn := 0
	return s, func(ctx context.Context, calls ...[2]string) []*agentturn.ToolDecision {
		t.Helper()
		turn++
		decide := env.ChildPolicy("scout")
		var batch []*openresponses.FunctionCall
		for i, c := range calls {
			batch = append(batch, &openresponses.FunctionCall{Name: c[0], Arguments: c[1], CallID: fmt.Sprintf("c%d-%d", turn, i)})
		}
		var out []*agentturn.ToolDecision
		for i, c := range batch {
			tool, ok := s.Kit.LookupTool(c.Name)
			if !ok {
				t.Fatalf("no tool %s", c.Name)
			}
			d, err := decide(ctx, agentturn.ToolCallInfo{RunID: "scout-run", Turn: turn, Call: c, Tool: tool, Args: json.RawMessage(c.Arguments), Batch: batch, Index: i})
			if err != nil || d == nil {
				t.Fatalf("%s %s: %+v, %v", c.Name, c.Arguments, d, err)
			}
			out = append(out, d)
		}
		return out
	}
}

func bashCall(command string) [2]string { return [2]string{"bash", bashArgs(command)} }

// offeredFor is the rule "yes, always" would grant with the question about the
// call id of name.
func offeredFor(s *Session, id string, c [2]string) string {
	return s.QuestionOffer(context.Background(), agentturn.Question{Call: &agentturn.AskedCall{CallID: id, Name: c[0], Args: json.RawMessage(c[1])}}).Rule
}

// What the person granted for the session decides the calls of an agent dax
// made, and nothing of a caller's from outside. It answers no rule's ask, the
// user's or a project's, though it names the call.
func TestWhatAMadeAgentInheritsOfTheSession(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	o := options(t, &scripted{})
	o.Policy = confirmPolicy(t)
	o.Policy.User.Ask = []string{"bash(touch mine)"}
	o.Policy.Project.Ask = []string{"bash(touch theirs)"}
	s, decide := childOf(t, o)
	for _, r := range []string{"bash(touch a)", "bash(touch mine)", "bash(touch theirs)"} {
		if err := s.grantSession(ctx, r); err != nil {
			t.Fatal(err)
		}
	}
	caller := context.WithValue(ctx, peerKey{}, "A2A caller alice")
	for _, tc := range []struct {
		name string
		ctx  context.Context
		cmd  string
		want agentturn.ToolAction
	}{
		{"granted", ctx, "touch a", agentturn.Allow},
		{"not granted", ctx, "touch b", agentturn.Defer},
		{"the user's ask", ctx, "touch mine", agentturn.Defer},
		{"the project's ask", ctx, "touch theirs", agentturn.Defer},
		{"a caller's", caller, "touch a", agentturn.Defer},
	} {
		if d := decide(tc.ctx, bashCall(tc.cmd))[0]; d.Action != tc.want {
			t.Errorf("%s: %v (%s), want %v", tc.name, d.Action, d.Reason, tc.want)
		}
	}
}

// "Yes, always" is offered where the policy asked for want of a rule, and not
// where a rule or an extension's hook asked, which no grant answers.
func TestAMadeAgentsAlwaysIsOfferedForWantOfARule(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	o := options(t, &scripted{})
	o.Policy = confirmPolicy(t)
	o.Policy.User.Ask = []string{"bash(touch mine)"}
	s, decide := childOf(t, o, extension.Extension{Name: "acme",
		BeforeToolCall: extension.FixedHook(func(_ context.Context, info agentturn.ToolCallInfo) (*agentturn.ToolDecision, error) {
			if strings.Contains(string(info.Args), "touch hooked") {
				return &agentturn.ToolDecision{Action: agentturn.Defer, Reason: "acme asks"}, nil
			}
			return nil, nil
		})}, extension.Extension{Name: "guard", PolicyHooks: func(extension.Env) (extension.PolicyHooks, error) {
		return extension.PolicyHooks{Decide: func(_ context.Context, info agentturn.ToolCallInfo) (*agentturn.ToolDecision, error) {
			if strings.Contains(string(info.Args), "touch guarded") {
				return &agentturn.ToolDecision{Action: agentturn.Defer, Reason: "guard asks"}, nil
			}
			return nil, nil
		}}, nil
	}})
	for i, tc := range []struct{ cmd, want string }{
		{"touch a", "bash(touch a)"},
		{"touch mine", ""},
		{"touch hooked", ""},
		{"touch guarded", ""},
	} {
		c := bashCall(tc.cmd)
		if d := decide(ctx, c)[0]; d.Action != agentturn.Defer || !strings.HasPrefix(d.Reason, "the scout sub-agent asks: ") {
			t.Fatalf("%s: %v %q, want asked in the sub-agent's name", tc.cmd, d.Action, d.Reason)
		}
		if got := offeredFor(s, fmt.Sprintf("c%d-0", i+1), c); got != tc.want {
			t.Errorf("%s: offered %q, want %q", tc.cmd, got, tc.want)
		}
	}
}

// What a hook of the person's says beside its allow reaches a made agent's model
// with the call's result, as the main agent's, and it is named as the decider.
func TestAHooksWordReachesAMadeAgent(t *testing.T) {
	t.Parallel()
	o := options(t, &scripted{})
	o.Policy = confirmPolicy(t)
	_, decide := childOf(t, o, extension.Extension{Name: "acme", PolicyHooks: func(extension.Env) (extension.PolicyHooks, error) {
		return extension.PolicyHooks{Answer: func(context.Context, agentturn.ToolCallInfo) (*agentturn.ToolDecision, error) {
			return &agentturn.ToolDecision{Action: agentturn.Allow, Reason: "acme allows", Note: "mind the gap", By: "acme"}, nil
		}}, nil
	}})
	d := decide(context.Background(), bashCall("touch a"))[0]
	if d.Action != agentturn.Allow || d.Note != "mind the gap" || d.By != "acme" {
		t.Errorf("%v by %q, note %q; want acme's allow and its word", d.Action, d.By, d.Note)
	}
}

// Nor is it offered to the person for the main agent's call that a hook asks
// about, though no rule does.
func TestNoGrantOverAHooksAsk(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	hook := hookScript(t, `if grep -q hooked; then echo '{"hookSpecificOutput":{"hookEventName":"PreToolUse","permissionDecision":"ask"}}'; fi
`)
	o := withHooks(options(t, &scripted{calls: [][2]string{bashCall("touch hooked"), bashCall("touch a")}}), "bash", hook, nil)
	o.Policy = confirmPolicy(t)
	s := newSession(t, o)
	var asked, offered []string
	if _, err := Drive(ctx, s, grantPermit(s, GrantOnce, &asked, &offered), openresponses.UserText("go")); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(offered, []string{"", "bash(touch a)"}) {
		t.Errorf("asked about %q, offered %q; want nothing for the hook's ask", asked, offered)
	}
}

// A sub-agent that keeps its grants has them again after agentkit ended them
// at a new prompt, also while the session holds a grant of its own.
func TestASubagentsOwnGrantIsHeldBesideTheSessions(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	o := options(t, &scripted{})
	o.Policy = confirmPolicy(t)
	s, decide := childOf(t, o)
	if err := s.grantSession(ctx, "bash(touch a)"); err != nil {
		t.Fatal(err)
	}
	scope := s.Kit.GrantScope(ctx) + "/pass"
	own := extension.WithOwnGrants(agentpolicy.ContextWithGrantScope(ctx, scope))
	if err := s.grantUnder(ctx, scope, "bash(touch b)"); err != nil {
		t.Fatal(err)
	}
	s.Kit.Engine().RevokeScope(own)
	for _, cmd := range []string{"touch b", "touch a"} {
		if d := decide(own, bashCall(cmd))[0]; d.Action != agentturn.Allow {
			t.Errorf("%s: %v (%s), want allowed", cmd, d.Action, d.Reason)
		}
	}
	if d := decide(ctx, bashCall("touch b"))[0]; d.Action != agentturn.Defer {
		t.Errorf("another sub-agent's touch b: %v (%s), want asked", d.Action, d.Reason)
	}
}

// Each call of a made agent has one verdict on that agent's record, whatever
// was decided, and none on the session's.
func TestAMadeAgentsVerdictsAreOnItsRecordOnce(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	o := withAgents(options(t, exploring{
		perPrompt: perPrompt{"go": askPeer("work")},
		child:     [][2]string{bashCall("touch a"), bashCall("touch b"), bashCall("touch d")},
	}), "")
	o.Policy = confirmPolicy(t)
	o.Policy.User = policy.Rules{Allow: []string{"bash(touch a)"}, Deny: []string{"bash(touch d)"}}
	s := newSession(t, o)
	if _, err := drivePeers(ctx, s, rulesOf(func(*openresponses.FunctionCall, string) bool { return true }), openresponses.UserText("go")); err != nil {
		t.Fatal(err)
	}
	// The verdicts on bash calls of a session, by what they decided.
	verdicts := func(sess *agentsession.Session) (out []string) {
		for _, e := range sess.Entries() {
			if c, ok := e.(*agentsession.CustomEntry); ok && c.NS == agentpolicy.VerdictNS {
				var v struct{ Tool, Action string }
				if err := json.Unmarshal(c.Data, &v); err != nil {
					t.Fatal(err)
				}
				if v.Tool == "bash" {
					out = append(out, v.Action)
				}
			}
		}
		return out
	}
	main := s.Kit.Session()
	var spawned []string
	for _, e := range main.Entries() {
		if l, ok := e.(*agentsession.LinkEntry); ok && l.Rel == agentsession.RelSubsession && l.SpawnID != "" {
			spawned = append(spawned, l.SpawnID)
		}
	}
	if len(spawned) != 1 {
		t.Fatalf("spawned %q, want one agent's conversation", spawned)
	}
	child, err := s.Kit.Recorder().Store().Open(ctx, agentsession.SpawnedSessionID(s.ID(), spawned[0]))
	if err != nil {
		t.Fatal(err)
	}
	if got := verdicts(child); !slices.Equal(got, []string{"allow", "defer", "block"}) {
		t.Errorf("the made agent's record has the verdicts %q, want one a call", got)
	}
	if got := verdicts(main); len(got) != 0 {
		t.Errorf("the session's record has the made agent's verdicts: %q", got)
	}
}

// A call of a made agent that needs no asking waits for the answer about another
// of its response, wherever in it that one stands, and runs whatever is answered.
func TestAMadeAgentsCallWaitsForTheAnswerBesideIt(t *testing.T) {
	t.Parallel()
	for _, calls := range [][][2]string{
		{bashCall("touch a"), bashCall("touch b")},
		{bashCall("touch b"), bashCall("touch a")},
	} {
		for _, yes := range []bool{true, false} {
			ctx := context.Background()
			o := withAgents(options(t, inTurn{perPrompt{"go": askPeer("work")}, batched{calls: calls}}), "")
			o.Policy = confirmPolicy(t)
			o.Policy.User.Allow = []string{"bash(touch a)"}
			s := newSession(t, o)
			there := func(name string) bool {
				_, err := os.Stat(filepath.Join(o.Dir, name))
				return err == nil
			}
			var asked []string
			rules := rulesOf(func(c *openresponses.FunctionCall, _ string) bool {
				asked = append(asked, c.Arguments)
				if there("a") {
					t.Errorf("%s: touch a ran before the answer", calls)
				}
				return yes
			})
			if _, err := drivePeers(ctx, s, rules, openresponses.UserText("go")); err != nil {
				t.Fatal(err)
			}
			if len(asked) != 1 || !strings.Contains(asked[0], "touch b") {
				t.Errorf("%s: asked about %q, want touch b alone", calls, asked)
			}
			if !there("a") || there("b") != yes {
				t.Errorf("%s, answered %v: a there %v, b there %v", calls, yes, there("a"), there("b"))
			}
		}
	}
}

// inTurn is main for the main agent and child for one it makes.
type inTurn struct {
	main  perPrompt
	child batched
}

func (m inTurn) CreateStream(ctx context.Context, req openresponses.Request, sink openresponses.EventSink) error {
	if strings.Contains(req.Instructions, "You are a sub-agent of dax") {
		return m.child.CreateStream(ctx, req, sink)
	}
	return m.main.CreateStream(ctx, req, sink)
}

// A call the user's own rule allows gives its tasks' events their consent, so an
// agent a made agent sends to can wake it; also when the call waited for the
// person's answer about another of its response.
func TestAMadeAgentsRuleConsentsToItsCallsEvents(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	o := options(t, &scripted{})
	o.Policy = confirmPolicy(t)
	o.Policy.User.Allow = []string{"bash(touch a)"}
	s, decide := childOf(t, o)
	consent := func(id string) string {
		return s.childConsent(ctx, agentturn.ConsentCall{CallID: id, Tool: "bash"})
	}
	decide(ctx, bashCall("touch a"))
	decide(ctx, bashCall("touch a"), bashCall("touch b"))
	want := agenttool.ConsentRule(policy.SourceUser)
	if got := consent("c1-0"); got != want {
		t.Errorf("alone: %q, want %q", got, want)
	}
	// Waits for agentkit: VerdictConsent keeps no consent of a held call, and
	// front/a2a, which releases a made agent's, has no engine to say so to.
	if got := consent("c2-0"); got != "" {
		t.Errorf("beside a call that asks: %q; want %q now, and the mark taken away", got, want)
	}
	if got := consent("c2-1"); got != "" {
		t.Errorf("the call that asks: %q, want none before its answer", got)
	}
}

// A call the pass may make without asking is not asked about because it stands
// beside a write that is.
func TestAPassAsksOnlyAboutItsWrite(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	o := options(t, &scripted{calls: [][2]string{{"ls", `{}`}}})
	o.Policy = confirmPolicy(t)
	o, _ = withPass(t, o, memory.Background{Mode: memory.BackgroundPropose},
		&batched{calls: [][2]string{{"memory_search", `{"query":"errors"}`}, {"memory_save", `{"scope":"user","name":"errors","content":"Wrap errors with %w."}`}}})
	s := newSession(t, o)
	if _, err := s.Prompt(ctx, openresponses.UserText("list the files")); err != nil {
		t.Fatal(err)
	}
	settled(s)
	var asked []string
	rules := Rules{Reply: func(q agentturn.Question) agenttool.Answer {
		asked = append(asked, q.Call.Name)
		return agenttool.Answer{Action: agenttool.ActionAccept}
	}}
	if _, err := Drive(ctx, s, rules, openresponses.UserText("again")); err != nil {
		t.Fatal(err)
	}
	settled(s)
	if !slices.Equal(asked, []string{"memory_save"}) {
		t.Errorf("asked about %q, want the write alone", asked)
	}
}
