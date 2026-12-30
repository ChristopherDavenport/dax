package memory_test

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/ChristopherDavenport/agentkit"
	"github.com/ChristopherDavenport/agentmemory"
	"github.com/ChristopherDavenport/agentmemory/filestore"
	workspace "github.com/ChristopherDavenport/agentworkspace"
	"github.com/ChristopherDavenport/openresponses"

	"github.com/ChristopherDavenport/dax/agent"
	"github.com/ChristopherDavenport/dax/ext/memory"
	"github.com/ChristopherDavenport/dax/extension"
	"github.com/ChristopherDavenport/dax/policy"
)

// scripted makes the calls in order, one per model call, then answers.
type scripted struct{ calls [][2]string }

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
	if step < len(m.calls) {
		call, err := em.FunctionCall("", m.calls[step][0])
		if err != nil {
			return err
		}
		if err := call.Arguments(m.calls[step][1]); err != nil {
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

func mode(t *testing.T, path string) os.FileMode {
	t.Helper()
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	return fi.Mode().Perm()
}

// session is dax-memory over a store in a fresh user directory, under
// the policy's default of asking.
func session(t *testing.T, model openresponses.Streamer) (agent.Options, string) {
	t.Helper()
	base := t.TempDir()
	dir := filepath.Join(base, "user", "memory")
	o := agent.Options{
		Model: "scripted", Streamer: model,
		Dir: filepath.Join(base, "project"), UserDir: filepath.Join(base, "user"),
		Policy:     &policy.Settings{Builtin: true, Fallback: "ask"},
		Extensions: []extension.Extension{memory.New(dir)},
	}
	if err := os.MkdirAll(o.Dir, 0o755); err != nil {
		t.Fatal(err)
	}
	return o, dir
}

func TestTheExtension(t *testing.T) {
	e := memory.New("/m")
	want := []string{"memory_save", "memory_patch", "memory_forget", "memory_search", "memory_read", "memory_insert", "conversation_search"}
	if e.Name != "dax-memory" || !slices.Equal(e.Owns, want) || !slices.Equal(e.Policy.Allow, []string{"memory_search", "memory_read", "conversation_search"}) ||
		len(e.Policy.Ask)+len(e.Policy.Deny) != 0 || e.Tools != nil || e.Kit == nil {
		t.Errorf("extension %+v", e)
	}
}

// The memory tools are offered; a search runs unasked, and a save, a
// patch and a forget ask.
func TestASearchRunsUnaskedAndAChangeAsks(t *testing.T) {
	var approve func(*openresponses.FunctionCall, string) bool
	for _, tc := range []struct {
		tool, args string
		asked      bool
	}{
		{"memory_search", `{"query":"tabs"}`, false},
		{"memory_save", `{"scope":"user","name":"style","content":"Use tabs."}`, true},
		{"memory_patch", `{"scope":"user","name":"style","old_text":"tabs","new_text":"spaces"}`, true},
		{"memory_forget", `{"scope":"user","name":"style"}`, true},
		{"memory_insert", `{"scope":"user-archive","content":"Tabs since 2019."}`, true},
	} {
		t.Run(tc.tool, func(t *testing.T) {
			ctx := context.Background()
			o, _ := session(t, &scripted{calls: [][2]string{{tc.tool, tc.args}}})
			var asked []string
			approve = func(c *openresponses.FunctionCall, _ string) bool {
				asked = append(asked, c.Name)
				return false
			}
			s, err := agent.New(ctx, o)
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			var names []string
			for _, tl := range s.Tools() {
				names = append(names, tl.Name)
			}
			for _, n := range memory.New("").Owns {
				if !slices.Contains(names, n) {
					t.Errorf("tools %v lack %s", names, n)
				}
			}
			if _, err := prompt(ctx, s, "remember", approve); err != nil {
				t.Fatal(err)
			}
			if got := len(asked) == 1 && asked[0] == tc.tool; got != tc.asked || !tc.asked && len(asked) > 0 {
				t.Errorf("asked about %v, want asked=%v", asked, tc.asked)
			}
		})
	}
}

func TestTheStoreIsMadePrivate(t *testing.T) {
	for _, tc := range []struct {
		name   string
		before os.FileMode // 0: absent
		warn   string
	}{
		{"a fresh store is created private and quietly", 0, ""},
		{"a group-readable one is made private, with a warning", 0o750, " was readable by other users (mode 0750)"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			o, dir := session(t, &scripted{})
			if tc.before != 0 {
				if err := os.MkdirAll(dir, tc.before); err != nil {
					t.Fatal(err)
				}
				os.Chmod(dir, tc.before)
			}
			// The warning is held back with the session's own, for a
			// front that is about to take the screen.
			var warned strings.Builder
			restore := agent.CaptureWarnings(&warned)
			s, err := agent.New(context.Background(), o)
			restore()
			if err != nil {
				t.Fatal(err)
			}
			s.Close()
			if m := mode(t, dir); m != 0o700 {
				t.Errorf("%s is %04o, want 0700", dir, m)
			}
			if tc.warn == "" && warned.Len() != 0 || tc.warn != "" && !strings.Contains(warned.String(), dir+tc.warn) {
				t.Errorf("warned %q, want %q", warned.String(), tc.warn)
			}
		})
	}
}

func TestTheProjectScopeIsKebabAndPerDirectory(t *testing.T) {
	a, b := memory.ProjectScope("/home/u/My Project"), memory.ProjectScope("/srv/My Project")
	if a == b {
		t.Errorf("two directories share the scope %q", a)
	}
	for _, tc := range []struct{ dir, prefix string }{
		{"/home/u/My Project", "project-my-project-"},
		{"/x/Ünïcode_dir!!", "project-n-code-dir-"},
		{"/", "project-"},
	} {
		got := string(memory.ProjectScope(tc.dir))
		if !strings.HasPrefix(got, tc.prefix) || len(got) != len(tc.prefix)+8 {
			t.Errorf("ProjectScope(%q) = %q, want %q and 8 hex digits", tc.dir, got, tc.prefix)
		}
	}
}

// A project's scope on this machine is the one it had before the
// workspace decided, pinned here, so a store kept then is not orphaned.
func TestTheLocalScopeIsUnchanged(t *testing.T) {
	for _, tc := range []struct{ dir, want string }{
		{"/home/chris/coding/golang/transparent-ai/dax", "project-dax-29ba74b4"},
		{"/home/u/My Project!", "project-my-project-d5111454"},
		{"/", "project-8a5edab2"},
	} {
		if got := string(memory.ProjectScope(tc.dir)); got != tc.want {
			t.Errorf("ProjectScope(%q) = %q, want %q", tc.dir, got, tc.want)
		}
		local := workspace.Descriptor{Kind: workspace.KindLocal, Root: tc.dir}
		if got := string(memory.WorkspaceScope(local, tc.dir)); got != tc.want {
			t.Errorf("WorkspaceScope(local %s) = %q, want %q", tc.dir, got, tc.want)
		}
	}
}

// Any other workspace's scope is its own: named for its root's base,
// and different for a different kind, ref or root, whatever directory
// here the session started in.
func TestAWorkspaceScopeFollowsKindRefAndRoot(t *testing.T) {
	box := workspace.Descriptor{Kind: workspace.KindContainer, Ref: "box", Root: "/work/My App"}
	others := []workspace.Descriptor{
		{Kind: workspace.KindRemote, Ref: "box", Root: "/work/My App"},
		{Kind: workspace.KindContainer, Ref: "box2", Root: "/work/My App"},
		{Kind: workspace.KindContainer, Ref: "box", Root: "/srv/My App"},
		// A ref and root that join to the same text are not the same.
		{Kind: workspace.KindContainer, Ref: "box/work", Root: "/My App"},
		// An executor on this machine says its host: not this
		// machine's workspace, whose scope is the directory's.
		{Kind: workspace.KindLocal, Ref: "host", Root: "/work/My App"},
	}
	got := memory.WorkspaceScope(box, "/home/u")
	if !strings.HasPrefix(string(got), "project-my-app-") || len(got) != len("project-my-app-")+8 {
		t.Errorf("scope %q, want project-my-app- and 8 hex digits", got)
	}
	if again := memory.WorkspaceScope(box, "/elsewhere"); again != got {
		t.Errorf("the scope moved with the directory here: %q, %q", got, again)
	}
	seen := map[string]bool{string(got): true, string(memory.ProjectScope("/home/u")): true, string(memory.ProjectScope("/work/My App")): true}
	if len(seen) != 3 {
		t.Fatalf("scopes collide: %v", seen)
	}
	for _, d := range others {
		s := string(memory.WorkspaceScope(d, "/home/u"))
		if seen[s] {
			t.Errorf("%+v shares the scope %q", d, s)
		}
		seen[s] = true
	}
}

// boxed is a directory here that says it is another workspace, as an
// executor's does.
type boxed struct {
	*workspace.Local
	d workspace.Descriptor
}

func (b boxed) Descriptor() workspace.Descriptor { return b.d }

// Two sandboxed projects started from one directory here keep their
// memory in two scopes, and a session on this machine keeps it where
// it did: the model's save lands in the scope the session's workspace
// names.
func TestTheProjectScopeIsTheSessionsWorkspace(t *testing.T) {
	ctx := context.Background()
	scopes := map[string]bool{}
	for _, d := range []workspace.Descriptor{
		{},
		{Kind: workspace.KindContainer, Ref: "a", Root: "/work"},
		{Kind: workspace.KindContainer, Ref: "b", Root: "/work"},
	} {
		t.Run(d.Kind+d.Ref, func(t *testing.T) {
			o, dir := session(t, nil)
			want := memory.ProjectScope(o.Dir)
			if d.Kind != "" {
				local, err := workspace.NewLocal(t.TempDir(), nil)
				if err != nil {
					t.Fatal(err)
				}
				defer local.Close()
				o.Workspace = boxed{local, d}
				want = memory.WorkspaceScope(d, o.Dir)
			}
			scopes[string(want)] = true
			o.Streamer = &scripted{calls: [][2]string{{"memory_save", `{"scope":"` + string(want) + `","name":"style","content":"Use tabs."}`}}}
			s, err := agent.New(ctx, o)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := prompt(ctx, s, "remember", func(*openresponses.FunctionCall, string) bool { return true }); err != nil {
				t.Fatal(err)
			}
			s.Close()
			st, err := filestore.Open(dir)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := st.Get(ctx, want, "style"); err != nil {
				t.Errorf("the save is not in %s: %v", want, err)
			}
		})
	}
	if len(scopes) != 3 {
		t.Errorf("scopes %v, want three", scopes)
	}
}

// memory.index_scopes renders a scope as an index (agentmemory#55):
// the block shows the entry's heading and not its content, and memory_read,
// which the main agent and the sub-agents have, runs unasked as memory_search
// does, reading the entry whole.
func TestAnIndexScopeIsReadWithMemoryRead(t *testing.T) {
	ctx := context.Background()
	m := &kept{scripted: scripted{calls: [][2]string{{"memory_read", `{"scope":"user","name":"style"}`}}}}
	o, dir := session(t, m)
	var env extension.Env
	probe := extension.Extension{Name: "probe", Kit: func(e extension.Env) ([]agentkit.Option, error) { env = e; return nil, nil }}
	o.Extensions = []extension.Extension{memory.New(dir, memory.WithIndex("user")), probe}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	fs, err := filestore.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fs.Put(ctx, agentmemory.Entry{Scope: "user", Name: "style", Content: "Formatting.\n\nUse tabs, never spaces, in every Go file."}); err != nil {
		t.Fatal(err)
	}
	s, err := agent.New(ctx, o)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	_, own, err := memory.New(dir, memory.WithIndex("user")).Agent(env)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(own.Tools, []string{"memory_search", "memory_read"}) || len(own.Memory) != 0 || len(own.MemoryRead) != 4 {
		t.Errorf("a made agent has of the memory %+v, want its scopes and archives to read, by memory_search and memory_read", own)
	}
	var asked []string
	if _, err := prompt(ctx, s, "what is my style?", func(c *openresponses.FunctionCall, _ string) bool {
		asked = append(asked, c.Name)
		return false
	}); err != nil {
		t.Fatal(err)
	}
	if len(asked) > 0 {
		t.Errorf("asked about %v; memory_read runs unasked", asked)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.reqs) < 2 {
		t.Fatalf("%d requests", len(m.reqs))
	}
	if first := m.reqs[0].Instructions; strings.Contains(first, "Use tabs, never spaces") || !strings.Contains(first, "memory_read") || !strings.Contains(first, "style") {
		t.Errorf("the first request's block shows the entry's content, or does not index it under memory_read:\n%s", first)
	}
	var out string
	for _, it := range m.reqs[len(m.reqs)-1].Input {
		if o, ok := it.(*openresponses.FunctionCallOutput); ok {
			out = o.Output.Text
		}
	}
	if !strings.Contains(out, "Use tabs, never spaces") {
		t.Errorf("memory_read's output %q lacks the entry", out)
	}
}

// A save over an entry something else changed since the model was shown it is
// refused, with words that say what to do; the change stands.
func TestAStaleSaveIsRefused(t *testing.T) {
	ctx := context.Background()
	m := &kept{scripted: scripted{calls: [][2]string{{"memory_save", `{"scope":"user","name":"style","content":"tabs"}`}}}}
	o, dir := session(t, m)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	fs, err := filestore.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	put := func(content string) {
		if _, err := fs.Put(ctx, agentmemory.Entry{Scope: "user", Name: "style", Content: content}); err != nil {
			t.Error(err)
		}
	}
	put("spaces")
	s, err := agent.New(ctx, o)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err := prompt(ctx, s, "I like tabs", func(*openresponses.FunctionCall, string) bool {
		put("two spaces") // another session's, while the question waits
		return true
	}); err != nil {
		t.Fatal(err)
	}
	if e, err := fs.Get(ctx, "user", "style"); err != nil || e.Content != "two spaces" {
		t.Errorf("the entry is %+v, %v; want the change kept", e, err)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	var out string
	for _, it := range m.reqs[len(m.reqs)-1].Input {
		if o, ok := it.(*openresponses.FunctionCallOutput); ok {
			out = o.Output.Text
		}
	}
	if !strings.Contains(out, "user/style is not what you were shown") || !strings.Contains(out, "memory_read") {
		t.Errorf("the model is told %q", out)
	}
}

// The passes an older dax listed in a file of its own are not undone, and the
// person is told why; an undo names what its own pass left, each time, and what
// every pass left when there is nothing to undo.
func TestUndoSaysWhatItLeaves(t *testing.T) {
	ctx, dir := context.Background(), t.TempDir()
	fs, err := filestore.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	const project = "project-x-00000000"
	undo := func(want ...string) {
		t.Helper()
		out, err := memory.Undo(ctx, dir, project)
		if err != nil {
			t.Fatal(err)
		}
		for _, w := range want {
			if !strings.Contains(out, w) {
				t.Errorf("undo says %q, want %q", out, w)
			}
		}
		for _, not := range []string{"older dax", "not put back"} {
			if strings.Contains(out, not) && !slices.Contains(want, not) {
				t.Errorf("undo says %q, want no %q", out, not)
			}
		}
	}
	undo("no memory pass")
	if err := os.WriteFile(filepath.Join(dir, ".dax-passes.jsonl"), []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	undo("no memory pass", "older dax")
	const pass = "pass/" + project
	for i, w := range []struct{ batch, name string }{
		{pass + "/0", "c"},
		{pass + "/1", "a"}, {pass + "/1", "b"}, {"", "b"},
		{pass + "/2", "d"}, {pass + "/2", "b"}, {"", "b"},
		{pass + "/3", "b"}, {"", "b"},
	} {
		if _, err := fs.Put(agentmemory.WithBatch(ctx, w.batch), agentmemory.Entry{Scope: "user", Name: w.name, Content: fmt.Sprint("text ", i)}); err != nil {
			t.Fatal(err)
		}
	}
	undo("undid the latest memory pass: forgot user/d", "not put back", "user/b (written since")
	undo("undid the latest memory pass: forgot user/a", "not put back", "user/b (written since")
	undo("undid the latest memory pass: forgot user/c")
	undo("no memory pass", "not put back", "user/b (written since", "older dax")
}
