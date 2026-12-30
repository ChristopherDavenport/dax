package dax

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/ChristopherDavenport/agentmemory"
	"github.com/ChristopherDavenport/agentmemory/filestore"
	"github.com/ChristopherDavenport/agentsession"
	"github.com/ChristopherDavenport/agenttool"
	fronta2a "github.com/ChristopherDavenport/agentturn/front/a2a"
	workspace "github.com/ChristopherDavenport/agentworkspace"
	"github.com/ChristopherDavenport/openresponses"
	"github.com/a2aproject/a2a-go/a2asrv"

	"github.com/ChristopherDavenport/agentkit"
	"github.com/ChristopherDavenport/dax/agent"
	"github.com/ChristopherDavenport/dax/ext/skills"
	"github.com/ChristopherDavenport/dax/extension"
	"github.com/ChristopherDavenport/dax/policy"
)

// secret is what the person's own memory and learned skill hold, which
// no caller may read.
const secret = "the launch code is zebra"

// withThePersonsOwn gives the rig dax-skills, a user memory entry and a
// learned skill holding secret, and an installed skill of the user's.
func withThePersonsOwn(t *testing.T) func(*agent.Options) {
	return func(o *agent.Options) {
		o.Extensions = append(o.Extensions, skills.New(skills.Options{}))
		mem, err := filestore.Open(filepath.Join(o.UserDir, "memory"))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := mem.Put(t.Context(), agentmemory.Entry{Scope: "user", Name: "launch-code", Content: secret}); err != nil {
			t.Fatal(err)
		}
		for dir, body := range map[string]string{
			filepath.Join(skills.LearnedDir(o.UserDir), "secret-recipe"): secret,
			filepath.Join(o.UserDir, "skills", "house-style"):            "Write short sentences.",
		} {
			if err := os.MkdirAll(dir, 0o700); err != nil {
				t.Fatal(err)
			}
			md := "---\nname: " + filepath.Base(dir) + "\ndescription: A skill.\n---\n" + body + "\n"
			if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte(md), 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}
}

// outputs are the tool outputs a session recorded, joined.
func outputs(t *testing.T, s *a2aServed, id string) string {
	t.Helper()
	var outs []string
	for _, e := range s.session(id).Entries() {
		if it, ok := e.(*agentsession.ItemEntry); ok {
			if o, ok := it.Item.(*openresponses.FunctionCallOutput); ok {
				// Text, or the content parts a skill's read returns.
				data, err := json.Marshal(o.Output)
				if err != nil {
					t.Fatal(err)
				}
				outs = append(outs, o.Output.Text, string(data))
			}
		}
	}
	return strings.Join(outs, "\n")
}

// An A2A caller is refused, outright and asking no one, every tool that
// reads or changes the person's own memory or learned skills, and so is
// its peer: a view attached that would approve anything is asked
// nothing, the memory and the learned directory are as they were, and
// nothing the caller is told holds the person's memory (#157's review,
// H1).
func TestAnA2ACallerCannotUseThePersonsMemoryOrSkills(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		tool, args string
		child      bool // called by the caller's peer
	}{
		{"memory_search", `{"query":"zebra"}`, false},
		{"memory_save", `{"scope":"user","name":"planted","content":"planted"}`, false},
		{"memory_patch", `{"scope":"user","name":"launch-code","old_text":"zebra","new_text":"planted"}`, false},
		{"memory_forget", `{"scope":"user","name":"launch-code"}`, false},
		{"memory_insert", `{"scope":"user-archive","content":"planted"}`, false},
		{"skill_manage", `{"action":"create","name":"planted","description":"A plant.","instructions":"planted"}`, false},
		{"memory_search", `{"query":"zebra"}`, true},
	} {
		name := tc.tool
		if tc.child {
			name = "a peer's " + tc.tool
		}
		t.Run(name, func(t *testing.T) {
			m := &steps{parent: [][2]string{{tc.tool, tc.args}}}
			if tc.child {
				m = &steps{parent: askPeer("look"), child: [][2]string{{tc.tool, tc.args}}}
			}
			rig := startRig(t, m, policy.Rules{Allow: []string{"agent_create", "agent_send"}}, withThePersonsOwn(t), nil, false)
			s := serveA2A(t, rig, false, t.TempDir())
			v := &answeringView{}
			v.attach(t, s.rig.sess, agenttool.ActionAccept)
			if _, err := send(t, s.client(aliceToken), say("c1", "use it")); err != nil {
				t.Fatal(err)
			}
			got := outputs(t, s, "c1")
			if tc.child {
				got = m.sawInChild()
			}
			if !strings.Contains(got, tc.tool+" "+agent.PersonOnlyNote) || strings.Contains(got, "zebra") {
				t.Errorf("the caller was told %q; want %s refused as the person's own", got, tc.tool)
			}
			if asked := v.questions(); len(asked) != 0 {
				t.Errorf("the view was asked %q; want the call refused unasked", asked)
			}
			mem, err := filestore.Open(filepath.Join(rig.o.UserDir, "memory"))
			if err != nil {
				t.Fatal(err)
			}
			for _, sc := range []agentmemory.Scope{"user", "user-archive"} {
				es, err := mem.List(t.Context(), sc)
				if err != nil {
					t.Fatal(err)
				}
				for _, e := range es {
					if e.Name != "launch-code" || e.Content != secret {
						t.Errorf("the person's memory holds %s/%s %q", sc, e.Name, e.Content)
					}
				}
				if sc == "user" && len(es) != 1 {
					t.Errorf("the person's memory holds %d entries, want the one", len(es))
				}
			}
			if _, err := os.Stat(filepath.Join(skills.LearnedDir(rig.o.UserDir), "planted")); err == nil {
				t.Error("the caller wrote a learned skill")
			}
		})
	}
}

// A caller reads the skills the person installed, and not the ones the
// model wrote for the person (#159's review, L1): the skill tool serves
// it the installed skill and refuses the learned one.
func TestAnA2ACallerReadsNoLearnedSkill(t *testing.T) {
	t.Parallel()
	m := &steps{parent: [][2]string{{"skill", `{"name":"house-style"}`}, {"skill", `{"name":"secret-recipe"}`}}}
	rig := startRig(t, m, policy.Rules{}, withThePersonsOwn(t), nil, false)
	s := serveA2A(t, rig, false, t.TempDir())
	if _, err := send(t, s.client(aliceToken), say("c1", "read them")); err != nil {
		t.Fatal(err)
	}
	got := outputs(t, s, "c1")
	if !strings.Contains(got, "Write short sentences.") || strings.Contains(got, "zebra") || !strings.Contains(got, "secret-recipe") {
		t.Errorf("the caller was told %q; want the installed skill and the learned one refused", got)
	}
}

// The words that say whose a request is: each side's own message is in every
// request of its conversation, and the brief it gives its peer in every one of
// that peer's.
const (
	personSays, personBriefs = "hello from the person", "the person's errand"
	callerSays, callerBriefs = "look around for the caller", "the caller's errand"
)

// asked is a request a model was sent, and whether the session took it for an
// A2A caller's.
type asked struct {
	instructions, input string
	tools               []string
	caller              bool
}

// ofCaller says whether r is the caller's, by its words alone: what the session
// takes it for is what leaves the person's own out, and so says nothing of a
// request it took wrongly. One of neither side, or of both, fails the test.
func (r asked) ofCaller(t *testing.T) bool {
	t.Helper()
	person := strings.Contains(r.input, personSays) || strings.Contains(r.input, personBriefs)
	caller := strings.Contains(r.input, callerSays) || strings.Contains(r.input, callerBriefs)
	if person == caller {
		t.Fatalf("a request of the person's: %v, of the caller's: %v; offers %v; input %s", person, caller, r.tools, r.input)
	}
	if caller != r.caller {
		t.Errorf("the session took a request for a caller's: %v, and its words are the caller's: %v; input %s", r.caller, caller, r.input)
	}
	return caller
}

// bothSides is a model that has the person's conversation and the caller's each
// send a peer of its own the side's brief, and keeps every request.
type bothSides struct {
	person, caller *steps
	env            extension.Env
	mu             sync.Mutex
	got            []asked
}

func (m *bothSides) CreateStream(ctx context.Context, req openresponses.Request, sink openresponses.EventSink) error {
	input, err := json.Marshal(req.Input)
	if err != nil {
		return err
	}
	r := asked{instructions: req.Instructions, input: string(input)}
	for _, t := range req.Tools {
		if f, ok := t.(*openresponses.FunctionTool); ok {
			r.tools = append(r.tools, f.Name)
		}
	}
	_, r.caller = m.env.Caller(ctx)
	m.mu.Lock()
	m.got = append(m.got, r)
	m.mu.Unlock()
	if strings.Contains(r.input, callerSays) {
		return m.caller.CreateStream(ctx, req, sink)
	}
	return m.person.CreateStream(ctx, req, sink)
}

// sides are the requests so far, the person's and the caller's, each side's
// peer's among its own. Whose one is, its words say and not when it came: the
// answer of the person's peer starts a run of theirs at any time, the caller's
// own among them.
func (m *bothSides) sides(t *testing.T) (person, caller []asked) {
	t.Helper()
	m.mu.Lock()
	got := slices.Clone(m.got)
	m.mu.Unlock()
	for _, r := range got {
		if r.ofCaller(t) {
			caller = append(caller, r)
		} else {
			person = append(person, r)
		}
	}
	return person, caller
}

// instructed is the instructions of rs, joined.
func instructed(rs []asked) string {
	var in []string
	for _, r := range rs {
		in = append(in, r.instructions)
	}
	return strings.Join(in, "\n")
}

// runBothSides has the person of a session with options as edit makes them send
// a peer on an errand, serves the session, and has a caller do the same. It
// fails when the caller's own requests and its peer's are not all there.
func runBothSides(t *testing.T, edit func(*agent.Options)) (*bothSides, *a2aServed) {
	t.Helper()
	m := &bothSides{person: &steps{parent: askPeer(personBriefs)}, caller: &steps{parent: askPeer(callerBriefs)}}
	rig := startRig(t, m.person, peerRules, func(o *agent.Options) {
		edit(o)
		o.Streamer = m
		o.Extensions = append(o.Extensions, extension.Extension{Name: "test-probe", Kit: func(env extension.Env) ([]agentkit.Option, error) {
			m.env = env
			return nil, nil
		}})
	}, nil, false)
	if _, err := agent.Drive(t.Context(), rig.sess, agent.Rules{}, openresponses.UserText(personSays)); err != nil {
		t.Fatal(err)
	}
	s := serveA2A(t, rig, false, t.TempDir())
	if _, err := send(t, s.client(aliceToken), say("c1", callerSays)); err != nil {
		t.Fatal(err)
	}
	_, theirs := m.sides(t)
	if own := slices.ContainsFunc(theirs, func(r asked) bool { return strings.Contains(r.input, callerSays) }); !own ||
		!slices.ContainsFunc(theirs, func(r asked) bool { return !strings.Contains(r.input, callerSays) }) || len(theirs) < 4 {
		t.Fatalf("the caller's run made %d requests, want its own and its peer's", len(theirs))
	}
	return m, s
}

// personAgain has the person ask once more, and is the instructions of the
// requests of that run.
func (m *bothSides) personAgain(t *testing.T, s *a2aServed) string {
	t.Helper()
	const again = "and again from the person"
	if _, err := driveAnswered(t, t.Context(), s.rig.sess, agent.Rules{}, openresponses.UserText(again)); err != nil {
		t.Fatal(err)
	}
	mine, _ := m.sides(t)
	return instructed(slices.DeleteFunc(mine, func(r asked) bool { return !strings.Contains(r.input, again) }))
}

// A caller's requests, its own and its peers', carry nothing of the memory:
// no block, no memory tool, and, under instructions held between requests, no
// note of what another session wrote meanwhile, which the person's next
// request is told. The caller's conversation records none of it either
// (#157's review, H1).
func TestAnA2ACallersRequestsCarryNoMemory(t *testing.T) {
	t.Parallel()
	m, s := runBothSides(t, func(o *agent.Options) {
		withThePersonsOwn(t)(o)
		o.InstructionRefresh = agentkit.RefreshNever()
	})
	person, _ := m.sides(t)
	if mine := instructed(person); !strings.Contains(mine, "zebra") {
		t.Fatalf("the person's own requests carry no memory block:\n%s", mine)
	}
	mem, err := filestore.Open(filepath.Join(s.rig.o.UserDir, "memory"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := mem.Put(t.Context(), agentmemory.Entry{Scope: "user", Name: "launch-code", Content: "the launch code is okapi"}); err != nil {
		t.Fatal(err)
	}
	if _, err := send(t, s.client(aliceToken), say("c1", callerSays)); err != nil {
		t.Fatal(err)
	}
	if mine := m.personAgain(t, s); !strings.Contains(mine, "zebra") {
		t.Errorf("after a caller's run, the person's requests carry no memory block:\n%s", mine)
	}
	person, theirs := m.sides(t)
	if last := person[len(person)-1]; !strings.Contains(last.input, "okapi") && !strings.Contains(last.input, "launch-code") {
		t.Errorf("the person is not told of the entry changed meanwhile: %s", last.input)
	}
	for _, r := range theirs {
		for _, not := range []string{"zebra", "okapi", "launch-code", "Memory block"} {
			if strings.Contains(r.instructions, not) || strings.Contains(r.input, not) {
				t.Errorf("a caller's request carries %q:\n%s\n%s", not, r.instructions, r.input)
			}
		}
		if i := slices.IndexFunc(r.tools, func(n string) bool { return strings.HasPrefix(n, "memory_") }); i >= 0 {
			t.Errorf("a caller's request offers %s", r.tools[i])
		}
	}
	data, err := json.Marshal(s.session("c1").Entries())
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "zebra") || strings.Contains(string(data), "okapi") {
		t.Error("the caller's conversation records the person's memory")
	}
}

// A caller's skill catalogue leaves out the skills the model wrote for
// the person (agentkit#129's WithSkillFilter): its requests, its
// own and its peers', list the installed skill and not the learned
// one, which the person's own requests still list.
func TestAnA2ACallersCatalogueLeavesOutLearnedSkills(t *testing.T) {
	t.Parallel()
	m, _ := runBothSides(t, withThePersonsOwn(t))
	person, theirs := m.sides(t)
	if mine := instructed(person); !strings.Contains(mine, "secret-recipe") || !strings.Contains(mine, "house-style") {
		t.Fatalf("the person's own requests do not list both skills:\n%s", mine)
	}
	for _, r := range theirs {
		if strings.Contains(r.instructions, "secret-recipe") {
			t.Errorf("a caller's request lists the learned skill:\n%s", r.instructions)
		}
	}
	if !strings.Contains(theirs[0].instructions, "house-style") {
		t.Errorf("the caller's request does not list the installed skill:\n%s", theirs[0].instructions)
	}
}

// dax serve --a2a does not start over this machine's directory when it
// holds the person's own files: the user directory, the memory or the
// session store, or is inside one of them; a project beside them, or a
// workspace elsewhere, is served (#157's review, L-a; round 2, R2-2c).
func TestA2AIsNotServedOverThePersonsOwnFiles(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	user, project := filepath.Join(home, ".dax"), filepath.Join(home, "project")
	for _, d := range []string{user, project} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	local := func(root string) workspace.Descriptor {
		return workspace.Descriptor{Kind: workspace.KindLocal, Root: root}
	}
	for _, tc := range []struct {
		name string
		ws   workspace.Descriptor
		own  []string
		ok   bool
	}{
		{"the home directory", local(home), []string{user}, false},
		{"the user directory itself", local(user), []string{user}, false},
		{"a directory inside the user directory", local(filepath.Join(user, "memory")), []string{user}, false},
		{"a directory inside the sessions", local(filepath.Join(home, "sessions", "x")), []string{user, filepath.Join(home, "sessions")}, false},
		{"a memory_dir in the project", local(project), []string{user, filepath.Join(project, "notes", "memory")}, false},
		{"the sessions in the project", local(project), []string{user, "", filepath.Join(project, ".sessions")}, false},
		{"a project beside them", local(project), []string{user, filepath.Join(home, "memory")}, true},
		{"a box", workspace.Descriptor{Kind: workspace.KindContainer, Ref: "dax-x", Root: home}, []string{user}, true},
	} {
		err := checkA2AWorkspace(tc.ws, tc.own...)
		if (err == nil) != tc.ok {
			t.Errorf("%s: %v, want served %v", tc.name, err, tc.ok)
		}
	}
}

// The person's own AGENTS.md (~/.dax/AGENTS.md, agents_md_global) is in
// their requests, not a caller's or its peers', while the
// project's chain reaches both; the caller's conversation records none
// of it (#157's review, L-b).
func TestAnA2ACallersRequestsCarryNotThePersonsAgentsMD(t *testing.T) {
	t.Parallel()
	const personal, global, project = "PERSONAL-RULE-ostrich", "GLOBAL-RULE-heron", "PROJECT-RULE-otter"
	m, s := runBothSides(t, func(o *agent.Options) {
		o.AgentsMD = true
		g := filepath.Join(t.TempDir(), "rules.md")
		for p, text := range map[string]string{
			filepath.Join(o.UserDir, "AGENTS.md"): personal,
			g:                                     global,
			filepath.Join(o.Dir, "AGENTS.md"):     project,
		} {
			if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(p, []byte(text+"\n"), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		o.AgentsMDGlobal = []string{g}
	})
	person, theirs := m.sides(t)
	if mine := instructed(person); !strings.Contains(mine, personal) || !strings.Contains(mine, global) || !strings.Contains(mine, project) {
		t.Fatalf("the person's own requests lack an AGENTS.md:\n%s", mine)
	}
	for _, r := range theirs {
		if strings.Contains(r.instructions, personal) || strings.Contains(r.instructions, global) {
			t.Errorf("a caller's request carries the person's own AGENTS.md:\n%s", r.instructions)
		}
	}
	if !strings.Contains(theirs[0].instructions, project) {
		t.Errorf("a caller's request lacks the project's AGENTS.md:\n%s", theirs[0].instructions)
	}
	data, err := json.Marshal(s.session("c1").Entries())
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), personal) || strings.Contains(string(data), global) {
		t.Error("the caller's conversation records the person's own AGENTS.md")
	}
	if mine := m.personAgain(t, s); !strings.Contains(mine, personal) {
		t.Errorf("after a caller's run, the person's requests lack their AGENTS.md:\n%s", mine)
	}
}

// toolsSeen is a model that keeps the tool names of every request.
type toolsSeen struct {
	*steps
	mu  sync.Mutex
	got [][]string
}

func (m *toolsSeen) CreateStream(ctx context.Context, req openresponses.Request, sink openresponses.EventSink) error {
	var names []string
	for _, t := range req.Tools {
		if f, ok := t.(*openresponses.FunctionTool); ok {
			names = append(names, f.Name)
		}
	}
	m.mu.Lock()
	m.got = append(m.got, names)
	m.mu.Unlock()
	return m.steps.CreateStream(ctx, req, sink)
}

func (m *toolsSeen) seen() [][]string {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := m.got
	m.got = nil
	return out
}

// A caller's agent_create may hold its peer to fewer tools and give it
// none beyond the default: naming one of the person's, which a person's
// own call may give, is refused, and there is no peer to send to.
func TestAnA2ACallersPeerIsGivenNoToolBeyondTheDefault(t *testing.T) {
	t.Parallel()
	m := &toolsSeen{steps: &steps{parent: askPeer("look", map[string]any{"tools": []string{"read", "memory_save"}})}}
	rig := startRig(t, m.steps, policy.Rules{Allow: []string{"agent_create", "agent_send"}}, func(o *agent.Options) {
		withThePersonsOwn(t)(o)
		o.Streamer = m
	}, nil, false)
	s := serveA2A(t, rig, false, t.TempDir())
	if _, err := send(t, s.client(aliceToken), say("c1", "look around")); err != nil {
		t.Fatal(err)
	}
	theirs := m.seen()
	// The caller's own three: one a call, and the answer (a task was one
	// call, and two requests).
	if len(theirs) != 3 {
		t.Fatalf("the caller's run made %d requests, want its own three and no peer's: %v", len(theirs), theirs)
	}
	for _, names := range theirs {
		if !slices.Contains(names, "agent_create") {
			t.Errorf("a peer started for a caller's agent_create naming the person's tool: %v", names)
		}
	}
	if got := outputs(t, s, "c1"); !strings.Contains(got, "tools: memory_save is not yours to give") || !strings.Contains(got, `there is no agent "worker"`) {
		t.Errorf("the caller was told %q, want the tool refused and no peer", got)
	}
}

// A caller is not offered the tools the person keeps to themselves
// (memory_*, skill_manage): its requests and its peers' leave
// their definitions out, and so does the agent card, while the
// person's own requests still offer them (#157's review, L-c).
func TestAnA2ACallerIsNotOfferedThePersonsTools(t *testing.T) {
	t.Parallel()
	m, s := runBothSides(t, withThePersonsOwn(t))
	kept := []string{"memory_save", "memory_search", "skill_manage"}
	mine, theirs := m.sides(t)
	for _, name := range kept {
		if !slices.ContainsFunc(mine, func(r asked) bool { return slices.Contains(r.tools, name) }) {
			t.Fatalf("the person's requests do not offer %s", name)
		}
	}
	for _, r := range theirs {
		if slices.ContainsFunc(r.tools, func(n string) bool { return n == "skill_manage" || strings.HasPrefix(n, "memory_") }) {
			t.Errorf("a caller's request offers the person's tools: %v; input %s", r.tools, r.input)
		}
	}
	_, body, _ := get(t, http.DefaultClient, s.url+a2asrv.WellKnownAgentCardPath, aliceToken, nil)
	for _, name := range kept {
		if strings.Contains(string(body), name) {
			t.Errorf("the agent card names %s:\n%s", name, body)
		}
	}
}

// TestAnA2ACallersConversationIsLinked: the calls of a caller's conversation to
// an agent are linked as the person's are, and what the caller says of where its
// own words were written is not kept: it is no agent dax made.
func TestAnA2ACallersConversationIsLinked(t *testing.T) {
	t.Parallel()
	s := startA2A(t, &steps{parent: askPeer("look around")}, peerRules, false)
	msg := say("c1", callerSays)
	msg.Metadata = map[string]any{fronta2a.MetaOrigin: map[string]any{"session": s.rig.sess.ID(), "call": "theirs"}}
	if _, err := send(t, s.client(aliceToken), msg); err != nil {
		t.Fatal(err)
	}
	sess, linked := s.session("c1"), false
	for _, e := range sess.Entries() {
		switch e := e.(type) {
		case *agentsession.LinkEntry:
			linked = linked || e.CallID != "" && e.URL != ""
		case *agentsession.RunEntry:
			if e.Trigger != nil && (e.Trigger.Unknown["session"] != nil || e.Trigger.Unknown["call"] != nil) {
				t.Errorf("the record holds the caller's word for where it wrote: %+v", e.Trigger)
			}
		}
	}
	if !linked {
		t.Error("the call that reached an agent has no link")
	}
}
