package dax

// dax-workspaces over a real box server in process, on the fake maker (no docker): what
// the box serves, what of it reaches a model, what runs unasked and where a copy's work
// goes.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ChristopherDavenport/agentkit"
	"github.com/ChristopherDavenport/agenttool"
	mcpclient "github.com/ChristopherDavenport/agenttool/mcpclient"
	"github.com/ChristopherDavenport/agentturn"
	workspace "github.com/ChristopherDavenport/agentworkspace"
	"github.com/ChristopherDavenport/openresponses"
	wsbox "github.com/ChristopherDavenport/workspace-mcp/box"
	wscommand "github.com/ChristopherDavenport/workspace-mcp/command"
	"github.com/ChristopherDavenport/workspace-mcp/connect"

	"github.com/ChristopherDavenport/dax/agent"
	"github.com/ChristopherDavenport/dax/ext/a2a"
	"github.com/ChristopherDavenport/dax/ext/agents"
	"github.com/ChristopherDavenport/dax/ext/coding"
	"github.com/ChristopherDavenport/dax/ext/tasks"
	"github.com/ChristopherDavenport/dax/ext/workspaces"
	"github.com/ChristopherDavenport/dax/extension"
	"github.com/ChristopherDavenport/dax/internal/boxconfig"
	"github.com/ChristopherDavenport/dax/internal/boxplace"
	"github.com/ChristopherDavenport/dax/policy"
)

// prompted is a model that makes, for each prompt it knows, that prompt's calls in turn,
// whatever else comes between (a task's end), and the peers' own.
type prompted struct {
	mu    sync.Mutex
	calls map[string][][2]string
	child [][2]string
	// sent are the tools of the last request of a caller or the person, and childSaw
	// what the last call of a peer's answered.
	sent     []string
	childSaw string
	// childSent and childTold are a peer's last request's tools and instructions.
	childSent []string
	childTold string
	// peers are the models of the peers whose instructions hold their mark.
	peers map[string]*peerModel
}

func (m *prompted) CreateStream(ctx context.Context, req openresponses.Request, sink openresponses.EventSink) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for mark, p := range m.peers {
		if strings.Contains(req.Instructions, mark) {
			return p.answer(req, sink)
		}
	}
	child := strings.Contains(req.Instructions, "You are a sub-agent of dax")
	var calls [][2]string
	var sent []string
	for _, tl := range req.Tools {
		if f, ok := tl.(*openresponses.FunctionTool); ok {
			sent = append(sent, f.Name)
		}
	}
	if child {
		calls, m.childSent, m.childTold = m.child, sent, req.Instructions
	} else {
		m.sent = sent
	}
	// The calls answered since the prompt, by ID: a call's late result is another
	// output of a call that was answered already.
	step, task, seen := 0, "", map[string]bool{}
	input := req.Input
	if child {
		input = answeredInput(req)
		// A peer that sent a message waits for its answer.
		if unanswered(input) {
			return openresponses.NewEmitter(sink, openresponses.NewResponse(req)).Complete()
		}
	}
	for _, it := range input {
		switch v := it.(type) {
		case *openresponses.Message:
			if c, ok := m.calls[v.Text()]; ok && !child && v.Role == openresponses.RoleUser {
				calls, step = c, 0
			} else if child && v.Role == openresponses.RoleUser {
				step = 0
			}
		case *openresponses.FunctionCallOutput:
			if !seen[v.CallID] {
				seen[v.CallID] = true
				step++
			}
			if found := startedTask.FindStringSubmatch(v.Output.Text); found != nil {
				task = found[1]
			}
			if child {
				m.childSaw = v.Output.Text
			}
		}
	}
	em := openresponses.NewEmitter(sink, openresponses.NewResponse(req))
	if step < len(calls) {
		call, err := em.FunctionCall("", calls[step][0])
		if err != nil {
			return err
		}
		if err := call.Arguments(strings.ReplaceAll(calls[step][1], "$TASK", task)); err != nil {
			return err
		}
		if err := call.Close(); err != nil {
			return err
		}
		return em.Complete()
	}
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

// startedTask finds the id of a task a call started, which $TASK in a later call of the
// script names.
var startedTask = regexp.MustCompile(`running as task "?([0-9a-f]{32}|\w+/[0-9a-f-]{36}/\w+)`)

// spacesRig is a session with dax-workspaces over a box server on the fake maker.
type spacesRig struct {
	s     *agent.Session
	opts  agent.Options
	env   extension.Env
	b     *boxWorkspaces
	m     *peerFakeMaker
	model *prompted
	// asked are the calls the person was asked about, and why, and deny refuses them.
	asked, why []string
	deny       []string
}

// newSpacesRig is that session; own gives it a place of its own on the box server, as a
// --box session's has, which it calls box.
func newSpacesRig(t *testing.T, own bool, edit func(*agent.Options)) *spacesRig {
	t.Helper()
	ctx := context.Background()
	r := &spacesRig{m: newPeerFakeMaker(t), model: &prompted{calls: map[string][][2]string{}}}
	// The limits and the words a box host config's defaults give.
	b, err := newBoxWorkspaces(ctx, boxconfig.HostConfig{}, boxconfig.Request{}, 0)
	if err != nil {
		t.Fatal(err)
	}
	r.b = b
	r.b.srv = &boxplace.Server{BoxServer: &wscommand.BoxServer{Server: boxOver(t, r.m)}}
	if own {
		link, err := r.b.Open(ctx)
		if err != nil {
			t.Fatal(err)
		}
		c, err := mcpclient.Connect(ctx, link.Transport, append(link.Options, mcpclient.WithPrefix("mcp__own"))...)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { c.Close() })
		lc := link.Bind(ctx, c).(*connect.Box)
		made, err := lc.Make(ctx, connect.BoxMake{Mode: workspace.ModeClone})
		if err != nil {
			t.Fatal(err)
		}
		r.b.own, r.b.ownID = lc, made.ID
	}
	base := t.TempDir()
	o := agent.Options{
		Model: "echo", Streamer: r.model, Dir: base, WorkspaceName: "box",
		Root: filepath.Join(base, "sessions"), UserDir: filepath.Join(base, "user"),
		MCPTrustFile: filepath.Join(base, "user", "mcp-trust.json"),
		Policy:       &policy.Settings{Builtin: true, Fallback: "ask"},
		Extensions: []extension.Extension{coding.New(0), a2a.New(a2a.Options{Subagent: agents.Options{Model: "echo"}}), tasks.New(), workspaces.New(r.b),
			{Name: "capture", Kit: func(e extension.Env) ([]agentkit.Option, error) { r.env = e; return nil, nil }}},
	}
	if edit != nil {
		edit(&o)
	}
	s, err := agent.New(ctx, o)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	r.s, r.opts = s, o
	return r
}

// run prompts the model to make calls, approving what is asked but what deny names, and
// waits for the tasks they started. It answers what the calls answered.
func (r *spacesRig) run(t *testing.T, calls ...[2]string) []string {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	r.model.mu.Lock()
	prompt := "step " + string(rune('a'+len(r.model.calls)))
	r.model.calls[prompt] = calls
	r.model.mu.Unlock()
	before := len(r.outputs())
	// A peer's call the policy asks about comes as a question, also after its
	// message's call has returned: the rig is there to answer all along.
	var asked sync.Mutex
	defer r.s.Answering()()
	defer r.s.Subscribe(func(_ context.Context, ev agentturn.Event) error {
		q, ok := ev.(*agentturn.Question)
		if !ok {
			return nil
		}
		go func(q agentturn.Question) {
			asked.Lock()
			if q.Call != nil {
				r.asked, r.why = append(r.asked, q.Call.Name), append(r.why, q.Elicitation.Message)
			}
			asked.Unlock()
			_ = r.s.Reply(ctx, q.ID, agenttool.Answer{Action: agenttool.ActionAccept})
		}(*q)
		return nil
	})()
	end, err := agent.Drive(ctx, r.s, agent.Rules{
		Permit: func(c *openresponses.FunctionCall, reason string) agent.PermitAnswer {
			asked.Lock()
			defer asked.Unlock()
			r.asked, r.why = append(r.asked, c.Name), append(r.why, reason)
			return agent.PermitAnswer{Allow: !slices.Contains(r.deny, c.Name)}
		},
	}, openresponses.UserText(prompt))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := awaitTasks(ctx, r.s, end, func(_ context.Context, e *agentturn.RunEnd) (*agentturn.RunEnd, error) { return e, nil }); err != nil {
		t.Fatal(err)
	}
	return r.outputs()[before:]
}

// outputs are what the person's calls answered, a task's end after its call among them.
func (r *spacesRig) outputs() []string {
	var out []string
	transcript := r.s.Agent().State().Transcript
	answers := sendAnswers(transcript)
	for _, it := range transcript {
		switch v := it.(type) {
		case *openresponses.FunctionCallOutput:
			// A send's answer stands where its call's output was.
			if answer, ok := answers[v.CallID]; ok {
				if _, late := openresponses.ItemLate(v); !late {
					out = append(out, answer)
				}
				continue
			}
			out = append(out, v.Output.Text)
		case *openresponses.Message:
			if v.Role != openresponses.RoleAssistant && !strings.HasPrefix(v.Text(), "step ") {
				out = append(out, v.Text())
			}
		}
	}
	return out
}

func (r *spacesRig) create(t *testing.T, args string) string {
	t.Helper()
	out := strings.Join(r.run(t, [2]string{"workspace_create", args}), "\n")
	if !strings.Contains(out, "is made") {
		t.Fatalf("workspace_create %s: %s", args, out)
	}
	return out
}

// place is the fake maker's place a made workspace's tools run in.
func (r *spacesRig) place(t *testing.T, name string) *fakePeerPlace {
	t.Helper()
	for _, m := range r.s.Kit.MCPServers() {
		if m.Remote.Name("") != "mcp__"+name+"__" {
			continue
		}
		for _, tl := range m.Remote.Tools() {
			if tl.Name() == "mcp__"+name+"__bash" {
				res, err := tl.Execute(context.Background(), agenttool.Call{ID: "pwd", Args: json.RawMessage(`{"command":"pwd -P"}`)})
				if err != nil {
					t.Fatal(err)
				}
				for _, id := range r.m.order {
					if strings.Contains(res.Output.Text, r.m.dirOf(id)+"\n") {
						return r.m.place(id)
					}
				}
			}
		}
	}
	t.Fatalf("no place of %s", name)
	return nil
}

func bashCall(workspace, command string) [2]string {
	a, _ := json.Marshal(map[string]string{"command": command})
	return [2]string{"mcp__" + workspace + "__bash", string(a)}
}

// harnessTools are the box's tools that act on a place (ext/workspaces' own list).
var harnessTools = []string{"make", "return", "abandon", "status", "discards", "sweep", "derive", "reopen", "bring", "land", "drop", "derived"}

// A made workspace's harness tools are offered to no model, found by no name, given to no
// peer and run by no call, though the grant of its tools covers their names.
func TestTheHarnessToolsReachNoModel(t *testing.T) {
	t.Parallel()
	// A copy, whose place the fake maker ends if it is returned or abandoned.
	r := newSpacesRig(t, true, nil)
	r.create(t, `{"name":"w","from":"box"}`)
	made := r.place(t, "w")
	var offered []string
	for _, tl := range r.s.Tools() {
		offered = append(offered, tl.Name)
	}
	if !slices.Contains(offered, "mcp__w__bash") || !slices.Contains(offered, "mcp__w__fetch") {
		t.Fatalf("offered %v", offered)
	}
	for _, name := range harnessTools {
		full := "mcp__w__" + name
		if slices.Contains(offered, full) {
			t.Errorf("%s is offered", full)
		}
		if _, ok := r.env.Tool(full); ok {
			t.Errorf("Env.Tool finds %s", full)
		}
		if tl, err := r.env.StartTool(context.Background(), full); tl != nil || err != nil {
			t.Errorf("StartTool(%s) = %v, %v", full, tl, err)
		}
	}
	out := r.run(t, [2]string{"agent_create", `{"name":"p","description":"d","tools":["mcp__w__return"]}`},
		[2]string{"mcp__w__abandon", `{}`}, [2]string{"mcp__w__return", `{}`})
	if len(out) != 3 || !strings.Contains(out[0], "mcp__w__return is not one of your tools") ||
		strings.Contains(out[1], `"repos"`) || strings.Contains(out[2], `"repos"`) {
		t.Errorf("answered %q", out)
	}
	if slices.ContainsFunc(r.model.sent, func(n string) bool { return n == "mcp__w__return" || n == "mcp__w__make" }) {
		t.Errorf("sent %v", r.model.sent)
	}
	if r.m.place(made.id).state != workspace.StateWorking {
		t.Errorf("the place is %s", r.m.place(made.id).state)
	}
}

// A yes to the create lets every tool of the workspace run unasked, fetch among them;
// a deny or an ask of the person's that names one still holds. The create asks and says
// what a yes covers, unless a rule of the person's allows it; a drop asks though a rule
// allows the close.
func TestWhatAsks(t *testing.T) {
	t.Parallel()
	const covers = "after a yes every tool in the workspace runs unasked, with no network"
	const ignored = "takes its ignored files, but for those whose names look like a secret's"
	all := [][2]string{bashCall("w", "echo ran"), {"mcp__w__read", `{"path":"README"}`}, {"mcp__w__fetch", `{"ecosystem":"go"}`}}
	for _, c := range []struct {
		name  string
		rules policy.Rules
		asked []string
		// refused is how many of the workspace's calls do not run.
		refused int
	}{
		{name: "no rules", asked: []string{"workspace_create"}},
		{name: "the create allowed", rules: policy.Rules{Allow: []string{"workspace_create"}}},
		{name: "an ask of the create", rules: policy.Rules{Ask: []string{"workspace_create"}}, asked: []string{"workspace_create"}},
		{name: "a deny of one tool", rules: policy.Rules{Deny: []string{"mcp__w__bash"}}, asked: []string{"workspace_create"}, refused: 1},
		{name: "an ask of one tool", rules: policy.Rules{Ask: []string{"mcp__w__fetch"}}, asked: []string{"workspace_create", "mcp__w__fetch"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			r := newSpacesRig(t, false, func(o *agent.Options) { o.Policy.User = c.rules })
			r.create(t, `{"name":"w"}`)
			out := r.run(t, all...)
			if !slices.Equal(r.asked, c.asked) {
				t.Errorf("asked %v, want %v", r.asked, c.asked)
			}
			if i := slices.Index(r.asked, "workspace_create"); i >= 0 && (!strings.Contains(r.why[i], covers) || !strings.Contains(r.why[i], ignored)) {
				t.Errorf("the create asked %q", r.why[i])
			}
			// bash's, read's and fetch's own answers (fetch's is its task's end).
			all, ran := strings.Join(out, "\n"), 0
			for _, answer := range []string{"[exit 0]", "the project", `"ran":`} {
				if strings.Contains(all, answer) {
					ran++
				}
			}
			if ran != 3-c.refused {
				t.Errorf("%d of the calls ran: %q", ran, out)
			}
		})
	}
	t.Run("a group", func(t *testing.T) {
		t.Parallel()
		r := newSpacesRig(t, false, nil)
		grouped := [2]string{"workspace_create", `{"name":"w","group":"site"}`}
		// The person's box host config allows none, so nobody is asked.
		if out := strings.Join(r.run(t, grouped), "\n"); len(r.asked) != 0 || !strings.Contains(out, `"groups": true`) {
			t.Fatalf("asked %v: %s", r.asked, out)
		}
		r.b.groups = true
		r.create(t, grouped[1])
		if len(r.asked) != 1 || !strings.Contains(r.why[0], covers) || !strings.Contains(r.why[0], `the other workspaces of the group "site" reach each other on every port`) {
			t.Errorf("asked %v: %q", r.asked, r.why)
		}
	})
	// A rule for the making, as one written before there were groups, is none for joining.
	for name, c := range map[string]struct {
		allow []string
		asked int
	}{
		"the create allowed":           {[]string{"workspace_create"}, 1},
		"the create and another group": {[]string{"workspace_create", "workspace_group(other)"}, 1},
		"the create and the group":     {[]string{"workspace_create", "workspace_group(site)"}, 0},
	} {
		t.Run("a group, "+name, func(t *testing.T) {
			t.Parallel()
			r := newSpacesRig(t, false, func(o *agent.Options) { o.Policy.User.Allow = c.allow })
			r.b.groups = true
			r.create(t, `{"name":"w","group":"site"}`)
			if len(r.asked) != c.asked || c.asked > 0 && !strings.Contains(r.why[0], `the group "site"`) {
				t.Errorf("asked %v: %q, want %d", r.asked, r.why, c.asked)
			}
			n := len(r.asked)
			r.create(t, `{"name":"x"}`)
			if len(r.asked) != n {
				t.Errorf("one in no group asked, though its making is allowed: %q", r.why)
			}
		})
	}
	t.Run("a drop", func(t *testing.T) {
		t.Parallel()
		// A copy, whose place the fake maker ends when it is abandoned.
		r := newSpacesRig(t, true, func(o *agent.Options) {
			o.Policy.User.Allow = []string{"workspace_close", "workspace_create"}
		})
		r.create(t, `{"name":"w","from":"box"}`)
		made := r.place(t, "w")
		r.deny = []string{"workspace_close"}
		r.run(t, [2]string{"workspaces", `{}`}, [2]string{"workspace_close", `{"name":"w","drop_work":true}`})
		if !slices.Equal(r.asked, []string{"workspace_close"}) || !strings.Contains(r.why[0], "this throws away the work of w") {
			t.Fatalf("asked %v: %q", r.asked, r.why)
		}
		if r.m.place(made.id).state != workspace.StateWorking {
			t.Fatalf("a refused drop left the place %s", r.m.place(made.id).state)
		}
		r.deny = nil
		out := r.run(t, [2]string{"workspace_close", `{"name":"w","drop_work":true}`})
		if len(r.asked) != 2 || r.m.place(made.id).state != workspace.StateGone || !strings.Contains(strings.Join(out, "\n"), "its work is dropped") {
			t.Errorf("asked %v; %q; the place is %s", r.asked, out, r.m.place(made.id).state)
		}
	})
}

// From the directory, work done with the workspace's tools comes back as a named branch.
// From the box's place and from a made workspace, it is brought into that one.
func TestWhereACopysWorkGoes(t *testing.T) {
	t.Parallel()
	const commit = "echo two > two.txt && git add two.txt && git -c user.name=t -c user.email=t@t commit -qm two"
	r := newSpacesRig(t, true, nil)
	r.create(t, `{"name":"a"}`)
	a := r.place(t, "a")
	r.run(t, bashCall("a", commit))
	if out := strings.Join(r.run(t, [2]string{"workspace_close", `{"name":"a"}`}), "\n"); !strings.Contains(out, "landed on dax/main") {
		t.Errorf("closing one made from the directory: %s", out)
	}
	if a.parent != "" {
		t.Errorf("made from the directory, the place was derived from %s", a.parent)
	}
	r.create(t, `{"name":"b","from":"box"}`)
	r.create(t, `{"name":"c","from":"b"}`)
	b, c := r.place(t, "b"), r.place(t, "c")
	if b.parent != r.b.ownID || c.parent != b.id {
		t.Fatalf("b derived from %q, c from %q; the box's place is %s", b.parent, c.parent, r.b.ownID)
	}
	r.run(t, bashCall("c", commit))
	out := strings.Join(r.run(t, [2]string{"workspace_close", `{"name":"c"}`}, [2]string{"mcp__b__bash", `{"command":"git log --format=%s -1 brought/c/main"}`}), "\n")
	if !strings.Contains(out, "brought into the workspace b") || !strings.Contains(out, "refs/heads/brought/c/main") || !strings.Contains(out, "two") {
		t.Errorf("closing a copy of a made workspace: %s", out)
	}
	if out := strings.Join(r.run(t, [2]string{"workspace_close", `{"name":"b"}`}), "\n"); !strings.Contains(out, "brought into the workspace box") {
		t.Errorf("closing a copy of the box: %s", out)
	}
	if got := peerGit(t, r.m.dirOf(r.b.ownID), "for-each-ref", "--format=%(refname)", "refs/heads/brought"); got != "refs/heads/brought/b/main" {
		t.Errorf("the box's place has %q", got)
	}
}

// A close cancelled while the box brings the work still ends with the workspace closed.
func TestACancelDuringABringDoesNotCutIt(t *testing.T) {
	t.Parallel()
	r := newSpacesRig(t, true, nil)
	r.create(t, `{"name":"w","from":"box"}`)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	r.m.onBring = cancel
	tl, ok := r.s.Kit.LookupTool("workspace_close")
	if !ok {
		t.Fatal("no workspace_close")
	}
	res, err := tl.Execute(ctx, agenttool.Call{ID: "c", Args: json.RawMessage(`{"name":"w"}`)})
	if err != nil || !strings.Contains(res.Output.Text, "brought into the workspace box") {
		t.Errorf("the close: %q, %v", res.Output.Text, err)
	}
	if ctx.Err() == nil || len(r.s.Info().MCP) != 0 {
		t.Errorf("cancelled: %v; left %+v", ctx.Err(), r.s.Info().MCP)
	}
}

// Plan mode changes nothing: nothing of a workspace made before it runs, for the main
// agent or a peer, whatever the person's rules allow, and leaving plan gives it back. A
// workspace's read is refused too: the box's tools say nothing over MCP of only looking.
func TestPlanModeChangesNothing(t *testing.T) {
	t.Parallel()
	bash := bashCall("w", "echo ran")
	changes := [][2]string{bash,
		{"mcp__w__write", `{"path":"new.txt","content":"x"}`},
		{"mcp__w__edit", `{"path":"README","old_string":"the","new_string":"a"}`},
		{"workspace_close", `{"name":"w"}`},
		{"workspace_close", `{"name":"w","drop_work":true}`},
		{"workspace_create", `{"name":"x"}`},
	}
	r := newSpacesRig(t, true, func(o *agent.Options) {
		o.Policy.User.Allow = []string{"workspace_create", "workspace_close", "mcp__w__bash", "mcp__w__write", "mcp__w__edit", "agent_create", "agent_send"}
	})
	r.create(t, `{"name":"w","from":"box"}`)
	w := r.place(t, "w")
	r.model.child = [][2]string{bash}
	send := [2]string{"agent_send", `{"agent":"p","input":"go"}`}
	r.run(t, [2]string{"agent_create", `{"name":"p","description":"d","tools":["mcp__w__bash"]}`}, send)
	if !strings.Contains(r.model.childSaw, "ran\n") {
		t.Fatalf("the peer's call before plan: %q", r.model.childSaw)
	}
	if _, err := r.s.SetMode(context.Background(), policy.ModePlan); err != nil {
		t.Fatal(err)
	}
	for _, c := range changes {
		// A deny of the mode's says so; a refusal of the hook's says plan mode.
		out := strings.Join(r.run(t, c), "\n")
		if !strings.Contains(out, "plan mode") && !strings.Contains(out, "denied") && !strings.Contains(out, "unknown tool") {
			t.Errorf("in plan, %s %s answered %q", c[0], c[1], out)
		}
	}
	if out := strings.Join(r.run(t, [2]string{"mcp__w__read", `{"path":"README"}`}), "\n"); !strings.Contains(out, "plan mode") {
		t.Errorf("in plan, read answered %q", out)
	}
	r.model.childSaw = ""
	r.run(t, send)
	if !strings.Contains(r.model.childSaw, "plan mode") {
		t.Errorf("in plan, the peer's bash answered %q", r.model.childSaw)
	}
	if r.m.place(w.id).state != workspace.StateWorking || len(r.s.Info().MCP) != 1 || len(r.asked) != 0 {
		t.Errorf("in plan: the place is %s, %d servers, asked %v", r.m.place(w.id).state, len(r.s.Info().MCP), r.asked)
	}
	if _, err := r.s.SetMode(context.Background(), policy.ModeDefault); err != nil {
		t.Fatal(err)
	}
	if out := strings.Join(r.run(t, bash), "\n"); !strings.Contains(out, "ran\n") || len(r.asked) != 0 {
		t.Errorf("out of plan, bash answered %q, asked %v", out, r.asked)
	}
}

// A peer handed a workspace's tool has it no longer once the workspace closes, and no workspace
// of the name is made again to give it another.
func TestAPeerLosesAClosedWorkspacesTool(t *testing.T) {
	t.Parallel()
	r := newSpacesRig(t, false, nil)
	r.create(t, `{"name":"w"}`)
	r.model.child = [][2]string{bashCall("w", "touch peer-was-here && ls")}
	send := [2]string{"agent_send", `{"agent":"p","input":"go"}`}
	r.run(t, [2]string{"agent_create", `{"name":"p","description":"d","tools":["mcp__w__bash"]}`}, send)
	if !strings.Contains(r.model.childSaw, "peer-was-here") {
		t.Fatalf("the peer's tool did not run while w was open: %q", r.model.childSaw)
	}
	r.run(t, [2]string{"workspace_close", `{"name":"w"}`})
	if got := strings.Join(r.run(t, [2]string{"workspace_create", `{"name":"w"}`}), "\n"); !strings.Contains(got, "the name w cannot be used: choose another") {
		t.Errorf("a second w: %q", got)
	}
	r.model.child = [][2]string{bashCall("w", "touch peer-came-back && ls")}
	r.run(t, send)
	if saw := r.model.childSaw; strings.Contains(saw, "peer-came-back") || !strings.Contains(saw, "mcp__w__bash did not run: its workspace is closed") {
		t.Errorf("after the close the peer's call answered %q", saw)
	}
}

// A peer made to work in a workspace has that workspace's coding tools and statement,
// and none of the session's but those named. The workspace is not closed while the peer
// works; once it is, the peer takes no message, and a resumed session does not build it
// again.
func TestAPeerWorksInAWorkspace(t *testing.T) {
	t.Parallel()
	r := newSpacesRig(t, false, nil)
	r.create(t, `{"name":"w"}`)
	let := filepath.Join(t.TempDir(), "let")
	r.model.child = [][2]string{bashCall("w", "while [ ! -e "+let+" ]; do sleep 0.05; done; echo peer-was-here")}
	create := func(args string) [2]string {
		return [2]string{"agent_create", `{"name":"p","description":"d",` + args + `}`}
	}
	for args, want := range map[string]string{
		`"workspace":"nowhere"`:           `no workspace "nowhere"`,
		`"workspace":"w","workdir":"sub"`: "leave one of them out",
	} {
		if got := strings.Join(r.run(t, create(args)), "\n"); !strings.Contains(got, want) {
			t.Errorf("%s: %q, want %q", args, got, want)
		}
	}
	out := r.run(t, create(`"workspace":"w","tools":["ls"]`),
		[2]string{"agent_send", `{"agent":"p","input":"go"}`},
		[2]string{"workspace_close", `{"name":"w"}`}, touch(let))
	if got := strings.Join(out, "\n"); !strings.Contains(got, "w is not closed: working in it: p") {
		t.Errorf("a close while the peer works: %q", got)
	}
	r.model.mu.Lock()
	sent, told, saw := r.model.childSent, r.model.childTold, r.model.childSaw
	r.model.mu.Unlock()
	for _, want := range []string{"mcp__w__bash", "mcp__w__read", "mcp__w__edit", "ls"} {
		if !slices.Contains(sent, want) {
			t.Errorf("the peer is not offered %s: %v", want, sent)
		}
	}
	for _, no := range []string{"bash", "read", "edit", "mcp__w__fetch", "mcp__w__make", "mcp__w__return"} {
		if slices.Contains(sent, no) {
			t.Errorf("the peer is offered %s: %v", no, sent)
		}
	}
	if !strings.Contains(told, "You work in the workspace w") || !strings.Contains(told, "mcp__w__* tools act in") {
		t.Errorf("the peer is told %q", told)
	}
	if !strings.Contains(saw, "peer-was-here") {
		t.Errorf("the peer's call answered %q", saw)
	}

	// A peer that holds no tool of it cannot give it to one of its own.
	r.model.child = [][2]string{{"agent_create", `{"name":"inner","description":"d","workspace":"w"}`}}
	r.run(t, [2]string{"agent_create", `{"name":"q","description":"d","tools":["agent_create"]}`}, [2]string{"agent_send", `{"agent":"q","input":"go"}`})
	r.model.mu.Lock()
	saw = r.model.childSaw
	r.model.mu.Unlock()
	if !strings.Contains(saw, `no workspace "w"`) {
		t.Errorf("a peer without its tools: %q", saw)
	}

	again := [2]string{"agent_send", `{"agent":"p","input":"again"}`}
	refused := func(when, why string) {
		t.Helper()
		if got := strings.Join(r.run(t, again), "\n"); !strings.Contains(got, why) {
			t.Errorf("a send %s: %q", when, got)
		}
		if got := strings.Join(r.run(t, [2]string{"agents", `{}`}), "\n"); !strings.Contains(got, why) {
			t.Errorf("peers %s: %q", when, got)
		}
	}
	if got := strings.Join(r.run(t, [2]string{"agents", `{}`}), "\n"); !strings.Contains(got, "; workspace w") {
		t.Errorf("peers while it is open: %q", got)
	}
	r.run(t, [2]string{"workspace_close", `{"name":"w"}`})
	refused("after the close", "its workspace w has ended")
	r.resume(t)
	r.create(t, `{"name":"w"}`)
	refused("in a resumed session", "it no longer has its workspace w")
}

// resume closes the rig's session and takes it up again, which leaves no workspace open.
func (r *spacesRig) resume(t *testing.T) {
	t.Helper()
	id := r.s.ID()
	if err := r.s.Close(); err != nil {
		t.Fatal(err)
	}
	s, err := agent.Resume(context.Background(), r.opts, id)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	r.s = s
}

// A resumed session does not give a recorded peer a tool of an ended workspace, nor of a
// later one of the name: the peer goes on without it and is told, and one with none
// left takes no message, which a further resume finds the same.
func TestARecordedPeerDoesNotTakeALaterWorkspacesTool(t *testing.T) {
	t.Parallel()
	r := newSpacesRig(t, false, nil)
	r.create(t, `{"name":"w"}`)
	p, q := &peerModel{}, &peerModel{}
	r.peers(map[string]*peerModel{"MARK-p.": p, "MARK-q.": q})
	create := made("q", `,"tools":["mcp__w__bash"]`)
	r.run(t, made("p", `,"tools":["mcp__w__bash","read"]`), create)
	for _, when := range []string{"resumed", "resumed again"} {
		r.resume(t)
		r.create(t, `{"name":"w"}`)
		out := r.run(t, sendTo("p"), sendTo("q"), [2]string{"agents", `{}`})
		says(t, when+": the send to the peer with a tool left", out[0], "done")
		says(t, when+": it is told", p.told, "You no longer have mcp__w__bash")
		if !slices.Contains(p.offered, "read") || slices.ContainsFunc(p.offered, func(n string) bool { return n == "mcp__w__bash" || n == "bash" }) {
			t.Errorf("%s: it is offered %v", when, p.offered)
		}
		for _, o := range out[1:] {
			says(t, when+": the peer with none left", o, "it no longer has any tool it was given")
		}
	}
	out := r.run(t, [2]string{"agent_close", `{"name":"q"}`}, create)
	says(t, "its name", strings.Join(out, "\n"), "Closed the agent q.", "Made the agent q")
}

// A send that comes while a workspace is being closed, its return under way, is refused,
// though the peer was idle when the close looked. A close that fails leaves it open.
func TestASendDuringACloseIsRefused(t *testing.T) {
	t.Parallel()
	r := newSpacesRig(t, false, nil)
	r.create(t, `{"name":"w"}`)
	r.run(t, [2]string{"agent_create", `{"name":"p","description":"d","workspace":"w"}`})
	var during string
	r.m.returning = func() error {
		send, _ := r.env.Tool("agent_send")
		res, err := send.Execute(context.Background(), agenttool.Call{ID: "during", Args: json.RawMessage(`{"agent":"p","input":"go"}`)})
		during = fmt.Sprint(res.Output.Text, err)
		return errors.New("boom")
	}
	closed := strings.Join(r.run(t, [2]string{"workspace_close", `{"name":"w"}`}), "\n")
	r.m.returning = nil
	if !strings.Contains(during, "its workspace w has ended or is being closed") {
		t.Errorf("a send during the return: %q", during)
	}
	if got := strings.Join(r.run(t, [2]string{"agents", `{}`}), "\n"); !strings.Contains(closed, "w is not closed") || !strings.Contains(got, "; workspace w") || strings.Contains(got, "takes no message") {
		t.Errorf("a close that failed answered %q, and peers then %q", closed, got)
	}
}

// An A2A caller is offered none of the three tools, nor any of a workspace.
func TestAnA2ACallerHasNoWorkspaceTools(t *testing.T) {
	t.Parallel()
	r := newSpacesRig(t, false, nil)
	r.create(t, `{"name":"w"}`)
	cfg := r.s.PeerConfig()
	ts := append(slices.Clone(cfg.Tools), cfg.ToolProvider(context.Background())...)
	for _, tl := range ts {
		if n := tl.Name(); strings.HasPrefix(n, "workspace") || strings.HasPrefix(n, "mcp__w__") {
			t.Errorf("a caller is offered %s", n)
		}
	}
	p, err := r.s.OpenPeer(context.Background(), "")
	if err != nil {
		t.Fatal(err)
	}
	a := agentturn.New(cfg)
	ctx, detach, err := p.Attach(context.Background(), a, "A2A caller")
	if err != nil {
		t.Fatal(err)
	}
	defer detach()
	r.model.calls["hello"] = [][2]string{{"workspaces", `{}`}, {"workspace_create", `{"name":"x"}`}}
	if _, err := a.Prompt(ctx, openresponses.UserText("hello")); err != nil {
		t.Fatal(err)
	}
	if slices.ContainsFunc(r.model.sent, func(n string) bool { return strings.HasPrefix(n, "workspace") }) {
		t.Errorf("a caller was sent %v", r.model.sent)
	}
	if len(r.s.Info().MCP) != 1 {
		t.Errorf("a caller's calls made %+v", r.s.Info().MCP)
	}
}

// A --box session in mode rw makes none, an exiting dax starts nothing, and a box host
// config that does not resolve offers none. A server made here is made once and swept
// through its first workspace.
func TestOpeningAPlace(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	b := &boxWorkspaces{ctx: ctx, rw: true}
	if _, err := b.Open(ctx); err == nil || !strings.Contains(err.Error(), "in a --box session in mode rw") {
		t.Errorf("in mode rw: %v", err)
	}
	// A link connects nothing until its client does, so a name refused first leaves no
	// session: one opened on a server that then closes is refused only at the connect.
	lazy := &boxWorkspaces{ctx: ctx, srv: &boxplace.Server{BoxServer: &wscommand.BoxServer{Server: boxOver(t, newPeerFakeMaker(t))}}}
	link, err := lazy.Open(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := lazy.srv.Server.Close(); err != nil {
		t.Fatal(err)
	}
	if c, err := mcpclient.Connect(ctx, link.Transport); err == nil {
		c.Close()
		t.Error("a closed server took the client")
	}
	atExit.exiting.Store(true)
	_, err = b.Open(ctx)
	atExit.exiting.Store(false)
	if err == nil || !strings.Contains(err.Error(), "exiting") {
		t.Errorf("exiting: %v", err)
	}
	if _, err := newBoxWorkspaces(ctx, boxconfig.HostConfig{}, boxconfig.Request{Profile: "nothing"}, 0); err == nil {
		t.Error("a config that does not resolve offers workspaces")
	}
	if b, err := newBoxWorkspaces(ctx, boxconfig.HostConfig{Groups: true}, boxconfig.Request{}, 0); err != nil || !b.groups {
		t.Errorf("a config that allows groups: %v", err)
	}
	got, err := newBoxWorkspaces(ctx, boxconfig.HostConfig{}, boxconfig.Request{}, 0)
	if most, terms, groups := got.Limits(); err != nil || groups || most != boxconfig.DefaultPeersMax || !strings.HasPrefix(terms, "with no network, and fetch") || !strings.Contains(terms, "look like a secret") {
		t.Errorf("the defaults: %d, %q, %v", most, terms, err)
	}
	m := newPeerFakeMaker(t)
	m.places["dead"] = &fakePeerPlace{id: "dead", state: workspace.StateWorking}
	m.dead["dead"] = true
	opened := 0
	b = &boxWorkspaces{ctx: ctx, open: func(context.Context) (*boxplace.Server, error) {
		opened++
		return &boxplace.Server{BoxServer: &wscommand.BoxServer{Server: boxOver(t, m)}}, nil
	}}
	for range 2 {
		link, err := b.Open(ctx)
		if err != nil {
			t.Fatal(err)
		}
		c, err := mcpclient.Connect(ctx, link.Transport, append(link.Options, mcpclient.WithPrefix("mcp__w"))...)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := link.Bind(ctx, c).Make(ctx, connect.BoxMake{Mode: workspace.ModeClone}); err != nil {
			t.Fatal(err)
		}
		c.Close()
	}
	if opened != 1 || m.places["dead"].state != workspace.StateResting {
		t.Errorf("opened %d times; the dead place is %s", opened, m.places["dead"].state)
	}
}

// Why the box refuses is in the record beside its answer, which the link's client
// must take: closing a workspace goes on by it.
func TestTheBoxesReasonsReachTheCaller(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	b := &boxWorkspaces{ctx: ctx, srv: &boxplace.Server{BoxServer: &wscommand.BoxServer{Server: boxOver(t, newPeerFakeMaker(t))}}}
	connected := func() *connect.Box {
		link, err := b.Open(ctx)
		if err != nil {
			t.Fatal(err)
		}
		c, err := mcpclient.Connect(ctx, link.Transport, append(link.Options, mcpclient.WithPrefix("mcp__w"))...)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { c.Close() })
		return link.Bind(ctx, c).(*connect.Box)
	}
	own, copied := connected(), connected()
	made, err := own.Make(ctx, connect.BoxMake{Mode: workspace.ModeClone})
	if err != nil {
		t.Fatal(err)
	}
	child, err := copied.Derive(ctx, connect.BoxDerive{From: made.ID})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := copied.Return(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := own.Drop(ctx, child.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := own.Drop(ctx, child.ID); connect.Reason(err) != wsbox.ReasonGone {
		t.Errorf("a place dropped twice: reason %q of %v, want %q", connect.Reason(err), err, wsbox.ReasonGone)
	}
}

// The tools are there only with a maker, and no peer can be given one.
func TestTheWorkspaceToolsAreSelectedWithAMaker(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name string
		of   choice
		want bool
	}{{"none", choice{}, false}, {"a maker", choice{Workspaces: &boxWorkspaces{}}, true}} {
		exts, err := program{}.selected(c.of)
		if err != nil {
			t.Fatal(err)
		}
		if got := hasExtension(exts, workspaces.Name); got != c.want {
			t.Errorf("%s: %v", c.name, got)
		}
	}
	r := newSpacesRig(t, false, nil)
	for _, n := range []string{"workspace_create", "workspaces", "workspace_close"} {
		if slices.Contains(r.env.PeerRefused(), n) {
			t.Errorf("a peer cannot be given %s", n)
		}
	}
}
