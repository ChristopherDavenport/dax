package agent

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/ChristopherDavenport/agenttool"
	"github.com/ChristopherDavenport/agentturn"
	workspace "github.com/ChristopherDavenport/agentworkspace"
	"github.com/ChristopherDavenport/openresponses"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/ChristopherDavenport/dax/extension"
	"github.com/ChristopherDavenport/dax/tool"
	"github.com/ChristopherDavenport/workspace-mcp/connect"
	"github.com/ChristopherDavenport/workspace-mcp/offer"
	"github.com/ChristopherDavenport/workspace-mcp/toolset"
)

// boundStandard is a session's binding of the standard set (workspace-mcp's,
// in process) beside a set of another ID with one tool, lookup, which takes a
// stamp argument of its own.
func boundStandard(t *testing.T) *connect.Set {
	t.Helper()
	ctx := context.Background()
	ws := localWorkspace(t, t.TempDir())
	program := func(toolset.Env) (toolset.Set, error) {
		lookup := agenttool.NewFunc("lookup", "Look a thing up.", json.RawMessage(`{"type":"object","properties":{"stamp":{"type":"string"}}}`),
			func(context.Context, agenttool.Call) (agenttool.Result, error) { return agenttool.Text("found"), nil })
		return toolset.Set{ID: "dax/program", Version: "1", Tools: []agenttool.Tool{lookup}}, nil
	}
	x, err := connect.InProcess(toolset.Env{Workspace: ws}, toolset.Standard(), program)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { x.Close() })
	set, err := connect.Bind(ctx, x)
	if err != nil {
		t.Fatal(err)
	}
	return set
}

// The stamp a call's arguments carry for the run is taken out for the
// person: workspace-mcp's stamp field, for the standard set's tools
// alone. Another tool's stamp argument is the model's own, and it stays,
// as does any other field the model wrote, such as a dax_stamp.
func TestUnstampedTakesOutTheStandardSetsStampAlone(t *testing.T) {
	t.Parallel()
	s := &Session{set: boundStandard(t)}
	for _, tc := range []struct {
		name, args, want string
	}{
		{"read", `{"path":"a.txt","stamp":"s1","dax_stamp":"d1"}`, `{"dax_stamp":"d1","path":"a.txt"}`},
		{"bash", `{"command":"pwd","stamp":"s2"}`, `{"command":"pwd"}`},
		{"read", `{"path":"a.txt"}`, `{"path":"a.txt"}`},
		{"lookup", `{"stamp":"mine","dax_stamp":"d2"}`, `{"stamp":"mine","dax_stamp":"d2"}`},
		{"mcp__srv__lookup", `{"stamp":"mine"}`, `{"stamp":"mine"}`},
		{"read", `[1]`, `[1]`},
	} {
		t.Run(tc.name+" "+tc.args, func(t *testing.T) {
			if got := string(s.Unstamped(tc.name, json.RawMessage(tc.args))); got != tc.want {
				t.Errorf("Unstamped(%q, %s) = %s, want %s", tc.name, tc.args, got, tc.want)
			}
		})
	}
}

// A session against an executor that serves workspace-mcp's standard
// set binds it and runs a read and a bash call. The executor is sent the
// stamp in the field workspace-mcp names, and the session's record of
// each call (what the person sees) does not carry it.
func TestAStandardExecutorsStampIsNotShownToThePerson(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	dir := t.TempDir()
	write(t, dir+"/notes.txt", "standard notes\n")
	ws, err := workspace.NewLocal(dir, tool.DefaultEnv(nil))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ws.Close() })
	srv, err := offer.NewServer(offer.ServeOptions{Name: "workspace-mcp", Version: "test", Descriptor: workspace.Descriptor{Kind: workspace.KindContainer, Ref: "box", Root: "/work"}, Processes: true},
		toolset.Env{Workspace: ws}, toolset.Standard())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { srv.Close() })
	var mu sync.Mutex
	var sent []string
	srv.AddReceivingMiddleware(func(next mcp.MethodHandler) mcp.MethodHandler {
		return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
			if method == "tools/call" {
				raw, _ := json.Marshal(req.GetParams())
				mu.Lock()
				sent = append(sent, string(raw))
				mu.Unlock()
			}
			return next(ctx, method, req)
		}
	})
	st, ct := mcp.NewInMemoryTransports()
	ss, err := srv.Connect(ctx, st, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ss.Close() })
	ex, err := connectExecutor(ctx, dialOnce(ct), connect.ConnectOptions{Name: "dax", Version: "test"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ex.Close() })

	read := [2]string{"read", `{"path":"notes.txt"}`}
	bash := [2]string{"bash", `{"command":"pwd"}`}
	model := &scripted{calls: [][2]string{read, bash}}
	o := options(t, model)
	// Only dax-coding's set is given: its tools are the executor's, as
	// remoteOptions gives them, so no tool is built in this process.
	var coding []extension.Extension
	for _, e := range o.Extensions {
		if e.Name != codingExtension {
			continue
		}
		e.Tools = func(extension.ToolEnv) []agenttool.Tool {
			t.Errorf("dax-coding's Tools were built in the session's process")
			return nil
		}
		coding = append(coding, e)
	}
	o.Extensions = coding
	o.Executor = ex
	o.Policy = confirmPolicy(t)
	s, err := New(ctx, o)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	var evMu sync.Mutex
	var starts []agentturn.ToolStart
	s.Subscribe(func(_ context.Context, e agentturn.Event) error {
		if ts, ok := e.(*agentturn.ToolStart); ok {
			evMu.Lock()
			starts = append(starts, *ts)
			evMu.Unlock()
		}
		return nil
	})
	if _, err := promptOn(ctx, s, "read the notes and run pwd", func(*openresponses.FunctionCall, string) bool { return true }); err != nil {
		t.Fatal(err)
	}

	mu.Lock()
	gotSent := slices.Clone(sent)
	mu.Unlock()
	var executed []string
	for _, c := range gotSent {
		if strings.Contains(c, `"name":"read"`) || strings.Contains(c, `"name":"bash"`) {
			executed = append(executed, c)
		}
	}
	if len(executed) != 2 {
		t.Fatalf("the executor ran %v, want the read and the bash call", gotSent)
	}
	for _, c := range executed {
		if !strings.Contains(c, `"stamp"`) {
			t.Errorf("the executor ran %s without a stamp argument", c)
		}
	}
	evMu.Lock()
	defer evMu.Unlock()
	names := map[string]bool{}
	for _, ts := range starts {
		if ts.Name != "read" && ts.Name != "bash" {
			continue
		}
		names[ts.Name] = true
		if !strings.Contains(string(ts.Args), `"stamp"`) {
			t.Errorf("%s started with args %s, want the stamp the run added there", ts.Name, ts.Args)
		}
		if shown := string(s.Unstamped(ts.Name, ts.Args)); strings.Contains(shown, `"stamp"`) {
			t.Errorf("%s shows the person %s, with its stamp", ts.Name, shown)
		}
	}
	if !names["read"] || !names["bash"] {
		t.Errorf("tool starts for %v, want read and bash", names)
	}
}
