package agents_test

// PROTOTYPE (peer-proto, step five, part C): what the main agent's model
// sees of a task call on each engine, side by side: the same scripted
// scenarios with DAX_TASK_ENGINE unset ("old") and set to peer
// ("engine"), logged verbatim. Only the tool as offered is asserted
// equal; the rest is the finding.

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ChristopherDavenport/agentsession"
	"github.com/ChristopherDavenport/agentsession/cas"
	"github.com/ChristopherDavenport/openresponses"

	"github.com/ChristopherDavenport/dax/agent"
	"github.com/ChristopherDavenport/dax/ext/agents"
	"github.com/ChristopherDavenport/dax/ext/tasks"
	"github.com/ChristopherDavenport/dax/policy"
)

// spy keeps what the child's last request read: its call outputs and
// user messages, and its tools.
type spy struct {
	*bgModels
	smu   sync.Mutex
	child []string
	tools string
}

func (p *spy) CreateStream(ctx context.Context, req openresponses.Request, sink openresponses.EventSink) error {
	if strings.Contains(req.Instructions, "You are a sub-agent of dax") {
		var out []string
		for _, it := range req.Input {
			switch v := it.(type) {
			case *openresponses.FunctionCallOutput:
				out = append(out, "output: "+cut(v.Output.Text, 500))
			case *openresponses.Message:
				if v.Role == openresponses.RoleUser {
					out = append(out, "message: "+cut(v.Text(), 400))
				}
			}
		}
		p.smu.Lock()
		p.child, p.tools = out, requestTools(req)
		p.smu.Unlock()
	}
	return p.bgModels.CreateStream(ctx, req, sink)
}

func (p *spy) read() []string {
	p.smu.Lock()
	defer p.smu.Unlock()
	return p.child
}

func cut(s string, n int) string {
	if len(s) > n {
		return s[:n] + "…"
	}
	return s
}

// parentRead is what the parent's last request holds after its prompt:
// call outputs and user messages, in order.
func parentRead(m *bgModels) []string {
	req, ok := m.lastParent()
	if !ok {
		return nil
	}
	var out []string
	for i, it := range req.Input {
		switch v := it.(type) {
		case *openresponses.FunctionCallOutput:
			out = append(out, "output: "+cut(v.Output.Text, 700))
		case *openresponses.Message:
			if v.Role == openresponses.RoleUser && i > 0 {
				out = append(out, "message: "+cut(v.Text(), 700))
			}
		}
	}
	return out
}

// settle waits, at most d, for the parent to have made more than n
// requests and the session to be idle, and then a little longer.
func settle(m *bgModels, s *agent.Session, n int, d time.Duration) {
	deadline := time.Now().Add(d)
	for time.Now().Before(deadline) {
		m.mu.Lock()
		got := len(m.parentReqs)
		m.mu.Unlock()
		if got > n && idle(s) {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	time.Sleep(200 * time.Millisecond)
}

func record(t *testing.T, side, root, id string) {
	t.Helper()
	st, err := cas.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()
	open := func(id string) (*agentsession.Session, error) { return st.Read(ctx, id) }
	main, err := open(id)
	if err != nil {
		t.Fatal(err)
	}
	verify := func(name string, s *agentsession.Session) {
		var found []string
		for _, e := range s.Entries() {
			if r, ok := e.(*agentsession.ResponseEntry); ok {
				if err := s.Verify(r.Base().ID); err != nil {
					found = append(found, "response: "+err.Error())
				}
			}
		}
		for _, leaf := range s.Leaves() {
			if err := s.VerifyRecords(leaf); err != nil {
				found = append(found, "records: "+err.Error())
			}
		}
		if err := s.VerifyLinks(open); err != nil {
			found = append(found, "links: "+err.Error())
		}
		t.Logf("%s: (e) verifier %s: %d findings %s", side, name, len(found), cut(strings.Join(found, " | "), 400))
	}
	var children []string
	for _, e := range main.Entries() {
		switch v := e.(type) {
		case *agentsession.LinkEntry:
			t.Logf("%s: (e) main link: rel=%q session=%q call_id=%q spawn_id=%q task=%q context=%q", side, v.Rel, cut(v.Session, 24), v.CallID, v.SpawnID, v.Task, v.Context)
			child := v.Session
			if child == "" && v.SpawnID != "" {
				child = agentsession.SpawnedSessionID(id, v.SpawnID)
			}
			if child != "" {
				children = append(children, child)
			}
		case *agentsession.CustomEntry:
			t.Logf("%s: (e) main custom: ns=%q call_id=%q data=%s", side, v.NS, v.CallID, cut(string(v.Data), 160))
		}
	}
	verify("main", main)
	seen := map[string]bool{}
	for _, c := range children {
		if seen[c] {
			continue
		}
		seen[c] = true
		child, err := open(c)
		if err != nil {
			t.Logf("%s: (e) child %s: %v", side, cut(c, 24), err)
			continue
		}
		h := child.Header()
		t.Logf("%s: (e) child header: parent_session==main:%v spawned_by=%q entries=%d", side, h.ParentSession == id, h.SpawnedBy, len(child.Entries()))
		verify("child", child)
	}
}

func TestTheMainAgentSeesATaskOnEitherEngine(t *testing.T) {
	type offered struct{ desc, schema string }
	tools := map[string]offered{}
	allow := &policy.Settings{Builtin: true, Fallback: "allow"}
	ask := &policy.Settings{Builtin: true, Fallback: "ask"}
	for _, side := range []string{"old", "engine"} {
		t.Run(side, func(t *testing.T) {
			if side == "engine" {
				t.Setenv(agents.EngineEnv, "peer")
			} else {
				t.Setenv(agents.EngineEnv, "")
			}
			var last *spy
			run := func(pol *policy.Settings, parent, child [][2]string, answer string, wait time.Duration) (*bgModels, agent.Options, *agent.Session) {
				m := &bgModels{parentCalls: parent, childCalls: child, childAnswer: answer}
				last = &spy{bgModels: m}
				o := options(t, last, &agents.Options{Model: "flash"})
				o.Extensions = append(o.Extensions, tasks.New())
				o.Policy = pol
				s, err := agent.New(context.Background(), o)
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { s.Close() })
				if _, err := prompt(context.Background(), s, "go", nil); err != nil {
					t.Logf("%s: the run's error: %v", side, err)
				}
				if wait > 0 {
					settle(m, s, 2, wait)
				}
				return m, o, s
			}
			// (a) and (b): a child that answers.
			m, o, s := run(allow, [][2]string{{"task", `{"input":"do X"}`}}, nil, "done: X", 0)
			m.mu.Lock()
			for _, tl := range m.parentReqs[0].Tools {
				if f, ok := tl.(*openresponses.FunctionTool); ok && f.Name == "task" {
					params, _ := json.Marshal(f.Parameters)
					tools[side] = offered{f.Description, string(params)}
				}
			}
			m.mu.Unlock()
			t.Logf("%s: (a) task as offered: description %d bytes, schema %d bytes; request tools %s", side, len(tools[side].desc), len(tools[side].schema), requestTools(m.parentReqs[0]))
			t.Logf("%s: (b) %q", side, parentRead(m))
			record(t, side, o.Root, s.Kit.SessionID())

			// (c): a child that starts a background command and ends its turn.
			m, _, s = run(allow, [][2]string{{"task", `{"input":"start it"}`}},
				[][2]string{{"background", `{"action":"start","command":"sleep 3; echo late"}`}}, "started it", 7*time.Second)
			for i, line := range parentRead(m) {
				t.Logf("%s: (c) %d %s", side, i, line)
			}
			t.Logf("%s: (c) the child's tools %s; its last request read %q", side, last.tools, last.read())

			// (d): background: true.
			m, _, _ = run(allow, [][2]string{{"task", `{"input":"do X","background":true}`}}, nil, "done: X", 5*time.Second)
			for i, line := range parentRead(m) {
				t.Logf("%s: (d) %d %s", side, i, line)
			}

			// (f): a call the policy asks about, with nobody to ask.
			m, _, _ = run(ask, [][2]string{{"task", `{"input":"write hello.txt"}`}},
				[][2]string{{"write", `{"path":"hello.txt","content":"hi\n"}`}}, "written", 0)
			t.Logf("%s: (f) nobody to ask: %q", side, parentRead(m))
			t.Logf("%s: (f) the child's last request read %q", side, last.read())

			// (g): the same in the background.
			m, _, _ = run(ask, [][2]string{{"task", `{"input":"write hello.txt","background":true}`}},
				[][2]string{{"write", `{"path":"hello.txt","content":"hi\n"}`}}, "written", 5*time.Second)
			for i, line := range parentRead(m) {
				t.Logf("%s: (g) background, nobody to ask: %d %s", side, i, line)
			}
		})
	}
	if old, engine := tools["old"], tools["engine"]; old != engine {
		t.Errorf("the task tool as offered differs:\nold:    %s\n        %s\nengine: %s\n        %s", old.desc, old.schema, engine.desc, engine.schema)
	} else {
		fmt.Printf("    (a) the task tool as offered is byte-identical on both engines: description %d bytes, schema %d bytes\n", len(old.desc), len(old.schema))
	}
}
