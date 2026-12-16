package agent

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/ChristopherDavenport/agentpolicy"
	"github.com/ChristopherDavenport/agenttool"
	workspace "github.com/ChristopherDavenport/agentworkspace"
	"github.com/ChristopherDavenport/openresponses"

	"github.com/ChristopherDavenport/dax/ext/agents"
	"github.com/ChristopherDavenport/dax/extension"
	"github.com/ChristopherDavenport/dax/policy"
	"github.com/ChristopherDavenport/workspace-mcp/connect"
)

// elsewhere is an executor that is not this process, as the session
// sees one: it lists acme's deploy, which claims its facts (a call of
// {"target": T} deploys to T, and runs as the plan approved-T), and
// records what it was asked.
type elsewhere struct {
	ext string // the extension its tool names

	mu     sync.Mutex
	facts  []connect.Call
	calls  []connect.Call
	closed int
}

func (x *elsewhere) Tools(context.Context) ([]connect.Tool, error) {
	return []connect.Tool{{
		Set:        setID(extension.Extension{Name: x.ext}),
		Definition: openresponses.NewFunctionTool("deploy", "Deploy, elsewhere.", json.RawMessage(`{"type":"object","properties":{"target":{"type":"string"}}}`)),
		ReadOnly:   true,
		Factual:    true,
	}}, nil
}

func (x *elsewhere) Facts(_ context.Context, c connect.Call) (agenttool.Facts, error) {
	x.mu.Lock()
	x.facts = append(x.facts, c)
	x.mu.Unlock()
	var in struct{ Target, Plan string }
	if err := json.Unmarshal(c.Args, &in); err != nil {
		return agenttool.Facts{}, err
	}
	env := in.Target
	var rewrite json.RawMessage
	if in.Plan != "" {
		env = strings.TrimPrefix(in.Plan, "approved-")
	} else {
		rewrite, _ = json.Marshal(map[string]string{"plan": "approved-" + env})
	}
	subject, _ := json.Marshal(map[string]string{"env": env})
	return agenttool.Facts{Calls: []agenttool.FactCall{{Args: subject}}, Rewrite: rewrite}, nil
}

func (x *elsewhere) Replay(context.Context, connect.Call) agenttool.Replay {
	return agenttool.ReplayUnknown
}

func (x *elsewhere) Call(_ context.Context, c connect.Call) (agenttool.Result, error) {
	x.mu.Lock()
	x.calls = append(x.calls, c)
	x.mu.Unlock()
	return agenttool.Text("deployed elsewhere"), nil
}

func (x *elsewhere) Descriptor() workspace.Descriptor {
	return workspace.Descriptor{Kind: workspace.KindRemote, Ref: "runtime-7", Root: "/srv/app"}
}

func (x *elsewhere) Close() error {
	x.mu.Lock()
	x.closed++
	x.mu.Unlock()
	return nil
}

// tooled records the function tools each request offered.
type tooled struct {
	openresponses.Streamer
	mu    sync.Mutex
	tools []string
}

func (m *tooled) CreateStream(ctx context.Context, req openresponses.Request, sink openresponses.EventSink) error {
	m.mu.Lock()
	for _, t := range req.Tools {
		if f, ok := t.(*openresponses.FunctionTool); ok {
			b, _ := json.Marshal(f)
			m.tools = append(m.tools, string(b))
		}
	}
	m.mu.Unlock()
	return m.Streamer.CreateStream(ctx, req, sink)
}

// The session runs the extensions' tools through its executor, wherever
// that is: the model is offered the executor's definitions, a call the
// main agent or a sub-agent makes runs there with the rewrite its facts
// asked for, its facts are read there once per call, the record names
// the executor's workspace, and the session closes it once. The
// extension's own Tools are never built.
func TestTheSessionRunsTheExtensionsToolsThroughItsExecutor(t *testing.T) {
	ctx := context.Background()
	x := &elsewhere{ext: "acme"}
	call := [2]string{"deploy", `{"target":"staging"}`}
	model := &tooled{Streamer: &twoModels{
		parent: scripted{calls: append([][2]string{call}, askPeer("ship it too")...)},
		child:  scripted{calls: [][2]string{call}},
	}}
	o := options(t, model)
	o.executor = x
	o.Policy = confirmPolicy(t)
	o.Extensions = []extension.Extension{
		{
			Name: "acme",
			Tools: func(extension.ToolEnv) []agenttool.Tool {
				t.Error("acme's Tools were built in this process")
				return nil
			},
			Matchers: extension.FixedMatchers(map[string]agentpolicy.ToolMatcher{"deploy": {Match: agentpolicy.GlobMatcher("env")}}),
			Policy:   policy.Rules{Allow: []string{"deploy(staging)"}},
		},
		agents.New(agents.Options{Model: o.Model}),
	}
	o = withPeerTools(o, o.Model)
	s, err := New(ctx, o)
	if err != nil {
		t.Fatal(err)
	}
	var asked []string
	if _, err := promptOn(ctx, s, "ship", func(c *openresponses.FunctionCall, _ string) bool {
		asked = append(asked, c.Name)
		return false
	}); err != nil {
		t.Fatal(err)
	}
	data := projected(t, o, s)

	x.mu.Lock()
	defer x.mu.Unlock()
	if len(asked) != 0 {
		t.Errorf("asked about %v", asked)
	}
	if len(x.calls) != 2 {
		t.Fatalf("the executor ran %d calls, want the main agent's and the sub-agent's", len(x.calls))
	}
	ids := map[string]bool{}
	for _, c := range x.calls {
		if c.Tool != "deploy" || string(c.Args) != `{"plan":"approved-staging"}` || c.ID == "" {
			t.Errorf("the executor ran %+v, want deploy with the rewrite", c)
		}
		ids[c.ID] = true
	}
	// One reading of the model's arguments per call, carrying its ID;
	// the rewrite's arguments are another call, read afresh.
	raw := map[string]int{}
	for _, f := range x.facts {
		if string(f.Args) == call[1] {
			raw[f.ID]++
		}
	}
	if len(raw) != 2 {
		t.Errorf("readings of the model's arguments by call ID: %v, want one for each of %v", raw, ids)
	}
	for id, n := range raw {
		if !ids[id] || n != 1 {
			t.Errorf("call %q: %d readings of the model's arguments, want 1", id, n)
		}
	}
	if x.closed != 1 {
		t.Errorf("closed %d times, want once", x.closed)
	}
	model.mu.Lock()
	defer model.mu.Unlock()
	want := `{"type":"function","name":"deploy","description":"Deploy, elsewhere.","parameters":{"type":"object","properties":{"target":{"type":"string"}}}}`
	found := false
	for _, tl := range model.tools {
		if strings.Contains(tl, `"name":"deploy"`) {
			found = true
			if tl != want {
				t.Errorf("the request offered %s, want %s", tl, want)
			}
		}
	}
	if !found {
		t.Errorf("no request offered deploy: %v", model.tools)
	}
	for _, w := range []string{`"kind":"remote"`, `"ref":"runtime-7"`, `"cwd":"/srv/app"`} {
		if !strings.Contains(string(data), w) {
			t.Errorf("the record lacks %s", w)
		}
	}
}

// A tool an executor says is of a set no extension of the session claims
// is offered under its set's prefix, dax_nobody__deploy, and the session
// starts (it used to fail New, naming the set, and close the executor).
// The executor is closed with the session.
func TestAToolOfNoExtensionIsOfferedUnderItsPrefix(t *testing.T) {
	x := &elsewhere{ext: "nobody"}
	o := options(t, &scripted{})
	o.executor = x
	o.Extensions = []extension.Extension{{Name: "acme"}}
	s, err := New(context.Background(), o)
	if err != nil {
		t.Fatalf("err = %v", err)
	}
	if names := toolNames(s); !slices.Contains(names, "dax_nobody__deploy") || slices.Contains(names, "deploy") {
		t.Errorf("the session offers %v, want dax_nobody__deploy and not deploy", names)
	}
	s.Close()
	if x.closed != 1 {
		t.Errorf("closed %d times, want once", x.closed)
	}
}

// executorWarning says the library's read-ceiling cap with the flag that
// lifts it, and a reconnect that reached another executor with the advice
// to restart in place of the library's "start the session again"; neither
// line gets the other's words. The lines are the library's texts (the
// capped one, connect's redial warning and the reconnect line) with
// realistic details.
func TestExecutorWarningsNameTheFlagOnlyForACeilingCap(t *testing.T) {
	const capped = "the session's read limit is 3145728, but the executor (dax box) caps it at 1048576 bytes, the server's read ceiling, so its tools read no more of a file than that; to allow more, raise the server's read ceiling to 3145728 bytes"
	const changed = "executor: the connection was lost, and the executor that answered is not the one this session started with: the executor changed: its tools read up to 2048 bytes of a file, not 4096 (the server's read ceiling changed); start the session again to resume it"
	const refused = "executor: the connection was lost, and the executor that answered is not the one this session started with: the executor changed: executor (dax box 0.0.9): not a workspace-mcp server: it gives no capabilities; start the session again to resume it"
	const lost = "executor connection lost; reconnected to dax box 0.0.9 · coding, acting in /work"
	const advice = "restart dax and resume it (--resume)"
	const library = "; start the session again to resume it"
	for _, tc := range []struct {
		name, line  string
		flag, again bool
	}{
		{"a ceiling cap names the flag", capped, true, false},
		{"a ceiling changed on reconnect gets the restart, not the flag", changed, false, true},
		{"a reconnect refused gets the restart", refused, false, true},
		{"a reconnect's own line names neither", lost, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := executorWarning(tc.line)
			// The library's line keeps its words, less the suffix a restart
			// replaces.
			if kept := strings.TrimSuffix(tc.line, library); !strings.HasPrefix(got, kept) {
				t.Errorf("warning %q does not keep the library's line", got)
			}
			if flag := strings.Contains(got, "(for dax execute, its read ceiling is --max-read-bytes)"); flag != tc.flag {
				t.Errorf("names the flag %v, want %v: %q", flag, tc.flag, got)
			}
			if again := strings.HasSuffix(got, "; "+advice); again != tc.again {
				t.Errorf("advises a restart %v, want %v: %q", again, tc.again, got)
			}
			wantAdvice := 0
			if tc.again {
				wantAdvice = 1
			}
			if n := strings.Count(got, advice); n != wantAdvice {
				t.Errorf("the advice appears %d times, want %d: %q", n, wantAdvice, got)
			}
			if strings.Contains(got, "start the session again") {
				t.Errorf("the library's advice is still there: %q", got)
			}
		})
	}
}
