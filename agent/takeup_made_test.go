package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/ChristopherDavenport/agentkit"
	"github.com/ChristopherDavenport/agentsession"
	"github.com/ChristopherDavenport/agentsession/cas"
	"github.com/ChristopherDavenport/agenttool"
	"github.com/ChristopherDavenport/agentturn"
	"github.com/ChristopherDavenport/agentturn/session"
	"github.com/ChristopherDavenport/openresponses"

	daxa2a "github.com/ChristopherDavenport/dax/ext/a2a"
	"github.com/ChristopherDavenport/dax/ext/agents"
	"github.com/ChristopherDavenport/dax/extension"
	"github.com/ChristopherDavenport/dax/internal/cutcall"
	"github.com/ChristopherDavenport/dax/policy"
)

// leaveAgentArg has the test binary be a dax that is killed while an agent
// it made is at work (leaveAgent).
const leaveAgentArg = "leave-agent"

// madeAgentOptions is a session under base on model, which makes agents.
// Commands and writes run unasked, unless base holds the file asks, under which
// writes ask.
func madeAgentOptions(base string, model openresponses.Streamer) Options {
	allow := []string{daxa2a.CreateTool, daxa2a.AgentSendTool, "background", "bash"}
	if !fileExists(filepath.Join(base, "asks")) {
		allow = append(allow, "write")
	}
	o := waitingOptions(base, model, policy.Rules{Allow: allow}, "")
	o.Extensions = append(o.Extensions, daxa2a.New(daxa2a.Options{Subagent: agents.Options{Model: "scripted"}}))
	return o
}

// leaveAgent runs the scripts base/scripts.json holds, and ends the process as
// a kill would, closing nothing: once a command has made project/stalled, or
// once a person is asked. With the file base/quit it quits instead, and ends
// that way in the middle of its close, after the agent's tasks and before the
// tools. It prints the session's ID.
func leaveAgent(base string) error {
	data, err := os.ReadFile(filepath.Join(base, "scripts.json"))
	if err != nil {
		return err
	}
	var scripts perPrompt
	if err := json.Unmarshal(data, &scripts); err != nil {
		return err
	}
	ctx := context.Background()
	var s *Session
	stop := sync.OnceFunc(func() {
		fmt.Println(s.ID())
		os.Exit(0)
	})
	o := madeAgentOptions(base, scripts)
	quit := fileExists(filepath.Join(base, "quit"))
	if quit {
		o.Extensions = append(o.Extensions, extension.Extension{Name: "cut", Kit: func(env extension.Env) ([]agentkit.Option, error) {
			env.OnClose(stop)
			return nil, nil
		}})
	}
	if s, err = New(ctx, o); err != nil {
		return err
	}
	if quit {
		if _, err := s.Prompt(ctx, openresponses.UserText("go")); err != nil {
			return err
		}
		// Until the agent's command is on the list and open on its record.
		for !commandOpen(ctx, s) {
			time.Sleep(time.Millisecond)
		}
		return fmt.Errorf("the close ran to its end: %v", s.Close())
	}
	defer s.Answering()()
	s.Subscribe(func(_ context.Context, ev agentturn.Event) error {
		if _, ok := ev.(*agentturn.Question); ok {
			stop()
		}
		return nil
	})
	go func() {
		for !fileExists(filepath.Join(base, "project", "stalled")) {
			time.Sleep(time.Millisecond)
		}
		stop()
	}()
	end, err := s.Prompt(ctx, openresponses.UserText("go"))
	// A question may be the run's end rather than an event.
	time.Sleep(patience)
	return fmt.Errorf("nothing stopped the process: the run ended %+v, %v", end, err)
}

// commandOpen says a task of s's list is open on its agent's record.
func commandOpen(ctx context.Context, s *Session) bool {
	all := s.shared.visible(ctx, func(string) bool { return true })
	if len(all) == 0 {
		return false
	}
	child, err := s.peek(ctx, all[0].session)
	if err != nil {
		return false
	}
	open, err := session.OpenTasks(child)
	return err == nil && len(open) > 0
}

// killedWithAgent runs scripts in another process, which is killed at work,
// and returns the session's ID.
func killedWithAgent(t *testing.T, base string, scripts perPrompt) string {
	t.Helper()
	data, err := json.Marshal(scripts)
	if err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(base, "scripts.json"), string(data))
	ctx, cancel := context.WithTimeout(t.Context(), 2*patience)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], leaveAgentArg, base)
	cmd.Stderr = os.Stderr
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("the first process: %v\n%s", err, out)
	}
	return strings.TrimSpace(string(out))
}

// conversationOf is the context of the conversation with the agent named name,
// as the record under base links it.
func conversationOf(t *testing.T, base, name string) string {
	t.Helper()
	store, err := cas.Open(filepath.Join(base, "sessions"), cas.WithReadOnly())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	for sum, err := range store.List(t.Context(), agentsession.ListFilter{}) {
		if err != nil {
			t.Fatal(err)
		}
		sess, err := store.Read(t.Context(), sum.Header.ID)
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range sess.Entries() {
			if l, ok := e.(*agentsession.LinkEntry); ok {
				if peer, _, _, ok := daxa2a.ParseSpawnID(l.SpawnID); ok && peer == name {
					return l.SpawnID
				}
			}
		}
	}
	t.Fatalf("the record links no conversation with %s", name)
	return ""
}

// sendOn is the call that sends the agent named name input in the conversation
// it was left in under base.
func sendOn(t *testing.T, base, name, input string) [][2]string {
	t.Helper()
	args, err := json.Marshal(map[string]any{"agent": name, "input": input, "context": conversationOf(t, base, name)})
	if err != nil {
		t.Fatal(err)
	}
	return [][2]string{{daxa2a.AgentSendTool, string(args)}}
}

// sendAgain prompts a resumed s with "first", then with "again". The first
// run takes what the resume has to say of the main agent's own cut message,
// which a scripted model would else count as the answer to the call "again"
// has it make.
func sendAgain(t *testing.T, s *Session) {
	t.Helper()
	for _, said := range []string{"first", "again"} {
		if _, err := promptOn(t.Context(), s, said, nil); err != nil {
			t.Fatal(err)
		}
	}
}

// seenBy is perPrompt that keeps what each request carried.
type seenBy struct {
	perPrompt
	mu     sync.Mutex
	inputs []openresponses.Items
}

func (m *seenBy) CreateStream(ctx context.Context, req openresponses.Request, sink openresponses.EventSink) error {
	m.mu.Lock()
	m.inputs = append(m.inputs, sentInput(req))
	m.mu.Unlock()
	return m.perPrompt.CreateStream(ctx, req, sink)
}

func (m *seenBy) requests() []openresponses.Items {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.inputs
}

// last is the last request that has a user message said.
func (m *seenBy) last(said string) openresponses.Items {
	var found openresponses.Items
	for _, in := range m.requests() {
		for _, it := range in {
			if msg, ok := it.(*openresponses.Message); ok && msg.Role == openresponses.RoleUser && msg.Text() == said {
				found = in
			}
		}
	}
	return found
}

// toldOf are the messages of in that hold part, and outputsOf what in answers
// each call of a tool named name.
func toldOf(in openresponses.Items, part string) []string {
	var told []string
	for _, it := range in {
		if msg, ok := it.(*openresponses.Message); ok && strings.Contains(msg.Text(), part) {
			told = append(told, msg.Text())
		}
	}
	return told
}

func outputsOf(in openresponses.Items, name string) []string {
	calls := map[string]bool{}
	var outs []string
	for _, it := range in {
		switch v := it.(type) {
		case *openresponses.FunctionCall:
			calls[v.CallID] = v.Name == name
		case *openresponses.FunctionCallOutput:
			if calls[v.CallID] {
				outs = append(outs, v.Output.String())
			}
		}
	}
	return outs
}

// allRecords are the background records of every session of s's store, by the
// session.
func allRecords(t *testing.T, s *Session) map[string][]agenttool.Background {
	t.Helper()
	out := map[string][]agenttool.Background{}
	for sum, err := range s.store.List(t.Context(), agentsession.ListFilter{}) {
		if err != nil {
			t.Fatal(err)
		}
		sess, err := s.peek(t.Context(), sum.Header.ID)
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range sess.Entries() {
			var bg agenttool.Background
			if c, ok := e.(*agentsession.CustomEntry); ok && c.NS == agenttool.BackgroundNS && json.Unmarshal(c.Data, &bg) == nil {
				out[sum.Header.ID] = append(out[sum.Header.ID], bg)
			}
		}
	}
	return out
}

const lostHeader = "did not last through a restart"

// ofGroup says said tells that the process group pid was ended.
func ofGroup(said string, pid int) bool {
	return strings.Contains(said, fmt.Sprintf("process group %d ", pid)) && strings.Contains(said, "was ended")
}

// backgroundPID is the process of the command the agent left in the background
// under base, which the test's end kills, with the one that was running.
func backgroundPID(t *testing.T, base string) int {
	t.Helper()
	pid := 0
	for _, name := range []string{"fg.pid", "bg.pid"} {
		data, err := os.ReadFile(filepath.Join(base, "project", name))
		if err != nil {
			t.Fatal(err)
		}
		if pid, err = strconv.Atoi(strings.TrimSpace(string(data))); err != nil {
			t.Fatal(err)
		}
		n := pid
		t.Cleanup(func() { _ = syscall.Kill(n, syscall.SIGKILL) })
	}
	if syscall.Kill(pid, 0) != nil {
		t.Fatal("the command did not outlive the process, so nothing is tested")
	}
	return pid
}

// leftCommands are the scripts of an agent killed with one command in the
// background and another running.
func leftCommands() perPrompt {
	return perPrompt{
		"go": askPeer("work", map[string]any{"tools": []string{"background", "bash"}}),
		"work": {
			{"background", `{"action":"start","command":"echo $$ > bg.pid; exec sleep 300"}`},
			{"bash", `{"command":"echo $$ > fg.pid; touch stalled; exec sleep 60"}`},
		},
	}
}

// A close that is cut before the tools are closed, by a second interrupt or a
// kill, has written no end of an agent's command: the next dax finds it, ends
// it and tells of it.
func TestAResumeAfterAQuitThatWasCutEndsAnAgentsCommand(t *testing.T) {
	t.Parallel()
	base := waitingBase(t)
	write(t, filepath.Join(base, "quit"), "")
	id := killedWithAgent(t, base, perPrompt{
		"go":   askPeer("work", map[string]any{"tools": []string{"background"}}),
		"work": {{"background", `{"action":"start","command":"echo $$ > bg.pid; exec sleep 300"}`}},
	})
	data, err := os.ReadFile(filepath.Join(base, "project", "bg.pid"))
	if err != nil {
		t.Fatal(err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = syscall.Kill(pid, syscall.SIGKILL) })
	if syscall.Kill(pid, 0) != nil {
		t.Fatal("the command did not outlive the process, so nothing is tested")
	}
	model := &seenBy{perPrompt: perPrompt{"first": nil}}
	s, err := Resume(t.Context(), madeAgentOptions(base, model), id)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	waitCond(t, "the command to end", func() bool { return syscall.Kill(pid, 0) != nil })
	// Not promptOn: the close ended the main agent's message, whose answer
	// never comes.
	if _, err := s.Prompt(t.Context(), openresponses.UserText("first")); err != nil {
		t.Fatal(err)
	}
	if told := toldOf(model.last("first"), lostHeader); len(told) != 1 || !ofGroup(told[0], pid) {
		t.Errorf("the main agent is told %q, want once, of the process group %d", told, pid)
	}
}

// A command an agent left running when dax was killed is ended on the resume,
// and the main agent is told of it once, by a delivery that starts no run. The
// agent's call that was running is answered as the main agent's is, when its
// conversation goes on. So for an agent an agent made, and the message the
// first agent had sent it is told too, as work that was not followed.
func TestAResumeTakesUpWhatAMadeAgentLeftRunning(t *testing.T) {
	t.Parallel()
	work, tools := leftCommands()["work"], []string{"background", "bash"}
	inner, _ := json.Marshal(map[string]any{"name": "inner", "description": "d", "tools": tools})
	for _, tc := range []struct {
		name    string
		scripts perPrompt
		agent   string
	}{
		{name: "an agent", agent: "worker", scripts: leftCommands()},
		{name: "an agent's agent", agent: "inner", scripts: perPrompt{
			"go":     askPeer("work", map[string]any{"tools": []string{"background", "bash", daxa2a.CreateTool, daxa2a.AgentSendTool}}),
			"work":   {{daxa2a.CreateTool, string(inner)}, {daxa2a.AgentSendTool, `{"agent":"inner","input":"deeper"}`}},
			"deeper": work,
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			base := waitingBase(t)
			id := killedWithAgent(t, base, tc.scripts)
			pid := backgroundPID(t, base)

			model := &seenBy{perPrompt: perPrompt{"first": nil, "again": sendOn(t, base, "worker", "more"), "more": nil, "and now": nil}}
			if tc.agent == "inner" {
				model.perPrompt["more"] = sendOn(t, base, "inner", "deepest")
				model.perPrompt["deepest"] = nil
			}
			s, err := Resume(t.Context(), madeAgentOptions(base, model), id)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = s.Close() }()
			// The agent's session was let go before the resume returned.
			other, err := cas.Open(filepath.Join(base, "sessions"))
			if err != nil {
				t.Fatal(err)
			}
			link := conversationOf(t, base, "worker")
			if _, err := other.Open(t.Context(), agentsession.SpawnedSessionID(id, link)); err != nil {
				t.Errorf("the agent's session after the resume: %v", err)
			}
			if err := other.Close(); err != nil {
				t.Fatal(err)
			}
			waitCond(t, "the command to end", func() bool { return syscall.Kill(pid, 0) != nil })
			if n := len(model.requests()); n != 0 {
				t.Errorf("the resume asked the model %d times, want no run", n)
			}
			ended := func(s *Session) int {
				n := 0
				for _, records := range allRecords(t, s) {
					for _, r := range records {
						if r.Phase == agenttool.BackgroundEnded && r.Kind == agenttool.BackgroundKindTask && ofGroup(r.Reason, pid) {
							n++
						}
					}
				}
				return n
			}
			if n := ended(s); n != 1 {
				t.Errorf("%d ended records of the command, want one: %+v", n, allRecords(t, s))
			}
			sendAgain(t, s)
			told := toldOf(model.last("again"), lostHeader)
			if len(told) != 1 || !strings.Contains(told[0], "the agent "+tc.agent) || !ofGroup(told[0], pid) {
				t.Errorf("the main agent is told %q, want once, of the agent %s and the process group", told, tc.agent)
			}
			sent := "the agent worker: its " + daxa2a.AgentSendTool + " call "
			if got := strings.Contains(strings.Join(told, ""), sent); got != (tc.agent == "inner") {
				t.Errorf("the main agent is told %q; a line on the agent's own message %v, want %v", told, got, !got)
			} else if got && !strings.Contains(told[0], "not followed after a restart of dax") {
				t.Errorf("the main agent is told %q, want that the message was not followed", told)
			}
			said := "more"
			if tc.agent == "inner" {
				said = "deepest"
			}
			agent := model.last(said)
			if got := outputsOf(agent, "bash"); len(got) != 1 || got[0] != cutcall.Aborted {
				t.Errorf("the agent reads of its cut call %q, want %q", got, cutcall.Aborted)
			}
			if got := outputsOf(agent, "background"); len(got) != 1 {
				t.Errorf("the agent reads of its background call %q, want its one output", got)
			}
			if err := s.Close(); err != nil {
				t.Fatal(err)
			}

			again := &seenBy{perPrompt: model.perPrompt}
			r, err := Resume(t.Context(), madeAgentOptions(base, again), id)
			if err != nil {
				t.Fatal(err)
			}
			defer r.Close()
			if n := ended(r); n != 1 {
				t.Errorf("%d ended records of the command after a second resume, want one", n)
			}
			if _, err := promptOn(t.Context(), r, "and now", nil); err != nil {
				t.Fatal(err)
			}
			if told := toldOf(again.last("and now"), lostHeader); len(told) != 1 {
				t.Errorf("after a second resume the main agent reads %d such messages, want the first one alone", len(told))
			}
		})
	}
}

// An agent's session that another holds, or that cannot be read, is said in one
// line and left: the resume goes on.
func TestAResumeSkipsAnAgentsSessionItCannotTake(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, says string
		spoil      func(t *testing.T, sessions, child string)
	}{
		{name: "held", says: "was not taken up", spoil: func(t *testing.T, sessions, child string) {
			other, err := cas.Open(sessions)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = other.Close() })
			if _, err := other.Open(t.Context(), child); err != nil {
				t.Fatal(err)
			}
		}},
		{name: "damaged", says: "could not be read", spoil: func(t *testing.T, sessions, child string) {
			headers, err := filepath.Glob(filepath.Join(sessions, "*", child, "header"))
			if err != nil || len(headers) != 1 {
				headers, err = filepath.Glob(filepath.Join(sessions, "*", "*", child, "header"))
			}
			if err != nil || len(headers) != 1 {
				t.Fatalf("the header of %s: %v, %v", child, headers, err)
			}
			write(t, headers[0], "not a header")
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			base := waitingBase(t)
			id := killedWithAgent(t, base, leftCommands())
			pid := backgroundPID(t, base)
			tc.spoil(t, filepath.Join(base, "sessions"), agentsession.SpawnedSessionID(id, conversationOf(t, base, "worker")))
			var mu sync.Mutex
			var said []string
			o := madeAgentOptions(base, &seenBy{})
			o.Log = func(format string, args ...any) {
				mu.Lock()
				defer mu.Unlock()
				said = append(said, fmt.Sprintf(format, args...))
			}
			s, err := Resume(t.Context(), o, id)
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			mu.Lock()
			defer mu.Unlock()
			var skipped []string
			for _, line := range said {
				if strings.Contains(line, tc.says) {
					skipped = append(skipped, line)
				}
			}
			if len(skipped) != 1 || strings.Contains(skipped[0], "\n") {
				t.Errorf("the resume says %q, want one line holding %q", said, tc.says)
			}
			if syscall.Kill(pid, 0) != nil {
				t.Error("the command of a session left alone was ended")
			}
		})
	}
}

// An agent's call that waited for the person when dax was killed did not run,
// and the agent reads that, not that it may have.
func TestAMadeAgentsCallThatWaitedDidNotRun(t *testing.T) {
	t.Parallel()
	base := waitingBase(t)
	write(t, filepath.Join(base, "asks"), "")
	id := killedWithAgent(t, base, perPrompt{
		"go":   askPeer("work", map[string]any{"tools": []string{"write"}}),
		"work": {{"write", `{"path":"a.txt","content":"a"}`}},
	})
	model := &seenBy{perPrompt: perPrompt{"first": nil, "again": sendOn(t, base, "worker", "more"), "more": nil}}
	s, err := Resume(t.Context(), madeAgentOptions(base, model), id)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	sendAgain(t, s)
	if got := outputsOf(model.last("more"), "write"); len(got) != 1 || got[0] != cutcall.Waiting {
		t.Errorf("the agent reads %q, want %q", got, cutcall.Waiting)
	}
	if fileExists(filepath.Join(base, "project", "a.txt")) {
		t.Error("the call that waited ran")
	}
	if told := toldOf(model.last("again"), lostHeader); len(told) != 0 {
		t.Errorf("the main agent is told %q of an agent that left nothing running", told)
	}
}

// An A2A caller's conversation is a session of its own, which the served
// session does not link: a resume leaves it to its own recovery.
func TestAResumeLeavesACallersConversationAlone(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	o := options(t, &scripted{})
	s, err := New(ctx, o)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := promptOn(ctx, s, "hello", nil); err != nil {
		t.Fatal(err)
	}
	p, err := s.OpenPeer(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	started, _ := json.Marshal(agenttool.Background{Phase: agenttool.BackgroundStarted, Kind: agenttool.BackgroundKindTask, ID: "theirs", At: time.Now()})
	if err := p.rec.RecordFunc()(agenttool.WithCall(ctx, agenttool.Call{ID: "c"}), &agenttool.Record{NS: agenttool.BackgroundNS, Data: started}); err != nil {
		t.Fatal(err)
	}
	id, theirs := s.ID(), p.ID()
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	r, err := Resume(ctx, o, id)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if got := allRecords(t, r)[theirs]; len(got) != 1 || got[0].Phase != agenttool.BackgroundStarted {
		t.Errorf("the caller's records = %+v, want its started one alone", got)
	}
}

// A dax that is quit ends what its agents run and records it, as it records a
// command that ended by itself: the next one has nothing to tell of.
func TestAResumeAfterAQuitTellsNothingOfAnAgentsCommands(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ name, command, ends string }{
		{"one that ended by itself", "echo $$ > bg.pid; sleep 1.5", "completed"},
		{"one the quit ended", "echo $$ > bg.pid; exec sleep 300", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			base := waitingBase(t)
			args, _ := json.Marshal(map[string]any{"action": "start", "command": tc.command})
			model := &seenBy{perPrompt: perPrompt{
				"go":      askPeer("work", map[string]any{"tools": []string{"background"}}),
				"work":    {{"background", string(args)}},
				"and now": nil,
			}}
			s, err := New(t.Context(), madeAgentOptions(base, model))
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = s.Close() }()
			if _, err := s.Prompt(t.Context(), openresponses.UserText("go")); err != nil {
				t.Fatal(err)
			}
			// The agent's session has the command's end once it ends.
			waitCond(t, "the agent's command", func() bool {
				if !fileExists(filepath.Join(base, "project", "bg.pid")) {
					return false
				}
				if tc.ends == "" {
					return true
				}
				for sid, records := range allRecords(t, s) {
					if sid != s.ID() && slices.ContainsFunc(records, func(r agenttool.Background) bool { return r.Reason == tc.ends }) {
						return true
					}
				}
				return false
			})
			id := s.ID()
			if err := s.Close(); err != nil {
				t.Fatal(err)
			}
			r, err := Resume(t.Context(), madeAgentOptions(base, model), id)
			if err != nil {
				t.Fatal(err)
			}
			defer r.Close()
			if _, err := r.Prompt(t.Context(), openresponses.UserText("and now")); err != nil {
				t.Fatal(err)
			}
			if told := toldOf(model.last("and now"), lostHeader); len(told) != 0 {
				t.Errorf("after a quit the main agent is told %q", told)
			}
		})
	}
}
