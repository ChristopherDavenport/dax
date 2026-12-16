package agents_test

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/ChristopherDavenport/agentkit"
	"github.com/ChristopherDavenport/agentmemory/filestore"
	"github.com/ChristopherDavenport/agentsmd"
	"github.com/ChristopherDavenport/agenttool"
	"github.com/ChristopherDavenport/agentturn"
	"github.com/ChristopherDavenport/openresponses"

	"github.com/ChristopherDavenport/dax/agent"
	daxa2a "github.com/ChristopherDavenport/dax/ext/a2a"
	"github.com/ChristopherDavenport/dax/ext/agents"
	"github.com/ChristopherDavenport/dax/ext/coding"
	"github.com/ChristopherDavenport/dax/extension"
	"github.com/ChristopherDavenport/dax/policy"
)

// scripted makes one call per step of a run, the step being the number
// of tool outputs since the last user message, then answers "done".
// scripted makes its calls one per response, or, with batch, all of
// them in its first.
type scripted struct {
	calls [][2]string
	batch bool
}

func (m *scripted) CreateStream(_ context.Context, req openresponses.Request, sink openresponses.EventSink) error {
	// A user message right after the outputs is a note a person gave
	// with an answer, said after the batch (agentturn v0.0.24), not a
	// new prompt.
	step, afterOutput := 0, false
	for _, it := range req.Input {
		switch v := it.(type) {
		case *openresponses.Message:
			switch {
			case v.Role == openresponses.RoleAssistant:
				afterOutput = false
			case v.Role == openresponses.RoleUser && !afterOutput:
				step = 0
			}
		case *openresponses.FunctionCallOutput:
			step++
			afterOutput = true
		default:
			afterOutput = false
		}
	}
	em := openresponses.NewEmitter(sink, openresponses.NewResponse(req))
	calls := m.calls
	switch {
	case m.batch && step > 0, step >= len(calls):
		calls = nil
	case !m.batch:
		calls = calls[step : step+1]
	}
	for _, c := range calls {
		call, err := em.FunctionCall("", c[0])
		if err != nil {
			return err
		}
		if err := call.Arguments(c[1]); err != nil {
			return err
		}
		if err := call.Close(); err != nil {
			return err
		}
	}
	if len(calls) > 0 {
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

func write(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// layers is a test extension with a skill catalogue and a memory store,
// added through the kit as dax-skills and dax-memory add them, so a
// test can see that neither reaches a created peer.
func layers(userDir string) extension.Extension {
	return extension.Extension{
		Name: "test-layers",
		Owns: []string{"skill", "memory_save", "memory_patch", "memory_forget", "memory_search"},
		Kit: func(extension.Env) ([]agentkit.Option, error) {
			mem, err := filestore.Open(filepath.Join(userDir, "memory"))
			if err != nil {
				return nil, err
			}
			return []agentkit.Option{agentkit.WithOptionalSkills(filepath.Join(userDir, "skills")), agentkit.WithMemory(mem, "user")}, nil
		},
	}
}

// options is a session in a fresh project, user directory and store,
// on the given model, with dax-coding, AGENTS.md, a skill and memory,
// and dax-agents when sub is not nil.
func options(t *testing.T, model openresponses.Streamer, sub *agents.Options) agent.Options {
	t.Helper()
	base := t.TempDir()
	o := agent.Options{
		Model:    "echo",
		Streamer: model,
		Dir:      filepath.Join(base, "project"),
		Root:     filepath.Join(base, "sessions"),
		UserDir:  filepath.Join(base, "user"),
		AgentsMD: true,
	}
	write(t, filepath.Join(o.Dir, "AGENTS.md"), "Run go test before saying done.\n")
	write(t, filepath.Join(o.UserDir, "skills", "greet", "SKILL.md"),
		"---\nname: greet\ndescription: How to greet the user.\nallowed-tools: Bash(echo:*)\n---\nSay hello.\n")
	o.Extensions = []extension.Extension{coding.New(0)}
	if sub != nil {
		// With no sub-agent model there is no peer to create; the tests
		// here run theirs on the main model's name, unless they name one.
		if sub.Model == "" && len(sub.Models) == 0 {
			sub.Model = "echo"
		}
		o.Extensions = append(o.Extensions, agents.New(*sub))
	}
	o.Extensions = append(o.Extensions, layers(o.UserDir))
	return o
}

// outputs are the function-call outputs in a transcript, in order.
func outputs(s *agent.Session) []string {
	var out []string
	for _, it := range s.Agent().State().Transcript {
		if o, ok := it.(*openresponses.FunctionCallOutput); ok {
			out = append(out, o.Output.Text)
		}
	}
	return out
}

func toolNames(s *agent.Session) []string {
	var names []string
	for _, tl := range s.Tools() {
		names = append(names, tl.Name)
	}
	return names
}

func requestTools(req openresponses.Request) string {
	var names []string
	for _, tl := range req.Tools {
		if f, ok := tl.(*openresponses.FunctionTool); ok {
			names = append(names, f.Name)
		}
	}
	return strings.Join(names, ",")
}

// withPeers is options with dax-a2a among the extensions, on the same
// sub-agent options, so the main agent creates peers as well as forking.
func withPeers(t *testing.T, model openresponses.Streamer, sub *agents.Options) agent.Options {
	t.Helper()
	o := options(t, model, sub)
	o.Extensions = append(o.Extensions, daxa2a.New(daxa2a.Options{Subagent: *sub}))
	return o
}

// peerCalls are the two calls that give a peer called name one piece of
// work: its peer_create, with the arguments in extra beside the name,
// and the peer_send of input.
func peerCalls(name, input string, extra map[string]any) [][2]string {
	create := map[string]any{"name": name, "description": "does the work"}
	maps.Copy(create, extra)
	c, _ := json.Marshal(create)
	m, _ := json.Marshal(map[string]any{"peer": name, "input": input})
	return [][2]string{{daxa2a.CreateTool, string(c)}, {daxa2a.SendTool, string(m)}}
}

// sideKinds are the two side units a session starts.
var sideKinds = []string{agents.ForkTool, "peer"}

// sideCalls are the main agent's calls that start one side unit of kind
// on input: a fork, or a peer called worker.
func sideCalls(kind, input string) [][2]string {
	if kind == agents.ForkTool {
		args, _ := json.Marshal(map[string]string{"input": input})
		return [][2]string{{agents.ForkTool, string(args)}}
	}
	return peerCalls("worker", input, nil)
}

// sideName is what a side unit's policy question calls it.
func sideName(kind string) string {
	if kind == agents.ForkTool {
		return agents.ForkTool
	}
	return "worker"
}

// isSide reports whether req is a side unit's: a peer's, known by the
// preamble in its instructions, or a fork's, by its directive.
func isSide(req openresponses.Request) bool {
	return strings.Contains(req.Instructions, "You are a sub-agent of") || isFork(req)
}

// sideModels is a scripted parent and a scripted side unit. It keeps the
// side unit's requests.
type sideModels struct {
	parent, child         scripted
	mu                    sync.Mutex
	childReqs, parentReqs []openresponses.Request
}

func (m *sideModels) CreateStream(ctx context.Context, req openresponses.Request, sink openresponses.EventSink) error {
	if isSide(req) {
		m.mu.Lock()
		m.childReqs = append(m.childReqs, req)
		m.mu.Unlock()
		return m.child.CreateStream(ctx, req, sink)
	}
	m.mu.Lock()
	m.parentReqs = append(m.parentReqs, req)
	m.mu.Unlock()
	return m.parent.CreateStream(ctx, req, sink)
}

// parentToldOf reports whether the main agent's last request carries a
// call output holding want.
func (m *sideModels) parentToldOf(want string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.parentReqs) == 0 {
		return false
	}
	for _, it := range m.parentReqs[len(m.parentReqs)-1].Input {
		if out, ok := it.(*openresponses.FunctionCallOutput); ok && strings.Contains(out.Output.Text, want) {
			return true
		}
	}
	return false
}

func runSide(t *testing.T, kind string, childCalls [][2]string, rules policy.Rules, fallback string, approve func(*openresponses.FunctionCall, string) bool) (agent.Options, *sideModels, *agent.Session) {
	t.Helper()
	model := &sideModels{
		parent: scripted{calls: sideCalls(kind, "write hello.txt saying hi")},
		child:  scripted{calls: childCalls},
	}
	o := withPeers(t, model, &agents.Options{Model: "flash"})
	o.Model = "pro"
	o.Instructions = "Use tabs."
	o.Policy = &policy.Settings{Builtin: true, Fallback: fallback, User: rules}
	s, err := agent.New(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	if _, err := prompt(context.Background(), s, "go", approve); err != nil {
		t.Fatal(err)
	}
	return o, model, s
}

var writeHello = [][2]string{{"write", `{"path":"hello.txt","content":"hi\n"}`}}

func TestACreatedPeerChangesTheProject(t *testing.T) {
	o, model, s := runSide(t, "peer", writeHello, policy.Rules{}, "allow", nil)
	if data, err := os.ReadFile(filepath.Join(o.Dir, "hello.txt")); err != nil || string(data) != "hi\n" {
		t.Fatalf("hello.txt: %q, %v", data, err)
	}
	model.mu.Lock()
	defer model.mu.Unlock()
	if len(model.childReqs) == 0 {
		t.Fatal("the peer was never asked")
	}
	req := model.childReqs[0]
	if req.Model != "flash" {
		t.Errorf("the peer asked %q, want the sub-agent model", req.Model)
	}
	// dax's prompt, the user's instructions and the project's AGENTS.md
	// reach the peer; the skills block, whose tool it lacks, does not.
	// The memory block does, with memory_search alone
	// (TestTheSubagentsReadTheSessionsMemory).
	for _, want := range []string{"You are a sub-agent of dax", "The agent that created you gives you work in messages", "You are dax, a coding agent", "Use tabs.", "Run go test before saying done."} {
		if !strings.Contains(req.Instructions, want) {
			t.Errorf("the peer's instructions lack %q", want)
		}
	}
	// The guides to fork and to the peers are the main agent's.
	main := s.Agent().Config().Instructions
	for _, guide := range []string{"let peers do", "fork: work that depends"} {
		if strings.Contains(req.Instructions, guide) {
			t.Errorf("the peer's instructions carry %q", guide)
		}
		if !strings.Contains(main, guide) {
			t.Errorf("the main agent's instructions lack %q", guide)
		}
	}
	if strings.Contains(req.Instructions, "greet") {
		t.Error("the peer's instructions carry the skill catalogue")
	}
	if got := requestTools(req); got != "read,write,edit,glob,grep,ls,bash,background,tasks,task_output,task_cancel" {
		t.Errorf("the peer's tools %s; want the built-ins, its own task tools and no side units of its own", got)
	}
	// The AGENTS.md text the peer is told is the part the kit renders
	// for the main agent, byte for byte.
	for _, p := range s.Kit.Parts() {
		if p.ID == agentsmd.PartID && (p.Text == "" || !strings.Contains(req.Instructions, p.Text)) {
			t.Errorf("the peer's AGENTS.md text is not the kit's part %q", p.Text)
		}
	}
	// The parent sees the peer's answer as peer_send's output.
	if out := outputs(s); len(out) == 0 || !strings.Contains(out[len(out)-1], "done") {
		t.Errorf("parent outputs %q", out)
	}
}

func TestASideUnitIsGovernedByThePolicy(t *testing.T) {
	for _, kind := range sideKinds {
		t.Run(kind, func(t *testing.T) {
			// A deny holds in the side unit.
			o, model, _ := runSide(t, kind, writeHello, policy.Rules{Deny: []string{"write"}}, "allow", nil)
			if _, err := os.Stat(filepath.Join(o.Dir, "hello.txt")); err == nil {
				t.Error("a denied write ran in the side unit")
			}
			if len(model.childReqs) != 2 {
				t.Errorf("the side unit made %d requests, want the denied call's and its answer's", len(model.childReqs))
			}

			// An ask goes to the user, named as the side unit's.
			var asked []string
			o, _, _ = runSide(t, kind, writeHello, policy.Rules{}, "ask", func(c *openresponses.FunctionCall, reason string) bool {
				asked = append(asked, reason)
				return false
			})
			if len(asked) != 1 || !strings.Contains(asked[0], "the "+sideName(kind)+" sub-agent asks") {
				t.Errorf("asked %q", asked)
			}
			if _, err := os.Stat(filepath.Join(o.Dir, "hello.txt")); err == nil {
				t.Error("a write the user refused ran")
			}

			// With nobody to ask, the side unit's call stays deferred and
			// the call that started it says so, naming it, so the main agent
			// sees an error (agentturn RFC 0001 Composition, as a tool;
			// #163); it is not told to make the call itself, under the
			// conversation's grants.
			o, model, _ = runSide(t, kind, writeHello, policy.Rules{}, "ask", nil)
			if _, err := os.Stat(filepath.Join(o.Dir, "hello.txt")); err == nil {
				t.Error("an asked write ran with nobody to ask")
			}
			if !model.parentToldOf("needs input before it can finish") || !model.parentToldOf("write(") {
				t.Errorf("the main agent was not told the side unit waits on the write: %q", itemsOutputs(model.parentReqs[len(model.parentReqs)-1].Input))
			}
		})
	}
}

func TestNoSubagentsWhenTurnedOff(t *testing.T) {
	o := options(t, &scripted{}, nil)
	s, err := agent.New(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	for _, n := range toolNames(s) {
		if n == "task" || n == "fork" || n == "explore" {
			t.Errorf("%s offered without dax-agents", n)
		}
	}
}

// A side unit's session records a decision for each call the policy
// allowed, as the main agent's does.
func TestASideUnitRecordsItsPolicyDecisions(t *testing.T) {
	for _, kind := range sideKinds {
		t.Run(kind, func(t *testing.T) {
			o, _, s := runSide(t, kind, writeHello, policy.Rules{}, "allow", nil)
			parent := s.ID()
			if err := s.Close(); err != nil {
				t.Fatal(err)
			}
			sums, err := agent.List(context.Background(), o.Root, o.Dir)
			if err != nil {
				t.Fatal(err)
			}
			for _, sum := range sums {
				if sum.Header.ParentSession != parent {
					continue
				}
				path, err := agent.Project(context.Background(), o.Root, sum.Header.ID, t.TempDir())
				if err != nil {
					t.Fatal(err)
				}
				data, _ := os.ReadFile(path)
				if !strings.Contains(string(data), `"type":"decision"`) || !strings.Contains(string(data), `"by":"policy"`) {
					t.Errorf("the side unit's session records no policy decision:\n%s", data)
				}
				return
			}
			t.Fatal("no session of the side unit's")
		})
	}
}

// The model is a role or an id with no space in it, written once, and a
// side unit is given work; each is refused before one starts, and the
// main agent sees why.
func TestASideUnitsArgumentsAreChecked(t *testing.T) {
	create := func(extra string) [2]string {
		return [2]string{daxa2a.CreateTool, `{"name":"x","description":"d",` + extra + `}`}
	}
	for _, tc := range []struct {
		calls [][2]string
		want  string
	}{
		{[][2]string{create(`"model":"gpt 9"`)}, `model "gpt 9": want an entry's name or a model id`},
		{[][2]string{create(`"Model":"gpt-9"`)}, `argument "Model" is "model" in another case`},
		{[][2]string{{agents.ForkTool, `{"input":"  "}`}}, "input is required"},
	} {
		model := &sideModels{parent: scripted{calls: tc.calls}}
		o := withPeers(t, model, &agents.Options{})
		s, err := agent.New(context.Background(), o)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := prompt(context.Background(), s, "go", nil); err != nil {
			t.Fatal(err)
		}
		out := outputs(s)
		if len(out) == 0 || !strings.Contains(out[0], tc.want) {
			t.Errorf("%s: outputs %q, want %q", tc.calls[0][1], out, tc.want)
		}
		model.mu.Lock()
		if len(model.childReqs) != 0 {
			t.Errorf("%s: a side unit started", tc.calls[0][1])
		}
		model.mu.Unlock()
		s.Close()
	}
}

// A side unit's held call is a question to the fronts answering the
// session's questions, not a permission; what the person says with an
// answer reaches the side unit, a refusal's reason and an approval's
// note alike, and with nobody answering the call is refused with a
// reason the model can act on.
func TestASideUnitsHeldCallIsAQuestion(t *testing.T) {
	type outcome struct {
		allow bool
		note  string
		err   error
	}
	cases := map[string]struct {
		ask       outcome
		wrote     bool
		childSaw  string
		parentSaw string
	}{
		"allowed":             {outcome{allow: true}, true, "", ""},
		"refused":             {outcome{note: "not now"}, false, "not now", ""},
		"allowed with a note": {outcome{allow: true, note: "keep it short"}, true, `{"type":"message","role":"user","content":[{"type":"input_text","text":"keep it short"}]}`, ""},
		"nobody to ask":       {outcome{err: errors.New("no client")}, false, "", "needs input before it can finish"},
	}
	run := func(kind string, name string) {
		tc := cases[name]
		t.Run(kind+"/"+name, func(t *testing.T) {
			model := &sideModels{
				parent: scripted{calls: sideCalls(kind, "write hello.txt")},
				child:  scripted{calls: [][2]string{{"write", `{"path":"hello.txt","content":"hi\\n"}`}}},
			}
			o := withPeers(t, model, &agents.Options{})
			o.Policy = &policy.Settings{Builtin: true, Fallback: "ask"}
			var asked []string
			rules := agent.Rules{Permit: func(*openresponses.FunctionCall, string) agent.PermitAnswer {
				t.Error("a permission was asked about a side unit's call, which is a question")
				return agent.PermitAnswer{Allow: true}
			}}
			if tc.ask.err == nil {
				rules.Reply = func(q agentturn.Question) agenttool.Answer {
					asked = append(asked, q.Call.Name+": "+q.Elicitation.Message)
					a := agenttool.Answer{Action: agenttool.ActionDecline, Note: tc.ask.note}
					if tc.ask.allow {
						a.Action = agenttool.ActionAccept
					}
					return a
				}
			}
			s, err := agent.New(context.Background(), o)
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			if _, err := agent.Drive(context.Background(), s, rules, openresponses.UserText("go")); err != nil {
				t.Fatal(err)
			}
			switch {
			case tc.ask.err != nil && len(asked) != 0:
				// Nobody holds the questions: nothing is asked, and the
				// call that started it fails input-required.
				t.Errorf("asked %q with nobody holding the questions", asked)
			case tc.ask.err == nil && (len(asked) != 1 || !strings.HasPrefix(asked[0], "write: the "+sideName(kind)+" sub-agent asks")):
				t.Errorf("asked %q", asked)
			}
			_, err = os.Stat(filepath.Join(o.Dir, "hello.txt"))
			if (err == nil) != tc.wrote {
				t.Errorf("hello.txt written: %v, want %v", err == nil, tc.wrote)
			}
			if tc.parentSaw != "" && !model.parentToldOf(tc.parentSaw) {
				t.Errorf("the main agent was not told %q", tc.parentSaw)
			}
			if want := tc.childSaw; want != "" {
				// A difference between the two: what the person says with
				// an approval reaches a fork as the person's own message, and
				// a peer as what its caller said (front/a2a's words).
				if kind == "peer" && tc.ask.allow {
					want = `{"type":"message","role":"user","content":[{"type":"input_text","text":"The caller session said: keep it short"}]}`
				}
				model.mu.Lock()
				last := model.childReqs[len(model.childReqs)-1]
				model.mu.Unlock()
				// A refusal's reason is in the call's output; an approval's
				// note is the person's own message after the batch.
				saw, _ := json.Marshal(last.Input)
				at := strings.Index(string(saw), want)
				if at < 0 || at < strings.LastIndex(string(saw), `"function_call"`) {
					t.Errorf("the side unit saw %s, want %q after its calls", saw, want)
				}
			}
		})
	}
	for _, kind := range sideKinds {
		for name := range cases {
			run(kind, name)
		}
	}
}

func itemsOutputs(items openresponses.Items) string {
	var b strings.Builder
	for _, it := range items {
		if o, ok := it.(*openresponses.FunctionCallOutput); ok {
			b.WriteString(o.Output.Text + "\\n")
		}
	}
	return b.String()
}

// childModels routes each request by who asks it, the main agent or a
// peer, and keeps the peers' requests. Two peers are told apart by their
// briefs: looking are the requests of the one whose brief starts "look",
// an investigation given only the tools that look, and working those of
// any other.
type childModels struct {
	parent           scripted
	mu               sync.Mutex
	looking, working []openresponses.Request
}

func (m *childModels) CreateStream(ctx context.Context, req openresponses.Request, sink openresponses.EventSink) error {
	if !isSide(req) {
		return m.parent.CreateStream(ctx, req, sink)
	}
	brief := ""
	if msg, ok := req.Input[0].(*openresponses.Message); ok {
		brief = msg.Text()
	}
	m.mu.Lock()
	if strings.HasPrefix(brief, "look") {
		m.looking = append(m.looking, req)
	} else {
		m.working = append(m.working, req)
	}
	m.mu.Unlock()
	return (&scripted{}).CreateStream(ctx, req, sink)
}

// late is an extension listed after dax-agents, with a tool that only
// looks and one that changes something.
func late() extension.Extension {
	tool := func(name string) agenttool.Tool {
		return agenttool.NewFunc(name, "A tool of a later extension.", json.RawMessage(`{"type":"object"}`),
			func(context.Context, agenttool.Call) (agenttool.Result, error) { return agenttool.Text(name), nil })
	}
	return extension.Extension{
		Name:     "late",
		Tools:    func(extension.ToolEnv) []agenttool.Tool { return []agenttool.Tool{tool("peek"), tool("poke")} },
		ReadOnly: []string{"peek"},
	}
}

// investigateAndWork are the main agent's calls for two peers, one given
// the tools in look and sent an investigation, one with the default
// tools sent work.
func investigateAndWork(look []string, work string) [][2]string {
	return append(peerCalls("looker", "look for main", map[string]any{"tools": look}), peerCalls("worker", work, nil)...)
}

// A peer takes every extension's tools, whatever order the extensions
// come in, and peer_create's description names those that only look, a
// later extension's among them, as the tools to give an investigation;
// given them, a peer has exactly those, beside its own task tools. A
// program named otherwise names itself to its peers.
func TestThePeersTakeEveryExtensionsTools(t *testing.T) {
	model := &childModels{parent: scripted{calls: investigateAndWork([]string{"read", "glob", "grep", "ls", "bash", "peek"}, "poke it")}}
	o := options(t, model, &agents.Options{})
	o.Name, o.Version = "acme", "1.0"
	o.Extensions = append(o.Extensions, daxa2a.New(daxa2a.Options{Subagent: agents.Options{Model: "echo"}}), late())
	s, err := agent.New(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err := prompt(context.Background(), s, "go", nil); err != nil {
		t.Fatal(err)
	}
	model.mu.Lock()
	defer model.mu.Unlock()
	if len(model.looking) == 0 || len(model.working) == 0 {
		t.Fatalf("the investigation asked %d times, the other peer %d", len(model.looking), len(model.working))
	}
	lk, wk := model.looking[0], model.working[0]
	if got := requestTools(lk); got != "read,glob,grep,ls,bash,peek,tasks,task_output,task_cancel" {
		t.Errorf("the investigation's tools %s", got)
	}
	tl, ok := s.Kit.LookupTool(daxa2a.CreateTool)
	if !ok {
		t.Fatal("no peer_create tool")
	}
	if want := `tools: ["read","glob","grep","ls","bash","peek"].`; !strings.Contains(tl.Description(), want) {
		t.Errorf("peer_create's description does not name the tools that look, %s:\n%s", want, tl.Description())
	}
	if got := requestTools(wk); got != "read,write,edit,glob,grep,ls,bash,background,peek,poke,tasks,task_output,task_cancel" {
		t.Errorf("the peer's tools %s", got)
	}
	for _, req := range []openresponses.Request{lk, wk} {
		if !strings.Contains(req.Instructions, "You are a sub-agent of acme.") || !strings.Contains(req.Instructions, "You are acme, a coding agent") {
			t.Errorf("a peer's prompt does not name the program:\n%s", req.Instructions)
		}
	}
}

// Given a model of their own (agent.Options.SubagentStreamer, such as
// one whose prompt cache lives for another time), the peers ask it,
// whatever tools they were given, and the main model hears only the main
// conversation.
func TestThePeersAskTheSubagentsOwnModel(t *testing.T) {
	main := &childModels{parent: scripted{calls: investigateAndWork([]string{"read", "glob", "grep", "ls", "bash"}, "write nothing")}}
	sub := &childModels{}
	o := withPeers(t, main, &agents.Options{})
	o.SubagentStreamer = sub
	s, err := agent.New(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err := prompt(context.Background(), s, "go", nil); err != nil {
		t.Fatal(err)
	}
	main.mu.Lock()
	defer main.mu.Unlock()
	sub.mu.Lock()
	defer sub.mu.Unlock()
	if len(main.looking)+len(main.working) != 0 {
		t.Errorf("the main model was asked by the investigation %d times, by the other peer %d", len(main.looking), len(main.working))
	}
	if len(sub.looking) == 0 || len(sub.working) == 0 {
		t.Errorf("the sub-agents' model was asked by the investigation %d times, by the other peer %d; want both", len(sub.looking), len(sub.working))
	}
}

// A created peer runs the session's sub-agent model: the one the session
// starts with over dax-agents' own, and, for a peer created after it, the
// one SetSubagentModel names.
func TestThePeersRunTheSessionsSubagentModel(t *testing.T) {
	model := &sideModels{parent: scripted{calls: peerCalls("first", "write hello.txt saying hi", nil)}}
	o := withPeers(t, model, &agents.Options{Model: "flash"})
	o.Model, o.SubagentModel = "pro", "session-sub"
	o.Policy = &policy.Settings{Builtin: true, Fallback: "allow"}
	s, err := agent.New(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	asked := func() string {
		model.mu.Lock()
		defer model.mu.Unlock()
		if len(model.childReqs) == 0 {
			t.Fatal("the peer was never asked")
		}
		return model.childReqs[len(model.childReqs)-1].Model
	}
	if _, err := prompt(context.Background(), s, "go", nil); err != nil {
		t.Fatal(err)
	}
	if got := asked(); got != "session-sub" {
		t.Errorf("the peer asked %q, want the session's sub-agent model", got)
	}
	if err := s.SetSubagentModel("changed"); err != nil {
		t.Fatal(err)
	}
	model.parent.calls = peerCalls("second", "write it again", nil)
	if _, err := prompt(context.Background(), s, "again", nil); err != nil {
		t.Fatal(err)
	}
	if got := asked(); got != "changed" {
		t.Errorf("after SetSubagentModel a new peer asked %q, want changed", got)
	}
}
