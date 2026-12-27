//go:build oldroute

package a2a_test

// What a loop may hand on is the loop's, not the call's: a nested peer
// built again, by a send after a resume or after its creator's task was
// cancelled, is given what its creator holds and is at the level it was.

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ChristopherDavenport/agentsession"
	"github.com/ChristopherDavenport/openresponses"

	"github.com/ChristopherDavenport/dax/agent"
	daxa2a "github.com/ChristopherDavenport/dax/ext/a2a"
	"github.com/ChristopherDavenport/dax/ext/coding"
	"github.com/ChristopherDavenport/dax/ext/tasks"
	"github.com/ChristopherDavenport/dax/extension"
)

// loopScript is a nestScript that keeps the tools each role's last
// request offered it, and whose role A does not answer the message
// "hang" until its run is cancelled.
type loopScript struct {
	*nestScript

	toolsMu sync.Mutex
	offered map[string][]string
	// read is, by role, the last call output the role's requests held.
	read map[string]string
}

func loopScripted(calls map[string][][2]string) *loopScript {
	return &loopScript{nestScript: &nestScript{calls: calls}, offered: map[string][]string{}, read: map[string]string{}}
}

func (s *loopScript) CreateStream(ctx context.Context, req openresponses.Request, sink openresponses.EventSink) error {
	role, last := "main", ""
	if m := roleMark.FindStringSubmatch(fmt.Sprint(req.Instructions)); m != nil {
		role = m[1]
	}
	out := ""
	for _, it := range sentInput(req) {
		switch it := it.(type) {
		case *openresponses.Message:
			if it.Role == openresponses.RoleUser {
				last = it.Text()
			}
		case *openresponses.FunctionCallOutput:
			out = it.Output.Text
		}
	}
	var names []string
	for _, t := range req.Tools {
		names = append(names, toolName(t))
	}
	s.toolsMu.Lock()
	s.offered[role] = names
	if out != "" {
		s.read[role] = out
	}
	s.toolsMu.Unlock()
	if role == "A" && last == "hang" {
		<-ctx.Done()
		return ctx.Err()
	}
	return s.nestScript.CreateStream(ctx, req, sink)
}

func (s *loopScript) toolsOf(role string) []string {
	s.toolsMu.Lock()
	defer s.toolsMu.Unlock()
	return s.offered[role]
}

// readBy is the last call output role read.
func (s *loopScript) readBy(role string) string {
	s.toolsMu.Lock()
	defer s.toolsMu.Unlock()
	return s.read[role]
}

// script replaces the calls of each role given.
func (s *loopScript) script(calls map[string][][2]string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for role, c := range calls {
		s.calls[role] = c
	}
}

// loopOptions are the options of a session over model whose dax-a2a is
// watched by w.
func loopOptions(model openresponses.Streamer, store agentsession.Store, dir, userDir string, depth int, w *daxa2a.Watch) agent.Options {
	o := peerOptions(model, store, dir, userDir)
	o.MaxSubagentDepth = &depth
	o.Policy.User.Allow = append(o.Policy.User.Allow, "task_cancel")
	o.Extensions = []extension.Extension{coding.New(0), daxa2a.New(daxa2a.Options{Subagent: scriptedSub}.Watching(w)), tasks.New()}
	return o
}

// createReading is a peer_create giving the peer read and the peer
// tools.
func createReading(name, role string) string {
	return fmt.Sprintf(`{"name":%q,"description":"d","instructions":"You are ROLE-%s.","tools":["read","peer_create","peer_send","peers"]}`, name, role)
}

// readers are the calls of a session in which ay, holding read and the
// peer tools, creates bee with the default tools and cee with read, and
// sends each a message; each of the two then tries to send to the other.
func readers() map[string][][2]string {
	return map[string][][2]string{
		"main": {{daxa2a.CreateTool, createReading("ay", "A")}, {daxa2a.SendTool, sendTo("ay", "go")}},
		"A": {
			{daxa2a.CreateTool, createPlain("bee", "B")},
			{daxa2a.CreateTool, `{"name":"cee","description":"d","instructions":"You are ROLE-C.","tools":["read"]}`},
			{daxa2a.SendTool, sendTo("bee", "go")},
			{daxa2a.SendTool, sendTo("cee", "go")},
		},
		"B": {{daxa2a.SendTool, sendTo("cee", "over")}},
		"C": {{daxa2a.SendTool, sendTo("bee", "over")}},
	}
}

// again is the second round: ay is sent to, and sends to bee and cee.
func again() map[string][][2]string {
	return map[string][][2]string{
		"main": {{daxa2a.SendTool, sendTo("ay", "again")}},
		"A":    {{daxa2a.SendTool, sendTo("bee", "again")}, {daxa2a.SendTool, sendTo("cee", "again")}},
		"B":    {{daxa2a.SendTool, sendTo("cee", "over")}},
		"C":    {{daxa2a.SendTool, sendTo("bee", "over")}},
	}
}

// onlyReads checks what bee and cee were offered: read, nothing that writes,
// runs or creates peers, as before, and a peer_send that reaches their sender
// alone.
func onlyReads(t *testing.T, s *loopScript, before map[string][]string) {
	t.Helper()
	for _, role := range []string{"B", "C"} {
		got := s.toolsOf(role)
		if !slices.Contains(got, "read") {
			t.Errorf("%s is offered %v, want read", role, got)
		}
		if told := s.readBy(role); !strings.Contains(told, "you may send to the peer sender alone") {
			t.Errorf("%s sending to a peer was told %q, want it refused", role, told)
		}
		for _, name := range []string{"write", "edit", "bash", daxa2a.CreateTool, daxa2a.ListTool} {
			if slices.Contains(got, name) {
				t.Errorf("%s is offered %s, which its creator does not hand it: %v", role, name, got)
			}
		}
		if before != nil && !slices.Equal(got, before[role]) {
			t.Errorf("%s is offered %v, before it was %v", role, got, before[role])
		}
	}
}

func TestANestedPeerBuiltAgainAfterAResumeIsGivenWhatItsCreatorHolds(t *testing.T) {
	store := agentsession.NewMemoryStore()
	dir, userDir := t.TempDir(), t.TempDir()
	first := loopScripted(readers())
	one, err := agent.New(t.Context(), loopOptions(first, store, dir, userDir, 3, new(daxa2a.Watch)))
	if err != nil {
		t.Fatal(err)
	}
	driveMain(t, one, "go")
	onlyReads(t, first, nil)
	before := map[string][]string{"B": first.toolsOf("B"), "C": first.toolsOf("C")}
	id := one.ID()
	if err := one.Close(); err != nil {
		t.Fatal(err)
	}

	second := loopScripted(again())
	two, err := agent.Resume(t.Context(), loopOptions(second, store, dir, userDir, 3, new(daxa2a.Watch)), id)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { two.Close() })
	driveMain(t, two, "go on")
	onlyReads(t, second, before)
}

var startedTask = regexp.MustCompile(`is running as task (\S+)\.`)

func TestANestedPeerBuiltAgainAfterACancelIsGivenWhatItsCreatorHolds(t *testing.T) {
	model := loopScripted(readers())
	w := new(daxa2a.Watch)
	sess, err := agent.New(t.Context(), loopOptions(model, agentsession.NewMemoryStore(), t.TempDir(), t.TempDir(), 3, w))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { sess.Close() })
	driveMain(t, sess, "go")
	onlyReads(t, model, nil)
	before := map[string][]string{"B": model.toolsOf("B"), "C": model.toolsOf("C")}
	cancelTaskOf(t, sess, model, w, "ay")

	model.script(again())
	driveMain(t, sess, "again")
	onlyReads(t, model, before)
}

// cancelTaskOf sends the peer name a message that it
// does not answer, cancels its task, and waits for the loop of the
// conversation to have ended.
func cancelTaskOf(t *testing.T, sess *agent.Session, model *loopScript, w *daxa2a.Watch, name string) {
	t.Helper()
	model.script(map[string][][2]string{"main": {{daxa2a.SendTool, fmt.Sprintf(`{"peer":%q,"input":"hang"}`, name)}}})
	out := startMain(t, sess, "start it")
	m := startedTask.FindStringSubmatch(strings.Join(out, "\n"))
	if m == nil {
		t.Fatalf("no task started: %q", out)
	}
	model.script(map[string][][2]string{"main": {{"task_cancel", `{"id":"` + m[1] + `"}`}}})
	driveMain(t, sess, "cancel it")
	key := daxa2a.SpawnIDGen(name, 0, "main")
	for end := time.Now().Add(10 * time.Second); slices.Contains(w.Loops(), key); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("the loop %s did not end: %v", key, w.Loops())
		}
	}
}

// A definition on the record that names a tool its creator does not hold
// is refused when the peer is built, and the conversation is kept.
func TestANestedPeersDefinitionNamingWhatItsCreatorDoesNotHoldIsRefused(t *testing.T) {
	store := agentsession.NewMemoryStore()
	dir, userDir := t.TempDir(), t.TempDir()
	one, err := agent.New(t.Context(), loopOptions(loopScripted(readers()), store, dir, userDir, 3, new(daxa2a.Watch)))
	if err != nil {
		t.Fatal(err)
	}
	driveMain(t, one, "go")
	id := one.ID()
	if err := one.Close(); err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	aID := agentsession.SpawnedSessionID(id, daxa2a.SpawnIDGen("ay", 0, "main"))
	data, err := json.Marshal(daxa2a.Definition{Name: "bee", Description: "d", Instructions: "You are ROLE-B.", Tools: []string{"bash"}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Append(ctx, aID, &agentsession.CustomEntry{NS: daxa2a.PeerNS, Data: data}); err != nil {
		t.Fatal(err)
	}

	second := loopScripted(map[string][][2]string{
		"main": {{daxa2a.SendTool, sendTo("ay", "again")}},
		"A":    {{daxa2a.SendTool, sendTo("bee", "again")}},
	})
	two, err := agent.Resume(ctx, loopOptions(second, store, dir, userDir, 3, new(daxa2a.Watch)), id)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { two.Close() })
	out := driveMain(t, two, "go on")
	got := strings.Join(out, "\n")
	for _, want := range []string{"bash is not one of your tools", "conversations are kept"} {
		if !strings.Contains(got, want) {
			t.Errorf("sending to bee gave %q, want %q", got, want)
		}
	}
	if tools := second.toolsOf("B"); tools != nil {
		t.Errorf("bee ran, offered %v", tools)
	}
}

// A level past max_subagent_depth is refused after a resume as before it.
func TestANestedPeerBuiltAgainIsAtTheLevelItWas(t *testing.T) {
	const refused = "sub-agents nest at most 1 deep"
	store := agentsession.NewMemoryStore()
	dir, userDir := t.TempDir(), t.TempDir()
	calls := map[string][][2]string{
		"main": {{daxa2a.CreateTool, create("ay", "A")}, {daxa2a.SendTool, sendTo("ay", "go")}},
		"A":    {{daxa2a.CreateTool, create("dee", "D")}, {daxa2a.SendTool, sendTo("dee", "go")}},
		"D":    {{daxa2a.CreateTool, create("eee", "E")}},
	}
	one, err := agent.New(t.Context(), loopOptions(loopScripted(calls), store, dir, userDir, 1, new(daxa2a.Watch)))
	if err != nil {
		t.Fatal(err)
	}
	out := driveMain(t, one, "go")
	if got := strings.Join(out, "\n"); !strings.Contains(got, refused) {
		t.Fatalf("before the resume: %q, want %q", got, refused)
	}
	id := one.ID()
	if err := one.Close(); err != nil {
		t.Fatal(err)
	}

	second := loopScripted(map[string][][2]string{
		"main": {{daxa2a.SendTool, sendTo("ay", "again")}},
		"A":    {{daxa2a.SendTool, sendTo("dee", "again")}},
		"D":    {{daxa2a.CreateTool, create("eff", "E")}},
	})
	two, err := agent.Resume(t.Context(), loopOptions(second, store, dir, userDir, 1, new(daxa2a.Watch)), id)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { two.Close() })
	out = driveMain(t, two, "go on")
	if got := strings.Join(out, "\n"); !strings.Contains(got, refused) {
		t.Errorf("after the resume: %q, want %q", got, refused)
	}
}

// The context of the call that sent to a conversation is kept while the
// conversation can still run, and no longer.
func TestACallsContextIsKeptOnlyWhileItsConversationMayRun(t *testing.T) {
	model := loopScripted(map[string][][2]string{
		"main": {{daxa2a.CreateTool, create("ay", "A")}, {daxa2a.SendTool, sendTo("ay", "go")}},
		"A":    {{daxa2a.CreateTool, create("bee", "B")}, {daxa2a.SendTool, sendTo("bee", "go")}},
	})
	w := new(daxa2a.Watch)
	sess, err := agent.New(t.Context(), loopOptions(model, agentsession.NewMemoryStore(), t.TempDir(), t.TempDir(), 3, w))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { sess.Close() })
	atRest := func(when string) {
		t.Helper()
		for end := time.Now().Add(10 * time.Second); w.Origins() > 0; time.Sleep(10 * time.Millisecond) {
			if time.Now().After(end) {
				t.Fatalf("%s: %d calls' contexts are kept, want none", when, w.Origins())
			}
		}
	}
	driveMain(t, sess, "go")
	atRest("after the messages were answered")

	model.script(map[string][][2]string{"main": {{daxa2a.SendTool, `{"peer":"ay","input":"hang"}`}}})
	out := startMain(t, sess, "start it")
	m := startedTask.FindStringSubmatch(strings.Join(out, "\n"))
	if m == nil {
		t.Fatalf("no task started: %q", out)
	}
	if n := w.Origins(); n != 1 {
		t.Errorf("%d calls' contexts are kept while a message runs, want one", n)
	}
	model.script(map[string][][2]string{"main": {{"task_cancel", `{"id":"` + m[1] + `"}`}}})
	driveMain(t, sess, "cancel it")
	atRest("after the message was cancelled")
}
