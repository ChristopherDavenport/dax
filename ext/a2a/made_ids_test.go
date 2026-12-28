package a2a_test

// The agents a loop makes, reached with agent_send: the ids a model may name,
// and whose work a message is.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ChristopherDavenport/agentsession"
	"github.com/ChristopherDavenport/agentturn"
	"github.com/ChristopherDavenport/openresponses"

	"github.com/ChristopherDavenport/dax/agent"
	daxa2a "github.com/ChristopherDavenport/dax/ext/a2a"
	"github.com/ChristopherDavenport/dax/ext/coding"
	"github.com/ChristopherDavenport/dax/ext/memory"
	"github.com/ChristopherDavenport/dax/extension"
)

// told is a model whose main agent makes the call a prompt spells ("tool
// args"), once, and says "ok" to anything else. A made agent, by the ROLE of its
// instructions, does the same with its message, and else answers with every
// message it has read. A message that begins with "wait " is what follows, once
// hold is closed.
type told struct {
	hold chan struct{}
	mu   sync.Mutex
	asks map[string]int
}

func (m *told) CreateStream(ctx context.Context, req openresponses.Request, sink openresponses.EventSink) error {
	role := "main"
	if f := roleMark.FindStringSubmatch(req.Instructions); f != nil {
		role = f[1]
	}
	m.mu.Lock()
	if m.asks == nil {
		m.asks = map[string]int{}
	}
	m.asks[role]++
	m.mu.Unlock()
	said, called, out := []string{}, false, ""
	for _, it := range req.Input {
		switch it := it.(type) {
		case *openresponses.Message:
			// What the session says itself is no prompt.
			if it.Role == openresponses.RoleUser && !strings.HasPrefix(it.Text(), "[") && !strings.Contains(it.Text(), "<<<delivered-data") {
				said, called = append(said, it.Text()), false
			}
		case *openresponses.FunctionCall:
			called = true
		case *openresponses.FunctionCallOutput:
			out = it.Output.Text
		}
	}
	last, waits := strings.CutPrefix(said[len(said)-1], "wait ")
	if waits && !called {
		select {
		case <-m.hold:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	if name, args, ok := strings.Cut(last, " "); ok && !called && strings.HasPrefix(args, "{") {
		return scriptCall(req, sink, name, args)
	}
	if role == "main" {
		return agentSays(req, sink, "ok")
	}
	if called {
		return agentSays(req, sink, role+" got "+out)
	}
	return agentSays(req, sink, fmt.Sprintf("%s heard %q", role, said))
}

func (m *told) requests(role string) int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.asks[role]
}

// tellMain has the main agent make a call, and is what it returned and what came of
// it: its late result where it has one.
func tellMain(t *testing.T, s *agent.Session, name, args string) (returned, result string) {
	t.Helper()
	returned = beginMain(t, s, name, args)
	ctx, cancel := context.WithTimeout(t.Context(), patience)
	defer cancel()
	if err := s.Agent().WaitForTasks(ctx); err != nil {
		t.Fatal(err)
	}
	if err := s.Agent().WaitForIdle(ctx); err != nil {
		t.Fatal(err)
	}
	return returned, lateOf(s, returned)
}

// beginMain has the main agent make a call, and is what it returned. A run
// that something late began by itself is waited for.
func beginMain(t *testing.T, s *agent.Session, name, args string) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), patience)
	defer cancel()
	end, err := agent.Drive(ctx, s, agent.Rules{}, openresponses.UserText(name+" "+args))
	for errors.Is(err, agentturn.ErrRunning) && ctx.Err() == nil {
		time.Sleep(10 * time.Millisecond)
		end, err = agent.Drive(ctx, s, agent.Rules{}, openresponses.UserText(name+" "+args))
	}
	if err != nil {
		t.Fatal(err)
	}
	outs := returnedIn(end)
	if len(outs) == 0 {
		t.Fatalf("%s %s: no output", name, args)
	}
	return outs[0]
}

// lateOf is the late result of the call that returned what is given, or that.
func lateOf(s *agent.Session, returned string) string {
	call := ""
	for _, it := range s.Agent().State().Transcript {
		if o, ok := it.(*openresponses.FunctionCallOutput); ok {
			if _, late := openresponses.ItemLate(o); late && o.CallID == call {
				return o.Output.Text
			} else if o.Output.Text == returned {
				call = o.CallID
			}
		}
	}
	return returned
}

func agentCall(name, input, more string) string {
	b, _ := json.Marshal(input)
	return fmt.Sprintf(`{"agent":%q,"input":%s%s}`, name, b, more)
}

func makes(name, role, more string) string { return made(name, role, more)[1] }

func contextOf(t *testing.T, out string) string {
	t.Helper()
	f := contextID.FindStringSubmatch(out)
	if f == nil {
		t.Fatalf("no context in %q", out)
	}
	return f[1]
}

func taskOf(t *testing.T, out string) string {
	t.Helper()
	f := taskID.FindStringSubmatch(out)
	if f == nil {
		t.Fatalf("no task in %q", out)
	}
	return f[1]
}

// Work without a context is new work, in one dax chose, of the agent's name and
// its generation; a context goes on with the conversation, a resumed session's
// too.
func TestAMadeAgentsConversation(t *testing.T) {
	t.Parallel()
	store, dir, udir := agentsession.NewMemoryStore(), t.TempDir(), t.TempDir()
	model := &told{}
	s, err := agent.New(t.Context(), peerOptions(model, store, dir, udir))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	beginMain(t, s, daxa2a.CreateTool, makes("scout", "S", ""))
	_, one := tellMain(t, s, daxa2a.AgentSendTool, agentCall("scout", "one", ""))
	_, two := tellMain(t, s, daxa2a.AgentSendTool, agentCall("scout", "two", ""))
	at := contextOf(t, one)
	if !regexp.MustCompile(`^peer_scout_c[0-9a-f]{16,}$`).MatchString(at) || at == contextOf(t, two) {
		t.Errorf("contexts %q and %q", at, contextOf(t, two))
	}
	if !strings.Contains(one, `S heard ["one"]`) || !strings.Contains(two, `S heard ["two"]`) {
		t.Errorf("answers %q, %q", one, two)
	}
	more := agentCall("scout", "three", `,"context":"`+at+`"`)
	if _, three := tellMain(t, s, daxa2a.AgentSendTool, more); !strings.Contains(three, `S heard ["one" "three"]`) || contextOf(t, three) != at {
		t.Errorf("gone on with: %q", three)
	}
	if ids := spawnIDsOf(t, s); !slices.Contains(ids, at) {
		t.Errorf("the record links %q, want %s", ids, at)
	}
	id := s.ID()
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	again, err := agent.Resume(t.Context(), peerOptions(model, store, dir, udir), id)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { again.Close() })
	if _, four := tellMain(t, again, daxa2a.AgentSendTool, agentCall("scout", "four", `,"context":"`+at+`"`)); !strings.Contains(four, `S heard ["one" "three" "four"]`) {
		t.Errorf("gone on with after a resume: %q", four)
	}
}

// A context or a task that is not the loop's own with the agent is refused by
// every tool that takes one, before the agent, its store or the record is asked,
// in the same words whether there is one or not.
func TestAnIDThatIsNotTheLoopsIsRefused(t *testing.T) {
	t.Parallel()
	model := &told{}
	store := agentsession.NewMemoryStore()
	o := peerOptions(model, store, t.TempDir(), t.TempDir())
	o.Extensions = []extension.Extension{coding.New(0), daxa2a.New(daxa2a.Options{Subagent: scriptedSub})}
	s, err := agent.New(t.Context(), o)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	beginMain(t, s, daxa2a.CreateTool, makes("scout", "S", ""))
	_, old := tellMain(t, s, daxa2a.AgentSendTool, agentCall("scout", "the older one's", ""))
	beginMain(t, s, daxa2a.CloseTool, `{"name":"scout"}`)
	beginMain(t, s, daxa2a.CreateTool, makes("scout", "S", ""))
	_, own := tellMain(t, s, daxa2a.AgentSendTool, agentCall("scout", "its own", ""))
	beginMain(t, s, daxa2a.CreateTool, makes("other", "O", ""))
	_, other := tellMain(t, s, daxa2a.AgentSendTool, agentCall("other", "the other's", ""))
	// Another loop with an agent of the same name.
	beginMain(t, s, daxa2a.CreateTool, makes("ay", "A", `,"tools":["read","agent_create","agent_send"]`))
	_, ay := tellMain(t, s, daxa2a.AgentSendTool, agentCall("ay", daxa2a.CreateTool+" "+makes("scout", "S", `,"tools":["read"]`), ""))
	if !strings.Contains(ay, "Created the agent scout") {
		t.Fatalf("the other loop made no scout: %q", ay)
	}
	_, nested := tellMain(t, s, daxa2a.AgentSendTool, agentCall("ay", daxa2a.AgentSendTool+" "+agentCall("scout", "the other loop's", ""), `,"context":"`+contextOf(t, ay)+`"`))
	inner := regexp.MustCompile(`peer_scout_c[0-9a-f]+`).FindString(nested)
	if inner == "" {
		t.Fatalf("the other loop's scout has no context: %q", nested)
	}
	// And one of the same name and generation as the main conversation's.
	at := `,"context":"` + contextOf(t, ay) + `"`
	tellMain(t, s, daxa2a.AgentSendTool, agentCall("ay", daxa2a.CreateTool+" "+makes("other", "O", `,"tools":["read"]`), at))
	_, nested = tellMain(t, s, daxa2a.AgentSendTool, agentCall("ay", daxa2a.AgentSendTool+" "+agentCall("other", "the other loop's", ""), at))
	twin := regexp.MustCompile(`peer_other_c[0-9a-f]+`).FindString(nested)
	if twin == "" {
		t.Fatalf("the other loop's other has no context: %q", nested)
	}
	if _, err := s.Kit.StartChild(s.RunContext(t.Context()), memory.PassSpawnID); err != nil {
		t.Fatal(err)
	}

	mine, task := contextOf(t, own), taskOf(t, own)
	const refused = "Error: no such context or task of yours with the agent scout: use an id that a result of yours with it gave, or leave them out to start fresh"
	entries := func() int {
		sess, err := store.Open(t.Context(), s.ID())
		if err != nil {
			t.Fatal(err)
		}
		n := 0
		for _, e := range sess.Entries() {
			if _, link := e.(*agentsession.LinkEntry); link {
				n++
			}
		}
		return n
	}
	contexts := map[string]string{
		"another agent's":        contextOf(t, other),
		"the older generation's": contextOf(t, old),
		"another loop's":         inner,
		"the memory pass's":      memory.PassSpawnID,
		"the main session's":     s.ID(),
		"a child session's":      agentsession.SpawnedSessionID(s.ID(), mine),
		"made up":                "peer_scoutG1_c0123456789abcdef",
		"in another case":        strings.ToUpper(mine),
		"after a space":          " " + mine,
		"before a space":         mine + " ",
		"a task's":               task,
	}
	tasks := map[string]string{
		"another agent's":        taskOf(t, other),
		"the older generation's": taskOf(t, old),
		"made up":                "01a2b495-9cb9-7e82-8343-28b51337ab06",
		"in another case":        strings.ToUpper(task),
		"after a space":          " " + task,
		"a context's":            mine,
	}
	check := func(what, tool, args string) {
		t.Helper()
		links, asked := entries(), model.requests("S")+model.requests("O")
		if out, _ := tellMain(t, s, tool, args); out != refused {
			t.Errorf("%s, %s = %q, want it refused", tool, what, out)
		}
		if n := entries() - links; n != 0 {
			t.Errorf("%s, %s: %d sessions were linked", tool, what, n)
		}
		if n := model.requests("S") + model.requests("O") - asked; n != 0 {
			t.Errorf("%s, %s: an agent was asked %d times", tool, what, n)
		}
	}
	for what, id := range contexts {
		check("a context "+what, daxa2a.AgentSendTool, agentCall("scout", "let me in", `,"context":"`+id+`"`))
	}
	for what, id := range tasks {
		check("a task "+what, daxa2a.AgentSendTool, agentCall("scout", "let me in", `,"task":"`+id+`"`))
		check("refers_to "+what, daxa2a.AgentSendTool, agentCall("scout", "let me in", `,"refers_to":["`+task+`","`+id+`"]`))
		check("a task "+what, daxa2a.AgentReadTool, `{"agent":"scout","task":"`+id+`"}`)
		check("a task "+what, daxa2a.AgentCancelTool, `{"agent":"scout","task":"`+id+`"}`)
	}
	// Written in another case, a key the server would read is refused too.
	for _, key := range []string{"Context", "Task", "Refers_to"} {
		out, _ := tellMain(t, s, daxa2a.AgentSendTool, agentCall("scout", "let me in", `,"`+key+`":"`+contextOf(t, other)+`"`))
		if !strings.Contains(out, "in another case") {
			t.Errorf("the key %s = %q", key, out)
		}
	}
	asked := model.requests("O")
	if _, out := tellMain(t, s, daxa2a.AgentSendTool, agentCall("other", "let me in", `,"context":"`+twin+`"`)); out != strings.ReplaceAll(refused, "agent scout", "agent other") || model.requests("O") != asked {
		t.Errorf("another loop's context of the same name and generation = %q", out)
	}
	// Its own are there to be refused.
	if _, out := tellMain(t, s, daxa2a.AgentReadTool, `{"agent":"scout","task":"`+task+`"}`); !strings.Contains(out, `S heard ["its own"]`) {
		t.Errorf("agent_read of its own = %q", out)
	}
	if _, out := tellMain(t, s, daxa2a.AgentSendTool, agentCall("scout", "more", `,"context":"`+mine+`","refers_to":["`+task+`"]`)); !strings.Contains(out, `S heard ["its own" "more"]`) {
		t.Errorf("agent_send to its own = %q", out)
	}
}
