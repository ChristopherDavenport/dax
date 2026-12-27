package a2a_test

// One scripted model for the tests of agents that make and reach agents, and
// what those tests share.

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/ChristopherDavenport/agentsession"
	"github.com/ChristopherDavenport/agenttool"
	"github.com/ChristopherDavenport/agentturn"
	"github.com/ChristopherDavenport/openresponses"

	"github.com/ChristopherDavenport/dax/agent"
	daxa2a "github.com/ChristopherDavenport/dax/ext/a2a"
	"github.com/ChristopherDavenport/dax/ext/coding"
	"github.com/ChristopherDavenport/dax/ext/tasks"
	"github.com/ChristopherDavenport/dax/extension"
)

// roles is the model of every agent of a session. An agent's role is the
// ROLE-<name> its instructions hold, for an A2A caller's the ALICE or BOB that its
// first message begins with, and "main" for the main agent. It makes its
// role's calls, one a request, in order, counted after the last message somebody
// sent it, and then answers "<role> says: <the last output>", or, to an event or
// a late result of anything but an agent_send, "<role> woken: <it>". In a call's
// arguments $TASK and $CONTEXT are those its agent's last message had.
type roles struct {
	// hook, when set, is called first with the last message sent to the role and
	// the outputs since; it may block, and its error ends the request.
	hook func(ctx context.Context, role, last string, outs []string) error
	// answers, by role, replace the closing text.
	answers map[string]func(outs []string) string
	// woken, by role, is the call it makes to the late result of anything but an
	// agent_send.
	woken map[string][2]string

	mu    sync.Mutex
	calls map[string][][2]string
	seen  map[string]*roleSaw
}

// roleSaw is what a role's last request held: the user messages, the tools
// offered, the last output read and the instructions; and how many it made.
type roleSaw struct {
	users, tools        []string
	read, instructions  string
	requests            int
	everRead, everUsers []string
}

func script(calls map[string][][2]string) *roles { return &roles{calls: calls} }

// then replaces the calls of each role given.
func (s *roles) then(calls map[string][][2]string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for role, c := range calls {
		s.calls[role] = c
	}
}

func (s *roles) of(role string) roleSaw {
	s.mu.Lock()
	defer s.mu.Unlock()
	if saw := s.seen[role]; saw != nil {
		return *saw
	}
	return roleSaw{}
}

// told says a user message a request of the role's held has every one of words.
func (s *roles) told(role string, words ...string) bool {
	return slices.ContainsFunc(s.of(role).everUsers, func(u string) bool {
		return !slices.ContainsFunc(words, func(w string) bool { return !strings.Contains(u, w) })
	})
}

var callerMark = regexp.MustCompile(`^(ALICE|BOB)\b`)

// ofAgent finds the agent an output of agent_send is of.
var ofAgent = regexp.MustCompile(`^agent "([^"]+)"; `)

func (s *roles) CreateStream(ctx context.Context, req openresponses.Request, sink openresponses.EventSink) error {
	role := "main"
	if m := roleMark.FindStringSubmatch(req.Instructions); m != nil {
		role = m[1]
	}
	raw := presented(req)
	if first, ok := raw[0].(*openresponses.Message); ok && role == "main" {
		if m := callerMark.FindString(first.Text()); m != "" {
			role = m
		}
	}
	tasks, contexts := map[string]string{}, map[string]string{}
	for _, it := range raw {
		o, ok := it.(*openresponses.FunctionCallOutput)
		if !ok {
			continue
		}
		if a := ofAgent.FindStringSubmatch(o.Output.Text); a != nil {
			if f := taskID.FindStringSubmatch(o.Output.Text); f != nil {
				tasks[a[1]] = f[1]
			}
			if f := contextID.FindStringSubmatch(o.Output.Text); f != nil {
				contexts[a[1]] = f[1]
			}
		}
	}
	last, all, outs, users := "", []string{}, []string{}, []string{}
	for _, it := range sentInput(req) {
		switch it := it.(type) {
		case *openresponses.Message:
			if it.Role != openresponses.RoleUser {
				continue
			}
			users = append(users, it.Text())
			// What the session says itself is no message.
			if !strings.HasPrefix(it.Text(), "[") {
				last, outs = it.Text(), nil
			}
		case *openresponses.FunctionCallOutput:
			outs, all = append(outs, it.Output.Text), append(all, it.Output.Text)
		}
	}
	s.mu.Lock()
	if s.seen == nil {
		s.seen = map[string]*roleSaw{}
	}
	saw := s.seen[role]
	if saw == nil {
		saw = &roleSaw{}
		s.seen[role] = saw
	}
	saw.requests++
	saw.users, saw.instructions, saw.tools = users, req.Instructions, nil
	for _, t := range req.Tools {
		saw.tools = append(saw.tools, toolName(t))
	}
	if len(all) > 0 {
		saw.read = all[len(all)-1]
	}
	for _, u := range users {
		if !slices.Contains(saw.everUsers, u) {
			saw.everUsers = append(saw.everUsers, u)
		}
	}
	for _, o := range all {
		if !slices.Contains(saw.everRead, o) {
			saw.everRead = append(saw.everRead, o)
		}
	}
	calls := s.calls[role]
	s.mu.Unlock()
	if s.hook != nil {
		if err := s.hook(ctx, role, last, outs); err != nil {
			return err
		}
	}
	if len(outs) < len(calls) {
		name, args := calls[len(outs)][0], calls[len(outs)][1]
		var to struct{ Agent string }
		_ = json.Unmarshal([]byte(args), &to)
		args = strings.NewReplacer("$TASK", tasks[to.Agent], "$CONTEXT", contexts[to.Agent]).Replace(args)
		return scriptCall(req, sink, name, args)
	}
	if m, ok := raw[len(raw)-1].(*openresponses.Message); ok && strings.HasPrefix(m.Text(), "[") && !lateSend.MatchString(m.Text()) {
		if c := s.woken[role]; c[0] != "" && strings.HasPrefix(m.Text(), "[The late result") {
			return scriptCall(req, sink, c[0], c[1])
		}
		return agentSays(req, sink, role+" woken: "+m.Text())
	}
	if f := s.answers[role]; f != nil {
		return agentSays(req, sink, f(outs))
	}
	said := ""
	if len(outs) > 0 {
		said = outs[len(outs)-1]
	}
	return agentSays(req, sink, role+" says: "+said)
}

// goOn is a message that goes on in the context the agent's last one had.
func goOn(name, input string) [2]string {
	return [2]string{daxa2a.AgentSendTool, agentCall(name, input, `,"context":"$CONTEXT"`)}
}

// makesWith is a peer_create giving the agent the tools.
func makesWith(name, role string, tools ...string) [2]string {
	b, _ := json.Marshal(tools)
	return made(name, role, `,"tools":`+string(b))
}

// reachTools are the tools with which an agent makes and reaches agents.
var reachTools = []string{daxa2a.CreateTool, daxa2a.AgentSendTool, daxa2a.AgentsTool}

// startIn is a background call that starts command.
func startIn(command string) [2]string {
	b, _ := json.Marshal(map[string]string{"action": "start", "command": command})
	return [2]string{"background", string(b)}
}

// rolesSession is a session over model, with task_cancel and the commands an
// agent runs allowed; peerOptions' rules and extensions, changed by edit.
func rolesSession(t *testing.T, model openresponses.Streamer, edit ...func(*agent.Options)) (*agent.Session, agent.Options, *daxa2a.Watch) {
	t.Helper()
	o, w := rolesOptions(model, agentsession.NewMemoryStore(), t.TempDir(), t.TempDir())
	for _, f := range edit {
		f(&o)
	}
	s, err := agent.New(t.Context(), o)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s, o, w
}

func rolesOptions(model openresponses.Streamer, store agentsession.Store, dir, userDir string) (agent.Options, *daxa2a.Watch) {
	w := new(daxa2a.Watch)
	o := peerOptions(model, store, dir, userDir)
	o.Policy.User.Allow = append(o.Policy.User.Allow, "background", "write", "task_cancel", daxa2a.AgentCancelTool, daxa2a.CloseTool)
	o.Extensions = []extension.Extension{coding.New(0), daxa2a.New(daxa2a.Options{Subagent: scriptedSub}.Watching(w)), tasks.New()}
	return o, w
}

// depth sets how deep agents may nest.
func depth(n int) func(*agent.Options) {
	return func(o *agent.Options) { o.MaxSubagentDepth = &n }
}

// allowing leaves the user's rules allowing names alone.
func allowing(names ...string) func(*agent.Options) {
	return func(o *agent.Options) { o.Policy.User.Allow = names }
}

// answered runs one message of the main agent's to its end, its agents' work and
// what that woke done: what its calls came to.
func answered(t *testing.T, s *agent.Session, r agent.Rules) []string {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	end, err := driven(t, ctx, s, r, openresponses.UserText("go"))
	if err != nil || end.Reason != agentturn.ReasonDone {
		t.Fatalf("the run: %+v, %v", end, err)
	}
	return outputs(end)
}

// begun is answered for a message that leaves work going on: what its calls
// returned.
func begun(t *testing.T, s *agent.Session) []string {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	end, err := agent.Drive(ctx, s, agent.Rules{}, openresponses.UserText("go"))
	if err != nil || end.Reason != agentturn.ReasonDone {
		t.Fatalf("the run: %+v, %v", end, err)
	}
	return outputs(end)
}

// rest waits for every task of the session's and the runs they wake.
func rest(t *testing.T, s *agent.Session) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	if err := s.Agent().WaitForTasks(ctx); err != nil {
		t.Fatal(err)
	}
	if err := s.Agent().WaitForIdle(ctx); err != nil {
		t.Fatal(err)
	}
}

// saidLast is the last thing the main agent said.
func saidLast(s *agent.Session) string {
	last := ""
	for _, it := range s.Agent().State().Transcript {
		if m, ok := it.(*openresponses.Message); ok && m.Role == openresponses.RoleAssistant {
			last = m.Text()
		}
	}
	return last
}

// reopened is a session closed and resumed over model.
func reopened(t *testing.T, s *agent.Session, o agent.Options, model openresponses.Streamer) *agent.Session {
	t.Helper()
	id := s.ID()
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	next, _ := rolesOptions(model, o.Store, o.Dir, o.UserDir)
	next.MaxSubagentDepth, next.Policy = o.MaxSubagentDepth, o.Policy
	again, err := agent.Resume(t.Context(), next, id)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { again.Close() })
	return again
}

// childOf is the session an agent of the session parent has for a context.
func childOf(t *testing.T, store agentsession.Store, parent, at string) *agentsession.Session {
	t.Helper()
	s, err := store.Open(t.Context(), agentsession.SpawnedSessionID(parent, at))
	if err != nil {
		t.Fatalf("the session of the context %s under %s: %v", at, parent, err)
	}
	return s
}

// verifies fails the test for each response, record and link of the session that
// does not verify.
func verifies(t *testing.T, name string, s *agentsession.Session, store agentsession.Store) {
	t.Helper()
	for _, e := range s.Entries() {
		if r, ok := e.(*agentsession.ResponseEntry); ok {
			if err := s.Verify(r.Base().ID); err != nil {
				t.Errorf("%s: response %s: %v", name, r.Base().ID, err)
			}
		}
	}
	for _, leaf := range s.Leaves() {
		if err := s.VerifyRecords(leaf); err != nil {
			t.Errorf("%s: records to %s: %v", name, leaf, err)
		}
	}
	if err := s.VerifyLinks(func(id string) (*agentsession.Session, error) { return store.Open(t.Context(), id) }); err != nil {
		t.Errorf("%s: links: %v", name, err)
	}
}

// A server command writes its pid to file and runs on; pidIn waits for that.
func serving(file string) string { return "echo $$ > " + file + "; exec sleep 300" }

func pidIn(t *testing.T, file string) int {
	t.Helper()
	pid := 0
	waitUntil(t, "the pid file "+filepath.Base(file), func() bool {
		b, err := os.ReadFile(file)
		if err != nil {
			return false
		}
		pid, err = strconv.Atoi(strings.TrimSpace(string(b)))
		return err == nil && pid > 0
	})
	t.Cleanup(func() { _ = syscall.Kill(pid, syscall.SIGKILL) })
	return pid
}

func runs(pid int) bool { return syscall.Kill(pid, 0) == nil }

// onceOpen is a command that says word once the file gate is there.
func onceOpen(gate, word string) string {
	return "while [ ! -e " + gate + " ]; do sleep 0.05; done; echo " + word
}

func openUp(t *testing.T, gate string) {
	t.Helper()
	if err := os.WriteFile(gate, nil, 0o600); err != nil {
		t.Fatal(err)
	}
}

// commandsOf are the ids of the running background commands the main agent's
// tasks list shows as those an agent of that name began.
func commandsOf(t *testing.T, s *agent.Session, peer string) (ids []string) {
	t.Helper()
	for line := range strings.SplitSeq(toolOf(t, s, "tasks", `{}`), "\n") {
		if strings.Contains(line, "] background (call ") && strings.Contains(line, "(started by the peer "+peer+")") {
			id, _, _ := strings.Cut(strings.TrimPrefix(line, "["), "]")
			ids = append(ids, id)
		}
	}
	return ids
}

// toolOf calls a tool of the main agent's outside a run.
func toolOf(t *testing.T, s *agent.Session, name, args string) string {
	t.Helper()
	tl, ok := s.Kit.LookupTool(name)
	if !ok {
		t.Fatalf("the session has no tool %s", name)
	}
	res, err := tl.Execute(t.Context(), agenttool.Call{ID: "test", Args: json.RawMessage(args)})
	if err != nil {
		t.Fatal(err)
	}
	return res.Output.Text
}

// endOf is all of the session's transcript as a run's end: a run asked a question
// reports only what came after the answer.
func endOf(s *agent.Session) *agentturn.RunEnd {
	return &agentturn.RunEnd{Items: came(s.Agent().State().Transcript, 0)}
}

// ran says whether the file a call makes is in the session's directory.
func ran(t *testing.T, o agent.Options, name string) bool {
	t.Helper()
	_, err := os.Stat(filepath.Join(o.Dir, name))
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	return err == nil
}

// entriesOf is all a session's record holds, as JSON.
func entriesOf(t *testing.T, s *agentsession.Session) string {
	t.Helper()
	b, err := json.Marshal(s.Entries())
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}
